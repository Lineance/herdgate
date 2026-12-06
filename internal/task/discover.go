// Package task discovers tasks on the configured roots and resolves their
// definition files, task.toml and working paths (spec §3, §4.3 steps 1/3/4).
package task

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Lineance/herdgate/internal/model"
)

// taskNameRE enforces spec §3.4: letters/digits/hyphens, starting with a
// letter or digit. Everything else would corrupt systemd unit names and the
// /task/<name> webhook route (review P1-6).
var taskNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)

// Result bundles discovery output.
type Result struct {
	Tasks    []model.Task // valid, dispatchable tasks, sorted by name
	Warnings []string
	// MissingRoots lists configured roots that do not exist on disk.
	// Reconcile must NOT remove units for tasks under missing roots
	// (review P1-3: a missing mount would otherwise mass-disable timers).
	MissingRoots []string
	// Disabled lists task names excluded from dispatch (duplicates or
	// invalid names). Callers answer /task/<name> with 409 for these.
	Disabled []string
}

// Discover scans roots and returns valid tasks. A folder name found under
// more than one root, or an invalid name, is disabled with a warning.
// Output is sorted by name.
func Discover(roots []string) (Result, error) {
	res := Result{}
	byName := map[string][]model.Task{}
	var order []string

	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if os.IsNotExist(err) {
			res.MissingRoots = append(res.MissingRoots, root)
			continue // root not mounted: skip, but remember (P1-3)
		}
		if err != nil {
			return res, fmt.Errorf("read root %s: %w", root, err)
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			dir := filepath.Join(root, e.Name())
			if _, err := os.Stat(filepath.Join(dir, "prompt.md")); err != nil {
				continue // no prompt.md, not a task
			}
			if _, seen := byName[e.Name()]; !seen {
				order = append(order, e.Name())
			}
			t := model.Task{
				Name:       e.Name(),
				Root:       root,
				Dir:        dir,
				PromptPath: filepath.Join(dir, "prompt.md"),
			}
			parsed, err := ParseTaskToml(dir)
			if err != nil {
				res.Warnings = append(res.Warnings,
					fmt.Sprintf("task %q: bad task.toml (%v): using defaults", e.Name(), err))
			} else {
				t.Toml = parsed
			}
			t.Toml.Defaults()
			hasTimer := len(t.Toml.Schedule.OnCalendar) > 0
			for _, trig := range t.Toml.Trigger {
				if trig.OnCalendar != "" {
					hasTimer = true
				}
			}
			t.Scheduled = hasTimer
			byName[e.Name()] = append(byName[e.Name()], t)
		}
	}

	for _, name := range order {
		copies := byName[name]
		switch {
		case len(copies) > 1:
			dirs := make([]string, 0, len(copies))
			for _, t := range copies {
				dirs = append(dirs, t.Dir)
			}
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"duplicate task name %q under %s: disabled", name, strings.Join(dirs, " and ")))
			res.Disabled = append(res.Disabled, name)
		case !taskNameRE.MatchString(name):
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"task %q: invalid name (want letters/digits/hyphens): disabled", name))
			res.Disabled = append(res.Disabled, name)
		default:
			res.Tasks = append(res.Tasks, copies[0])
		}
	}
	sort.Slice(res.Tasks, func(i, j int) bool { return res.Tasks[i].Name < res.Tasks[j].Name })
	return res, nil
}
