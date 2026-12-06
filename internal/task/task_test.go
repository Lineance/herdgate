package task

import (
	"os"
	"path/filepath"
	"testing"

	"agent-hub/internal/model"
)

func writeTask(t *testing.T, root, name, tomlContent string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("# "+name), 0o644); err != nil {
		t.Fatal(err)
	}
	if tomlContent != "" {
		if err := os.WriteFile(filepath.Join(dir, "task.toml"), []byte(tomlContent), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDiscoverBasic(t *testing.T) {
	root := t.TempDir()
	writeTask(t, root, "beta", "")
	writeTask(t, root, "alpha", "template = \"bolt\"")

	tasks, warnings, err := Discover([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}
	if len(tasks) != 2 || tasks[0].Name != "alpha" || tasks[1].Name != "beta" {
		t.Fatalf("tasks = %+v", tasks)
	}
	if tasks[1].Scheduled {
		t.Error("task without schedule should not be Scheduled")
	}
	if tasks[0].Toml.Template != "bolt" {
		t.Errorf("template = %q", tasks[0].Toml.Template)
	}
}

func TestDiscoverMissingRoot(t *testing.T) {
	tasks, warnings, err := Discover([]string{filepath.Join(t.TempDir(), "nope")})
	if err != nil || len(tasks) != 0 || len(warnings) != 0 {
		t.Errorf("missing root should be skipped, got %v %v %v", tasks, warnings, err)
	}
}

func TestDiscoverDuplicateName(t *testing.T) {
	a := t.TempDir()
	b := t.TempDir()
	writeTask(t, a, "dup", "")
	writeTask(t, b, "dup", "")

	tasks, warnings, err := Discover([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 0 {
		t.Errorf("duplicates should be dropped, got %v", tasks)
	}
	if len(warnings) != 1 {
		t.Errorf("want one warning, got %v", warnings)
	}
}

func TestDiscoverNonTaskFoldersIgnored(t *testing.T) {
	root := t.TempDir()
	writeTask(t, root, "real", "")
	if err := os.MkdirAll(filepath.Join(root, "not-a-task"), 0o755); err != nil {
		t.Fatal(err)
	}

	tasks, _, err := Discover([]string{root})
	if err != nil || len(tasks) != 1 || tasks[0].Name != "real" {
		t.Errorf("folders without prompt.md must be ignored, got %v %v", tasks, err)
	}
}

func TestParseTaskTomlMissing(t *testing.T) {
	toml, err := ParseTaskToml(t.TempDir())
	if err != nil {
		t.Fatalf("missing task.toml is not an error: %v", err)
	}
	if toml.Run.Mode != "" || toml.Terminal.TTL != "" {
		t.Errorf("zero value expected, got %+v", toml)
	}
}

func TestParseTaskTomlBad(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "task.toml"), []byte("[schedule\nbroken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTaskToml(dir); err == nil {
		t.Error("bad toml should return an error")
	}
}

func TestDefaultsApplied(t *testing.T) {
	var toml model.TaskToml
	toml.Defaults()
	if toml.Run.Mode != "fresh" || toml.Terminal.TTL != "forever" {
		t.Errorf("defaults wrong: %+v", toml)
	}
	if toml.Schedule.Persistent == nil || !*toml.Schedule.Persistent {
		t.Errorf("persistent default should be true")
	}
}

func TestResolveDefaults(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "task")
	p := Resolve(dir, model.TaskToml{})
	if p.Workspace != filepath.Join(dir, "workspace") {
		t.Errorf("workspace = %q", p.Workspace)
	}
	if p.Outcome != p.Workspace {
		t.Errorf("outcome should default to workspace, got %q", p.Outcome)
	}
}

func TestResolveExplicit(t *testing.T) {
	to := model.TaskToml{}
	to.Paths.Workspace = "/mnt/data/w"
	to.Paths.Outcome = "/mnt/cloud/o"
	p := Resolve("/ignored", to)
	if p.Workspace != "/mnt/data/w" || p.Outcome != "/mnt/cloud/o" {
		t.Errorf("explicit paths not honored: %+v", p)
	}
}

func TestEnsureDirs(t *testing.T) {
	base := t.TempDir()
	p := model.Paths{Workspace: filepath.Join(base, "ws"), Outcome: filepath.Join(base, "out")}
	if err := EnsureDirs(p); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.Workspace, p.Outcome} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("%s not created", d)
		}
	}
}
