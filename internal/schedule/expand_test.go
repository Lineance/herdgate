package schedule

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lineance/herdgate/internal/config"
	"github.com/Lineance/herdgate/internal/model"
	"github.com/Lineance/herdgate/internal/task"
)

const timerTemplate = "[Unit]\nDescription=herdgate {{.Task}}: {{.Label}}\n\n[Timer]\n{{.Lines}}\nUnit={{.Unit}}\n\n[Install]\nWantedBy=timers.target\n"
const pathTemplate = "[Unit]\nDescription=herdgate {{.Task}}: {{.Label}}\n\n[Path]\n{{.Lines}}\nUnit={{.Unit}}\n"

func testRegs() map[string]regTemplate {
	return map[string]regTemplate{
		"timer": {Suffix: "timer", Text: timerTemplate},
		"path":  {Suffix: "path", Text: pathTemplate},
	}
}

func testTask(t *testing.T, tomlBody string) (config.Config, model.Task) {
	t.Helper()
	cfg := config.Defaults()
	cfg.Trigger.Dir = "/trg"
	return cfg, model.Task{Name: "daily", Toml: parseTomlForTest(t, tomlBody)}
}

func parseTomlForTest(t *testing.T, body string) model.TaskToml {
	t.Helper()
	dir := t.TempDir()
	if body != "" {
		if err := os.WriteFile(filepath.Join(dir, "task.toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tm, err := task.ParseTaskToml(dir)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}

func TestSystemdEscape(t *testing.T) {
	if got, want := systemdEscape("/srv/a/b.sh"), "srv-a-b.sh"; got != want {
		t.Errorf("escape = %q, want %q", got, want)
	}
	if got, want := systemdEscape("a b/c.d"), "a\\x20b-c.d"; got != want {
		t.Errorf("escape = %q, want %q", got, want)
	}
}

func TestLoadRegistrations(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "timer.timer"), []byte(timerTemplate), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "BAD.Timer"), []byte(timerTemplate), 0o644); err != nil {
		t.Fatal(err)
	}
	regs, warnings, err := loadRegistrations(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(regs) != 1 || regs["timer"].Suffix != "timer" {
		t.Errorf("regs = %+v", regs)
	}
	if len(warnings) != 1 {
		t.Errorf("warnings = %v", warnings)
	}
	if _, _, err := loadRegistrations(filepath.Join(dir, "missing")); err == nil {
		t.Error("missing dir must error with setup hint")
	}
}

func TestExpandScheduleSugar(t *testing.T) {
	cfg, tk := testTask(t, "[schedule]\noncalendar = [\"Mon..Fri 09:00:00\"]")
	aux, warnings := ExpandTasks(cfg, []model.Task{tk}, testRegs())
	if len(warnings) != 0 || len(aux) != 1 {
		t.Fatalf("aux = %+v warnings = %v", aux, warnings)
	}
	u := aux[0]
	if u.Name != "herd-task-daily.timer" {
		t.Errorf("name = %q", u.Name)
	}
	for _, want := range []string{"OnCalendar=Mon..Fri 09:00:00", "Persistent=true", "Unit=herd-task@daily.service", "[Install]", "WantedBy=timers.target"} {
		if !strings.Contains(u.Content, want) {
			t.Errorf("content missing %q:\n%s", want, u.Content)
		}
	}
}

func TestExpandSchedulePersistentFalse(t *testing.T) {
	cfg, tk := testTask(t, "[schedule]\noncalendar = [\"*-*-* 09:00:00\"]\npersistent = false")
	aux, _ := ExpandTasks(cfg, []model.Task{tk}, testRegs())
	if len(aux) != 1 || !strings.Contains(aux[0].Content, "Persistent=false") {
		t.Errorf("persistent=false not rendered: %+v", aux)
	}
}

func TestExpandGenericPath(t *testing.T) {
	cfg, tk := testTask(t, "[[trigger]]\ntype = \"path\"\nname = \"inbox\"\nlines = [\"PathModified=inbox/\"]")
	aux, warnings := ExpandTasks(cfg, []model.Task{tk}, testRegs())
	if len(warnings) != 0 || len(aux) != 1 {
		t.Fatalf("aux = %+v warnings = %v", aux, warnings)
	}
	u := aux[0]
	if u.Name != "herd-task-daily-trig-inbox.path" {
		t.Errorf("name = %q", u.Name)
	}
	for _, want := range []string{"[Path]", "PathModified=inbox/", "Unit=herd-task@daily.service"} {
		if !strings.Contains(u.Content, want) {
			t.Errorf("content missing %q:\n%s", want, u.Content)
		}
	}
	if strings.Contains(u.Content, "[Install]") {
		t.Error("empty install must omit the section")
	}
}

func TestExpandScriptTrigger(t *testing.T) {
	cfg, tk := testTask(t, "[[trigger]]\nscript = \"check.sh\"\noncalendar = \"*:0/15\"")
	aux, warnings := ExpandTasks(cfg, []model.Task{tk}, testRegs())
	if len(warnings) != 0 || len(aux) != 1 {
		t.Fatalf("aux = %+v warnings = %v", aux, warnings)
	}
	u := aux[0]
	if u.Name != "herd-task-daily-trig-check.sh.timer" {
		t.Errorf("name = %q", u.Name)
	}
	if !strings.Contains(u.Content, "Unit=herd-task-run@trg-check.sh.service") {
		t.Errorf("runner pairing missing:\n%s", u.Content)
	}
}

func TestExpandTemplateMissingUnit(t *testing.T) {
	cfg, tk := testTask(t, "[[trigger]]\nname = \"x\"\nlines = [\"OnCalendar=y\"]")
	regs := map[string]regTemplate{"timer": {Suffix: "timer", Text: "[Unit]\nno pairing here\n"}}
	aux, warnings := ExpandTasks(cfg, []model.Task{tk}, regs)
	if len(aux) != 0 || len(warnings) != 1 {
		t.Errorf("aux = %+v warnings = %v", aux, warnings)
	}
}

func TestExpandWarnings(t *testing.T) {
	cfg, tk := testTask(t, "[[trigger]]\ntype = \"socket\"\nlines = [\"ListenStream=9\"]\n[[trigger]]\nname = \"empty\"\n[[trigger]]\nname = \"daily\"\ntype = \"timer\"\nlines = [\"OnCalendar=x\"]")
	aux, warnings := ExpandTasks(cfg, []model.Task{tk}, testRegs())
	// socket: unknown type; empty: no content lines; the third expands
	if len(warnings) != 2 {
		t.Errorf("warnings = %v", warnings)
	}
	if len(aux) != 1 || aux[0].Name != "herd-task-daily.timer" {
		t.Errorf("aux = %+v", aux)
	}
}

func TestExpandUnsafeLabel(t *testing.T) {
	cfg, tk := testTask(t, "[[trigger]]\nname = \"a/b\"\nlines = [\"OnCalendar=x\"]\n[[trigger]]\nname = \"..\"\nlines = [\"OnCalendar=y\"]")
	aux, warnings := ExpandTasks(cfg, []model.Task{tk}, testRegs())
	if len(aux) != 0 {
		t.Errorf("unsafe labels must not expand: %+v", aux)
	}
	if len(warnings) != 2 {
		t.Errorf("warnings = %v", warnings)
	}
}

func TestSingletonUnits(t *testing.T) {
	cfg := config.Defaults()
	cfg.Trigger.Dir = "/trg"
	units := SingletonUnits(cfg)
	if len(units) != 2 {
		t.Fatalf("units = %v", units)
	}
	alarm := units["herd-task@.service"]
	if !strings.Contains(alarm, "ExecStart=/bin/bash /trg/dispatch.sh %I") {
		t.Errorf("alarm = %q", alarm)
	}
	runner := units["herd-task-run@.service"]
	if !strings.Contains(runner, "ExecStart=/bin/bash %I") {
		t.Errorf("runner = %q", runner)
	}
}

func TestExpandUnsafeScriptRejected(t *testing.T) {
	// finding #2 guard: script names with '/' are rejected as unsafe labels
	// (which also structurally prevents the a/b.sh vs a-b.sh runner-instance
	// collision the escape-collision detector watches for)
	cfg, tk := testTask(t, "[[trigger]]\nscript = \"a/b.sh\"\noncalendar = \"*:0/5\"\n[[trigger]]\nscript = \"a-b.sh\"\noncalendar = \"*:0/7\"")
	aux, warnings := ExpandTasks(cfg, []model.Task{tk}, testRegs())
	if len(aux) != 1 || aux[0].Name != "herd-task-daily-trig-a\\x2db.sh.timer" {
		t.Errorf("only the safe script expands: %+v", aux)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "unsafe") {
		t.Errorf("warnings = %v", warnings)
	}
}
