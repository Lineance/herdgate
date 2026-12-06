package schedule

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lineance/herdgate/internal/model"
)

// DefaultTemplatesDir returns the herdr templates directory
// (~/.config/herdr-core/templates).
func DefaultTemplatesDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "herdr-core", "templates")
}

// ReconcileTemplates aligns per-task templates (<task>/template.md) into the
// herdr global templates dir under the task-<name> namespace. hc resolves
// templates from disk at run time, so no daemon-reload is needed. Global
// templates without the task- prefix are user-managed and never touched.
func ReconcileTemplates(tasks []model.Task, tplDir string) (created, updated, removed, warnings []string, err error) {
	if tplDir == "" {
		return nil, nil, nil, warnings, nil
	}
	if err := os.MkdirAll(tplDir, 0o755); err != nil {
		return nil, nil, nil, warnings, err
	}

	desired := map[string]string{}
	for _, t := range tasks {
		src := filepath.Join(t.Dir, "template.md")
		b, rerr := os.ReadFile(src)
		if rerr != nil {
			continue // no task-local template
		}
		desired["task-"+t.Name+".md"] = string(b)
	}

	existing := map[string]bool{}
	entries, _ := os.ReadDir(tplDir)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "task-") && strings.HasSuffix(name, ".md") {
			existing[name] = true
		}
	}

	for _, name := range sortedKeys(desired) {
		path := filepath.Join(tplDir, name)
		old, _ := os.ReadFile(path)
		if string(old) == desired[name] {
			delete(existing, name)
			continue
		}
		if err := os.WriteFile(path, []byte(desired[name]), 0o644); err != nil {
			return created, updated, removed, warnings, fmt.Errorf("write %s: %w", path, err)
		}
		delete(existing, name)
		if old == nil {
			created = append(created, name)
		} else {
			updated = append(updated, name)
		}
	}
	for _, name := range sortedKeys(existing) {
		if err := os.Remove(filepath.Join(tplDir, name)); err == nil {
			removed = append(removed, name)
		}
	}
	return created, updated, removed, warnings, nil
}
