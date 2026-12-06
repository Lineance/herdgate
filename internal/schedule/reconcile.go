package schedule

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agent-hub/internal/config"
	"agent-hub/internal/model"
)

// Report summarizes one reconcile run.
type Report struct {
	Created []string
	Updated []string
	Removed []string
}

// Reconcile aligns generated user units with the desired set derived from
// tasks (spec §4.4). Idempotent: no drift → no systemctl calls.
// Schedule scripts are chmod'ed +x here (oCIS/WebDAV drops the exec bit).
func Reconcile(cfg config.Config, tasks []model.Task, sysc Systemctl) (Report, []string, error) {
	desired, warnings := DesiredUnits(cfg, tasks)

	// keep scripts executable for the generated ExecStart lines
	for _, t := range tasks {
		for _, trig := range t.Toml.Trigger {
			p := filepath.Join(t.Dir, "trigger", trig.Script)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
		}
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

	var rep Report
	changed := false
	var rearmCreated, rearmUpdated []string // timers to enable (new) or restart (changed)

	for _, name := range sortedKeys(desired) {
		path := filepath.Join(sysc.UnitDir, name)
		old, _ := os.ReadFile(path)
		existed := len(old) > 0
		if string(old) == desired[name] {
			delete(existing, name) // unchanged: keep as is
			continue
		}
		if err := os.WriteFile(path, []byte(desired[name]), 0o644); err != nil {
			return rep, warnings, fmt.Errorf("write %s: %w", path, err)
		}
		delete(existing, name)
		changed = true
		if existed {
			rep.Updated = append(rep.Updated, name)
		} else {
			rep.Created = append(rep.Created, name)
		}
		if strings.HasSuffix(name, ".timer") {
			if existed {
				rearmUpdated = append(rearmUpdated, name)
			} else {
				rearmCreated = append(rearmCreated, name)
			}
		}
	}

	// anything left in existing is stale: remove it
	for _, name := range sortedKeys(existing) {
		if strings.HasSuffix(name, ".timer") {
			_ = sysc.DisableNow(name)
		}
		if err := os.Remove(filepath.Join(sysc.UnitDir, name)); err == nil {
			rep.Removed = append(rep.Removed, name)
			changed = true
		}
	}

	if !changed {
		return rep, warnings, nil
	}
	if err := sysc.DaemonReload(); err != nil {
		return rep, warnings, err
	}
	for _, name := range rearmCreated {
		if err := sysc.EnableNow(name); err != nil {
			return rep, warnings, err
		}
	}
	for _, name := range rearmUpdated {
		if err := sysc.Restart(name); err != nil {
			return rep, warnings, err
		}
	}
	return rep, warnings, nil
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
