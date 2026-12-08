package schedule

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Lineance/herdgate/internal/config"
	"github.com/Lineance/herdgate/internal/model"
)

// Report summarizes one reconcile run.
type Report struct {
	Created []string
	Updated []string
	Removed []string
	Rearmed []string // content-unchanged units found disabled and re-enabled (P1-2)
}

// Reconcile aligns generated user units with the desired set: the two
// static singleton services plus every task's auxiliary units built from
// registration templates (spec §4.4). Per-unit failures are collected and
// joined (P1-5: one bad unit must not abort the rest); the run is
// idempotent — rerunning converges. Content lines pass through verbatim;
// systemd is the only validator, and load failures surface as warnings.
func Reconcile(cfg config.Config, tasks []model.Task, missingRoots []string, sysc Systemctl) (Report, []string, error) {
	if cfg.Systemd.UnitPrefix == "" {
		// finding #12: an empty prefix matches every unit — reconcile would
		// consider foreign units stale and mass-remove them
		return Report{}, nil, fmt.Errorf("systemd.unit_prefix is empty: refusing to manage the unit dir")
	}
	regs, warnings, err := loadRegistrations(registrationsDir(cfg))
	if err != nil {
		warnings = append(warnings, err.Error())
		regs = map[string]regTemplate{}
	}
	aux, expandWarnings := ExpandTasks(cfg, tasks, regs)
	warnings = append(warnings, expandWarnings...)

	type want struct {
		content string
		enable  bool
	}
	desired := map[string]want{}
	for name, content := range SingletonUnits(cfg) {
		desired[name] = want{content, false}
	}
	for _, u := range aux {
		desired[u.Name] = want{u.Content, u.Enable}
	}

	var rep Report
	existing := map[string]bool{}
	entries, _ := os.ReadDir(sysc.UnitDir)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, cfg.Systemd.UnitPrefix) &&
			(strings.HasSuffix(name, ".service") || strings.HasSuffix(name, ".timer") || strings.HasSuffix(name, ".path")) {
			existing[name] = true
		}
	}

	changed := false
	var written []string
	var rearmCreated, rearmUpdated []string
	var errs []error

	for _, name := range sortedKeys(desired) {
		path := filepath.Join(sysc.UnitDir, name)
		old, _ := os.ReadFile(path)
		existed := len(old) > 0
		if string(old) == desired[name].content {
			delete(existing, name)
			// P1-2: content unchanged but the unit may be disabled or
			// inactive (manual disable, partial previous run, early boot)
			if desired[name].enable && !sysc.IsEnabled(name) {
				if err := sysc.EnableNow(name); err != nil {
					errs = append(errs, fmt.Errorf("re-enable %s: %w", name, err))
					continue
				}
				rep.Rearmed = append(rep.Rearmed, name)
				changed = true
			}
			continue
		}
		if err := os.WriteFile(path, []byte(desired[name].content), 0o644); err != nil {
			// P1-5: collect and continue with the remaining units
			errs = append(errs, fmt.Errorf("write %s: %w", path, err))
			delete(existing, name)
			continue
		}
		delete(existing, name)
		changed = true
		written = append(written, name)
		if desired[name].enable {
			if existed {
				rep.Updated = append(rep.Updated, name)
				rearmUpdated = append(rearmUpdated, name)
			} else {
				rep.Created = append(rep.Created, name)
				rearmCreated = append(rearmCreated, name)
			}
		} else if existed {
			rep.Updated = append(rep.Updated, name)
		} else {
			rep.Created = append(rep.Created, name)
		}
	}

	// anything left in existing is stale: remove it.
	// P1-3: a configured root that failed to mount would look like "all
	// schedules gone" — never mass-remove on that signal (review P1-3).
	if len(missingRoots) > 0 {
		warnings = append(warnings, fmt.Sprintf(
			"configured roots missing on disk (%v): skipping stale unit removal",
			missingRoots))
		existing = map[string]bool{} // keep every unit; only add/update below
	}
	for _, name := range sortedKeys(existing) {
		b, _ := os.ReadFile(filepath.Join(sysc.UnitDir, name))
		if hasInstallSection(string(b)) {
			if err := sysc.DisableNow(name); err != nil {
				warnings = append(warnings, fmt.Sprintf("disable %s: %v", name, err))
			}
		}
		if err := os.Remove(filepath.Join(sysc.UnitDir, name)); err != nil {
			warnings = append(warnings, fmt.Sprintf("remove %s: %v", name, err)) // P2-6
			continue
		}
		rep.Removed = append(rep.Removed, name)
		changed = true
	}

	if changed {
		if err := sysc.DaemonReload(); err != nil {
			errs = append(errs, fmt.Errorf("daemon-reload: %w", err))
		}
		// refuse-to-load units were once silently dead (the lowercase
		// [timer] incident): verify every written unit and surface the
		// diagnostics as warnings
		for _, name := range written {
			path := filepath.Join(sysc.UnitDir, name)
			if out := analyzeUnitFile(path); out != "" {
				// keep only diagnostics naming our file: verify also walks
				// unrelated dependency-chain units system-wide
				for _, ln := range strings.Split(out, "\n") {
					if strings.HasPrefix(ln, path+":") {
						warnings = append(warnings, fmt.Sprintf("%s: %s", name, ln[len(path)+1:]))
					}
				}
			}
		}
	}
	for _, name := range rearmCreated {
		if err := sysc.EnableNow(name); err != nil {
			errs = append(errs, fmt.Errorf("enable %s: %w", name, err))
		}
	}
	for _, name := range rearmUpdated {
		if err := sysc.Restart(name); err != nil {
			errs = append(errs, fmt.Errorf("restart %s: %w", name, err))
		}
	}
	return rep, warnings, errors.Join(errs...)
}

// analyzeUnitFile runs systemd-analyze verify on a written unit and
// returns its diagnostics; empty output means clean. Best-effort: a
// missing systemd-analyze just skips the check.
func analyzeUnitFile(path string) string {
	cmd := exec.Command("systemd-analyze", "verify", path)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	_ = cmd.Run()
	return strings.TrimSpace(out.String())
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
