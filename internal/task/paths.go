package task

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Lineance/herdgate/internal/model"
)

// Resolve computes the working layout for a task (spec §4.3 step 4):
// Workspace defaults to <Dir>/workspace, Outcome defaults to Workspace.
func Resolve(dir string, t model.TaskToml) model.Paths {
	p := model.Paths{
		Dir:       dir,
		Workspace: t.Paths.Workspace,
		Outcome:   t.Paths.Outcome,
	}
	if p.Workspace == "" {
		p.Workspace = filepath.Join(dir, "workspace")
	}
	if p.Outcome == "" {
		p.Outcome = p.Workspace
	}
	// explicit relative paths must not resolve against the hub process cwd
	// (under systemd user units that is $HOME, review P2-15)
	if abs, err := filepath.Abs(p.Workspace); err == nil {
		p.Workspace = abs
	}
	if abs, err := filepath.Abs(p.Outcome); err == nil {
		p.Outcome = abs
	}
	return p
}

// EnsureDirs creates Workspace and Outcome (when different) if missing.
func EnsureDirs(p model.Paths) error {
	for _, d := range []string{p.Workspace, p.Outcome} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("create %s: %w", d, err)
		}
	}
	return nil
}
