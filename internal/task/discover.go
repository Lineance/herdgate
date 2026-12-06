// Package task discovers tasks on the configured roots and resolves their
// definition files, task.toml and working paths (spec §3, §4.3 steps 1/3/4).
package task

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"agent-hub/internal/model"
)

// Discover scans roots and returns one task per folder containing prompt.md.
// A folder name found under more than one root is a collision: all copies are
// dropped with a warning (spec §3.4). Output is sorted by name.
func Discover(roots []string) ([]model.Task, []string, error) {
	byName := map[string][]model.Task{}
	var order []string // first-seen order, for stable warnings
	var warnings []string

	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if os.IsNotExist(err) {
			continue // root not mounted: nothing to discover here
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read root %s: %w", root, err)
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
				warnings = append(warnings,
					fmt.Sprintf("task %q: bad task.toml (%v): using defaults", e.Name(), err))
			} else {
				t.Toml = parsed
			}
			t.Toml.Defaults()
			t.Scheduled = len(t.Toml.Schedule.OnCalendar) > 0
			byName[e.Name()] = append(byName[e.Name()], t)
		}
	}

	var tasks []model.Task
	for _, name := range order {
		found := byName[name]
		if len(found) > 1 {
			dirs := make([]string, 0, len(found))
			for _, t := range found {
				dirs = append(dirs, t.Dir)
			}
			warnings = append(warnings, fmt.Sprintf(
				"duplicate task name %q under %s: all disabled", name, strings.Join(dirs, " and ")))
			continue
		}
		tasks = append(tasks, found[0])
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Name < tasks[j].Name })
	return tasks, warnings, nil
}
