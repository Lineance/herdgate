package task

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lineance/herdgate/internal/model"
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
	writeTask(t, root, "alpha", "template = \"default\"")

	res, err := Discover([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 || len(res.Disabled) != 0 || len(res.MissingRoots) != 0 {
		t.Errorf("unexpected: %v %v %v", res.Warnings, res.Disabled, res.MissingRoots)
	}
	if len(res.Tasks) != 2 || res.Tasks[0].Name != "alpha" || res.Tasks[1].Name != "beta" {
		t.Fatalf("tasks = %+v", res.Tasks)
	}
	if res.Tasks[1].Scheduled {
		t.Error("task without schedule should not be Scheduled")
	}
	if res.Tasks[0].Toml.Template != "default" {
		t.Errorf("template = %q", res.Tasks[0].Toml.Template)
	}
}

func TestDiscoverMissingRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	res, err := Discover([]string{missing})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tasks) != 0 {
		t.Errorf("tasks = %v", res.Tasks)
	}
	if len(res.MissingRoots) != 1 || res.MissingRoots[0] != missing {
		t.Errorf("missing roots = %v, want [%s]", res.MissingRoots, missing)
	}
}

func TestDiscoverDuplicateName(t *testing.T) {
	a := t.TempDir()
	b := t.TempDir()
	writeTask(t, a, "dup", "")
	writeTask(t, b, "dup", "")

	res, err := Discover([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tasks) != 0 {
		t.Errorf("duplicates should be dropped, got %v", res.Tasks)
	}
	if len(res.Disabled) != 1 || res.Disabled[0] != "dup" {
		t.Errorf("disabled = %v, want [dup]", res.Disabled)
	}
	if len(res.Warnings) != 1 {
		t.Errorf("want one warning, got %v", res.Warnings)
	}
}

func TestDiscoverInvalidName(t *testing.T) {
	root := t.TempDir()
	writeTask(t, root, "bad name with spaces", "")
	writeTask(t, root, "good-name", "")

	res, err := Discover([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tasks) != 1 || res.Tasks[0].Name != "good-name" {
		t.Errorf("tasks = %+v", res.Tasks)
	}
	if len(res.Disabled) != 1 || res.Disabled[0] != "bad name with spaces" {
		t.Errorf("disabled = %v", res.Disabled)
	}
}

func TestDiscoverNonTaskFoldersIgnored(t *testing.T) {
	root := t.TempDir()
	writeTask(t, root, "real", "")
	if err := os.MkdirAll(filepath.Join(root, "not-a-task"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := Discover([]string{root})
	if err != nil || len(res.Tasks) != 1 || res.Tasks[0].Name != "real" {
		t.Errorf("folders without prompt.md must be ignored, got %+v %v", res.Tasks, err)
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
		t.Error("persistent default should be true")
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
	if !filepath.IsAbs(p.Workspace) {
		t.Errorf("workspace should be absolute after Abs (P2-15), got %q", p.Workspace)
	}
}

func TestResolveExplicitRelative(t *testing.T) {
	to := model.TaskToml{}
	to.Paths.Workspace = "work"
	to.Paths.Outcome = "out"
	p := Resolve("/some/task", to)
	if !filepath.IsAbs(p.Workspace) || !filepath.IsAbs(p.Outcome) {
		t.Errorf("relative explicit paths must be absolutized: %q %q", p.Workspace, p.Outcome)
	}
}

func TestResolveExplicit(t *testing.T) {
	to := model.TaskToml{}
	to.Paths.Workspace = "/mnt/data/w"
	to.Paths.Outcome = "/mnt/cloud/o"
	p := Resolve("/ignored", to)
	// Abs may prepend a drive letter on Windows; compare against Abs(input)
	wantW, _ := filepath.Abs("/mnt/data/w")
	wantO, _ := filepath.Abs("/mnt/cloud/o")
	if p.Workspace != wantW || p.Outcome != wantO {
		t.Errorf("explicit paths not honored: %+v (want %q %q)", p, wantW, wantO)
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

var _ = strings.Contains // reserved for warning-text assertions

func TestParseNotifyToml(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "daily")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	toml := "[[notify]]\nname = \"telegram\"\nscript = \"telegram.sh\"\n"
	if err := os.WriteFile(filepath.Join(dir, "task.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Discover([]string{root})
	if err != nil || len(res.Tasks) != 1 {
		t.Fatalf("discover: %+v %v", res, err)
	}
	n := res.Tasks[0].Toml.Notify
	if len(n) != 1 || n[0].Name != "telegram" || n[0].Script != "telegram.sh" {
		t.Errorf("notify = %+v", n)
	}
}
