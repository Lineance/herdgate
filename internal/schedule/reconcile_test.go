package schedule

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"agent-hub/internal/config"
	"agent-hub/internal/model"
	"agent-hub/internal/task"
)

type fakeSys struct {
	calls [][]string
}

func (f *fakeSys) Runner(argv ...string) (string, error) {
	cp := append([]string(nil), argv...)
	f.calls = append(f.calls, cp)
	return "", nil
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func fixture(t *testing.T) (config.Config, []model.Task, *fakeSys, string) {
	t.Helper()
	cfg := config.Defaults()
	cfg.Listen.Token = "tok"

	root := t.TempDir()
	writeTaskDir(t, root, "daily", "[schedule]\noncalendar = [\"Mon *-*-* 08:00:00\"]\n")

	tdir := writeTaskDir(t, root, "watchpr", "[[trigger]]\nscript = \"pr.sh\"\noncalendar = \"*-*-* *:00/15:00\"\ntimeout = \"30s\"\n")
	if err := os.MkdirAll(filepath.Join(tdir, "trigger"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, "trigger", "pr.sh"), []byte("#!/bin/bash\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	tasks, warnings, err := task.Discover([]string{root})
	if err != nil || len(warnings) != 0 || len(tasks) != 2 {
		t.Fatalf("discover: %v %v %v", tasks, warnings, err)
	}

	t.Logf("DEBUG watchpr toml: %+v", tasks[1].Toml)
	f := &fakeSys{}
	unitDir := t.TempDir()
	return cfg, tasks, f, unitDir
}

func writeTaskDir(t *testing.T, root, name, tomlContent string) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if tomlContent != "" {
		if err := os.WriteFile(filepath.Join(dir, "task.toml"), []byte(tomlContent), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestReconcileCreatesUnits(t *testing.T) {
	cfg, tasks, f, unitDir := fixture(t)

	rep, warnings, err := Reconcile(cfg, tasks, Systemctl{Runner: f.Runner, UnitDir: unitDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}

	svc := filepath.Join(unitDir, "agent-daily.service")
	tmr := filepath.Join(unitDir, "agent-daily.timer")
	trigSvc := filepath.Join(unitDir, "agent-watchpr-trig-pr.sh.service")
	trigTmr := filepath.Join(unitDir, "agent-watchpr-trig-pr.sh.timer")
	for _, p := range []string{svc, tmr, trigSvc, trigTmr} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s missing: %v", p, err)
		}
	}

	b, _ := os.ReadFile(svc)
	if !contains(string(b), "X-Token: tok") || !contains(string(b), "http://127.0.0.1:8090/task/daily") {
		t.Errorf("schedule service wrong:\n%s", b)
	}
	b, _ = os.ReadFile(tmr)
	if !contains(string(b), "OnCalendar=Mon *-*-* 08:00:00") || !contains(string(b), "Persistent=true") {
		t.Errorf("schedule timer wrong:\n%s", b)
	}
	b, _ = os.ReadFile(trigSvc)
	if !contains(string(b), "TimeoutStartSec=30s") || !contains(string(b), "pr.sh") {
		t.Errorf("trigger service wrong:\n%s", b)
	}
	if !contains(string(b), filepath.Join(tasks[1].Dir, "trigger", "pr.sh")) {
		t.Errorf("trigger service must run the script in place:\n%s", b)
	}

	// reconcile chmod'ed the script +x (oCIS upload had stripped it)
	fi, err := os.Stat(filepath.Join(tasks[1].Dir, "trigger", "pr.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("exec bits are a unix concept; run this on the Pi")
	}
	if fi.Mode().Perm()&0o111 == 0 {
		t.Error("trigger script should be executable after reconcile")
	}

	if len(rep.Created) != 4 {
		t.Errorf("created = %v", rep.Created)
	}
	var sawReload, sawEnable bool
	for _, c := range f.calls {
		if contains(strings.Join(c, " "), "daemon-reload") {
			sawReload = true
		}
		if contains(strings.Join(c, " "), "enable --now agent-daily.timer") {
			sawEnable = true
		}
	}
	if !sawReload || !sawEnable {
		t.Errorf("daemon-reload/enable calls missing: %v", f.calls)
	}
}

func TestReconcileIdempotent(t *testing.T) {
	cfg, tasks, f, unitDir := fixture(t)
	sysc := Systemctl{Runner: f.Runner, UnitDir: unitDir}

	if _, _, err := Reconcile(cfg, tasks, sysc); err != nil {
		t.Fatal(err)
	}
	n := len(f.calls)
	rep, warnings, err := Reconcile(cfg, tasks, sysc)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Created)+len(rep.Updated)+len(rep.Removed) != 0 {
		t.Errorf("second reconcile should be a no-op, got %+v", rep)
	}
	if len(warnings) != 0 || len(f.calls) != n {
		t.Errorf("idempotent reconcile made noise: %v %v", warnings, f.calls)
	}
}

func TestReconcileRemovesStaleUnits(t *testing.T) {
	cfg, tasks, f, unitDir := fixture(t)
	sysc := Systemctl{Runner: f.Runner, UnitDir: unitDir}

	if _, _, err := Reconcile(cfg, tasks, sysc); err != nil {
		t.Fatal(err)
	}
	// drop the schedule from "daily": its units must be removed
	tomlPath := filepath.Join(tdirOf(tasks), "task.toml")
	if err := os.WriteFile(tomlPath, []byte("template = \"bolt\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tasks2, _, _ := task.Discover([]string{rootOf(tasks)})
	if _, _, err := Reconcile(cfg, tasks2, sysc); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(unitDir, "agent-daily.timer")); !os.IsNotExist(err) {
		t.Error("stale timer should be removed")
	}
	// watchpr still has its schedule: units must survive
	if _, err := os.Stat(filepath.Join(unitDir, "agent-watchpr-trig-pr.sh.timer")); err != nil {
		t.Error("watchpr timer should survive")
	}
}

func TestReconcileMissingScriptWarns(t *testing.T) {
	cfg, tasks, f, unitDir := fixture(t)
	// remove the pr.sh script: its trigger must be skipped with a warning
	if err := os.Remove(filepath.Join(tasks[1].Dir, "trigger", "pr.sh")); err != nil {
		t.Fatal(err)
	}

	rep, warnings, err := Reconcile(cfg, tasks, Systemctl{Runner: f.Runner, UnitDir: unitDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !contains(warnings[0], "no script on disk") {
		t.Errorf("warnings = %v", warnings)
	}
	for _, u := range rep.Created {
		if contains(u, "trig-pr") {
			t.Error("missing-script trigger must not generate units")
		}
	}
	_ = unitDir
}

func TestSortedKeysHelper(t *testing.T) {
	got := sortedKeys(map[string]int{"b": 2, "a": 1})
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("sortedKeys = %v", got)
	}
}

func rootOf(tasks []model.Task) string { return tasks[0].Root }

func tdirOf(tasks []model.Task) string { return tasks[0].Dir }
