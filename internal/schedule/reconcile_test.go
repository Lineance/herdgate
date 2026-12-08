package schedule

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Lineance/herdgate/internal/config"
	"github.com/Lineance/herdgate/internal/model"
	"github.com/Lineance/herdgate/internal/task"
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

// fixture builds a hub with a registrations dir (timer template), a trigger
// dir holding pr.sh, and two tasks: daily (schedule sugar) and watchpr
// (script trigger). Returns the config plus the discovered tasks.
func fixture(t *testing.T) (config.Config, []model.Task, *fakeSys, string) {
	t.Helper()
	cfg := config.Defaults()
	cfg.Listen.Token = "tok"

	regDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(regDir, "timer.toml"),
		[]byte("suffix = \"timer\"\ninstall = [\"WantedBy=timers.target\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.Registrations.Dir = regDir

	scriptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(scriptDir, "pr.sh"), []byte("#!/bin/bash\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Trigger.Dir = scriptDir

	root := t.TempDir()
	writeTaskDir(t, root, "daily", "[schedule]\noncalendar = [\"Mon *-*-* 08:00:00\"]\n")
	writeTaskDir(t, root, "watchpr", "[[trigger]]\nscript = \"pr.sh\"\noncalendar = \"*-*-* *:00/15:00\"\n")

	res, err := task.Discover([]string{root})
	if err != nil || len(res.Warnings) != 0 || len(res.Tasks) != 2 {
		t.Fatalf("discover: %+v %v", res, err)
	}

	f := &fakeSys{}
	unitDir := t.TempDir()
	return cfg, res.Tasks, f, unitDir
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

	rep, warnings, err := Reconcile(cfg, tasks, nil, Systemctl{Runner: f.Runner, UnitDir: unitDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}

	single := filepath.Join(unitDir, "herd-task@.service")
	runner := filepath.Join(unitDir, "herd-task-run@.service")
	tmr := filepath.Join(unitDir, "herd-task-daily.timer")
	trigTmr := filepath.Join(unitDir, "herd-task-watchpr-trig-pr.sh.timer")
	for _, p := range []string{single, runner, tmr, trigTmr} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s missing: %v", p, err)
		}
	}

	b, _ := os.ReadFile(single)
	if !contains(string(b), "ExecStart=/bin/bash "+cfg.Trigger.Dir+"/dispatch.sh %I") {
		t.Errorf("alarm singleton wrong:\n%s", b)
	}
	b, _ = os.ReadFile(runner)
	if !contains(string(b), "ExecStart=/bin/bash %I") {
		t.Errorf("runner singleton wrong:\n%s", b)
	}
	b, _ = os.ReadFile(tmr)
	for _, want := range []string{"OnCalendar=Mon *-*-* 08:00:00", "Persistent=true", "Unit=herd-task@daily.service", "WantedBy=timers.target"} {
		if !contains(string(b), want) {
			t.Errorf("schedule timer missing %q:\n%s", want, b)
		}
	}
	b, _ = os.ReadFile(trigTmr)
	wantUnit := "Unit=herd-task-run@" + systemdEscape(filepath.Join(cfg.Trigger.Dir, "pr.sh")) + ".service"
	if !contains(string(b), "OnCalendar=*-*-* *:00/15:00") || !contains(string(b), wantUnit) {
		t.Errorf("trigger timer wrong (want %s):\n%s", wantUnit, b)
	}

	if len(rep.Created) != 4 {
		t.Errorf("created = %v", rep.Created)
	}
	var sawReload, sawEnableDaily, sawEnableTrig, sawEnableSingleton bool
	for _, c := range f.calls {
		j := strings.Join(c, " ")
		if contains(j, "daemon-reload") {
			sawReload = true
		}
		if contains(j, "enable --now herd-task-daily.timer") {
			sawEnableDaily = true
		}
		if contains(j, "enable --now herd-task-watchpr-trig-pr.sh.timer") {
			sawEnableTrig = true
		}
		if contains(j, "@.service") {
			sawEnableSingleton = true
		}
	}
	if !sawReload || !sawEnableDaily || !sawEnableTrig {
		t.Errorf("daemon-reload/enable calls missing: %v", f.calls)
	}
	if sawEnableSingleton {
		t.Errorf("singleton template services must never be enabled: %v", f.calls)
	}
}

func TestReconcileIdempotent(t *testing.T) {
	cfg, tasks, f, unitDir := fixture(t)
	sysc := Systemctl{Runner: f.Runner, UnitDir: unitDir}

	if _, _, err := Reconcile(cfg, tasks, nil, sysc); err != nil {
		t.Fatal(err)
	}
	n := len(f.calls)
	rep, _, err := Reconcile(cfg, tasks, nil, sysc)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Created)+len(rep.Updated)+len(rep.Removed) != 0 {
		t.Errorf("second reconcile should be a no-op, got %+v", rep)
	}
	// read-only is-enabled probes are fine; mutating calls are not (P1-2 probe)
	for _, c := range f.calls[n:] {
		j := strings.Join(c, " ")
		if strings.Contains(j, "daemon-reload") || strings.Contains(j, "enable --now") || strings.Contains(j, "restart") {
			t.Errorf("idempotent reconcile made mutating calls: %s", j)
		}
	}
}

func TestReconcileRemovesStaleUnits(t *testing.T) {
	cfg, tasks, f, unitDir := fixture(t)
	sysc := Systemctl{Runner: f.Runner, UnitDir: unitDir}

	if _, _, err := Reconcile(cfg, tasks, nil, sysc); err != nil {
		t.Fatal(err)
	}
	// drop the schedule from "daily": its units must be removed
	tomlPath := filepath.Join(tasks[0].Dir, "task.toml")
	if err := os.WriteFile(tomlPath, []byte("template = \"bolt\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// a legacy per-task service from the pre-refactor layout is stale too
	legacy := filepath.Join(unitDir, "herd-task-daily.service")
	if err := os.WriteFile(legacy, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, _ := task.Discover([]string{rootOf(tasks)})
	if _, _, err := Reconcile(cfg, res2.Tasks, nil, sysc); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(unitDir, "herd-task-daily.timer")); !os.IsNotExist(err) {
		t.Error("stale timer should be removed")
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Error("stale legacy service should be removed")
	}
	// watchpr still has its trigger: its unit must survive, as must the
	// singletons
	if _, err := os.Stat(filepath.Join(unitDir, "herd-task-watchpr-trig-pr.sh.timer")); err != nil {
		t.Error("watchpr timer should survive")
	}
	if _, err := os.Stat(filepath.Join(unitDir, "herd-task@.service")); err != nil {
		t.Error("alarm singleton should survive")
	}
}

func TestReconcileMissingRegistrationsWarns(t *testing.T) {
	cfg, tasks, f, unitDir := fixture(t)
	cfg.Registrations.Dir = filepath.Join(t.TempDir(), "missing")

	rep, warnings, err := Reconcile(cfg, tasks, nil, Systemctl{Runner: f.Runner, UnitDir: unitDir})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) == 0 || !contains(warnings[0], "registrations dir") {
		t.Errorf("warnings = %v", warnings)
	}
	// the singletons still land, but no auxiliary units do
	if _, err := os.Stat(filepath.Join(unitDir, "herd-task@.service")); err != nil {
		t.Error("singleton should still be written")
	}
	if len(rep.Created) != 2 {
		t.Errorf("created = %v, want the two singletons", rep.Created)
	}
	_ = tasks
}

func TestSortedKeysHelper(t *testing.T) {
	got := sortedKeys(map[string]int{"b": 2, "a": 1})
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("sortedKeys = %v", got)
	}
}

func rootOf(tasks []model.Task) string { return tasks[0].Root }

func TestReconcileEmptyPrefixRefuses(t *testing.T) {
	// finding #12: an empty prefix would mass-remove foreign units
	cfg, tasks, f, unitDir := fixture(t)
	cfg.Systemd.UnitPrefix = ""

	_, _, err := Reconcile(cfg, tasks, nil, Systemctl{Runner: f.Runner, UnitDir: unitDir})
	if err == nil || !strings.Contains(err.Error(), "unit_prefix") {
		t.Fatalf("err = %v, want unit_prefix refusal", err)
	}
	entries, _ := os.ReadDir(unitDir)
	if len(entries) != 0 {
		t.Errorf("refused reconcile must not touch the unit dir, got %v", entries)
	}
}
