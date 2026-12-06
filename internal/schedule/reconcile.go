package schedule

import (
	"errors"
	"fmt"
	"os"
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
	Rearmed []string // content-unchanged timers found disabled and re-enabled (P1-2)
}

// Reconcile aligns generated user units with the desired set derived from
// tasks (spec §4.4). Per-unit failures are collected and joined (P1-5: one
// bad unit must not abort the rest); the run is idempotent — rerunning
// converges. Schedule scripts are chmod'ed +x here (oCIS/WebDAV drops the
// exec bit).
func Reconcile(cfg config.Config, tasks []model.Task, missingRoots []string, sysc Systemctl) (Report, []string, error) {
	desired, warnings := DesiredUnits(cfg, tasks)

	// keep scripts executable for the generated ExecStart lines; failures
	// surface as warnings (P2-6)
	for _, t := range tasks {
		for _, trig := range t.Toml.Trigger {
			p := filepath.Join(t.Dir, "trigger", trig.Script)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				if err := os.Chmod(p, 0o755); err != nil {
					warnings = append(warnings, fmt.Sprintf("chmod %s: %v", p, err))
				}
			}
		}
	}

	var rep Report
	tplDir := cfg.Herdr.TplDir
	if tplDir == "" {
		tplDir = DefaultTemplatesDir()
	}
	if c, u, r, tw, terr := ReconcileTemplates(tasks, tplDir); terr != nil {
		warnings = append(warnings, fmt.Sprintf("template reconcile: %v", terr))
	} else {
		rep.Created = append(rep.Created, c...)
		rep.Updated = append(rep.Updated, u...)
		rep.Removed = append(rep.Removed, r...)
		warnings = append(warnings, tw...)
	}

	existing := map[string]bool{}
	entries, _ := os.ReadDir(sysc.UnitDir)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, cfg.Systemd.UnitPrefix) &&
			(strings.HasSuffix(name, ".service") || strings.HasSuffix(name, ".timer")) {
			existing[name] = true
		}
	}

	changed := false
	var rearmCreated, rearmUpdated []string
	var errs []error

	for _, name := range sortedKeys(desired) {
		path := filepath.Join(sysc.UnitDir, name)
		old, _ := os.ReadFile(path)
		existed := len(old) > 0
		if string(old) == desired[name] {
			delete(existing, name)
			// P1-2: content unchanged but the timer may be disabled or
			// inactive (manual disable, partial previous run, early boot)
			if strings.HasSuffix(name, ".timer") && !sysc.IsEnabled(name) {
				if err := sysc.EnableNow(name); err != nil {
					errs = append(errs, fmt.Errorf("re-enable %s: %w", name, err))
					continue
				}
				rep.Rearmed = append(rep.Rearmed, name)
				changed = true
			}
			continue
		}
		if err := os.WriteFile(path, []byte(desired[name]), 0o644); err != nil {
			// P1-5: collect and continue with the remaining units
			errs = append(errs, fmt.Errorf("write %s: %w", path, err))
			delete(existing, name)
			continue
		}
		delete(existing, name)
		changed = true
		timer := strings.HasSuffix(name, ".timer")
		if existed {
			rep.Updated = append(rep.Updated, name)
			if timer {
				rearmUpdated = append(rearmUpdated, name)
			}
		} else {
			rep.Created = append(rep.Created, name)
			if timer {
				rearmCreated = append(rearmCreated, name)
			}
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
		if strings.HasSuffix(name, ".timer") {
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

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
