package dispatch

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agent-hub/internal/herdr"
	"agent-hub/internal/model"
	"agent-hub/internal/store"
	"agent-hub/internal/task"
)

// fake is a scriptable herdr runner: hc ls reports f.terminals, hc run fails
// f.failRun times before succeeding, hc server start honors f.serverOK.
type fake struct {
	terminals []herdr.Terminal
	runCalls  [][]string
	failRun   int
	serverOK  bool
	serverN   int
}

func (f *fake) runner(argv ...string) (string, error) {
	if len(argv) == 0 || argv[0] != "hc" {
		return "", fmt.Errorf("unexpected invocation %v", argv)
	}
	switch argv[1] {
	case "ls":
		doc := strings.Builder{}
		doc.WriteString(`{"terminals":[`)
		for i, tm := range f.terminals {
			if i > 0 {
				doc.WriteString(",")
			}
			fmt.Fprintf(&doc, `{"address":%q,"name":%q,"state":%q}`, tm.Address, tm.Name, tm.State)
		}
		doc.WriteString("]}")
		return doc.String(), nil
	case "server":
		f.serverN++
		if !f.serverOK {
			return "", fmt.Errorf("server start failed")
		}
		return "", nil
	case "run":
		if f.failRun > 0 {
			f.failRun--
			return "", fmt.Errorf("core down")
		}
		cp := append([]string(nil), argv...)
		f.runCalls = append(f.runCalls, cp)
		return "", nil
	}
	return "", nil
}

func setup(t *testing.T, tomlContent string) (model.Task, *Dispatcher, *fake) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "daily")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	prompt := "Task brief. Workspace is {workspace}. Outcome goes to {outcome}. Dir is {dir}."
	if err := os.WriteFile(filepath.Join(dir, "prompt.md"), []byte(prompt), 0o644); err != nil {
		t.Fatal(err)
	}
	if tomlContent != "" {
		if err := os.WriteFile(filepath.Join(dir, "task.toml"), []byte(tomlContent), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tasks, warnings, err := task.Discover([]string{root})
	if err != nil || len(tasks) != 1 || len(warnings) != 0 {
		t.Fatalf("discover: %v %v %v", tasks, warnings, err)
	}
	tk := tasks[0]
	tk.Paths = task.Resolve(tk.Dir, tk.Toml)

	f := &fake{serverOK: true}
	hc := herdr.Client{HC: "hc", Runner: f.runner, TplDir: t.TempDir()} // empty dir: bolt.md missing
	d := &Dispatcher{HC: &hc, Events: store.New(10), DefaultTemplate: "bolt"}
	return tk, d, f
}

func TestDispatchFreshIdle(t *testing.T) {
	tk, d, f := setup(t, "")
	res := d.Dispatch(tk, "", "webhook")

	if !res.Dispatched || res.HTTPCode != 202 {
		t.Fatalf("result = %+v", res)
	}
	if len(f.runCalls) != 1 {
		t.Fatalf("run calls = %v", f.runCalls)
	}
	argv := f.runCalls[0]
	want := []string{"hc", "run", "--bg", "--name", "daily",
		"--cwd", filepath.Join(tk.Dir, "workspace"), "bolt"}
	if !reflect.DeepEqual(argv[:len(want)], want) {
		t.Errorf("argv prefix = %v, want %v", argv[:len(want)], want)
	}
	for _, a := range argv {
		if a == "--continue" {
			t.Errorf("fresh mode must not use --continue: %v", argv)
		}
	}
	last := argv[len(argv)-1]
	if !strings.Contains(last, filepath.Join(tk.Dir, "workspace")) {
		t.Errorf("placeholders not injected: %q", last)
	}
}

func TestDispatchAppendResumes(t *testing.T) {
	tk, d, f := setup(t, "[run]\nmode = \"append\"")
	res := d.Dispatch(tk, "follow up", "webhook")

	if !res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	if len(f.runCalls) != 1 {
		t.Fatalf("run calls = %v", f.runCalls)
	}
	if !contains(f.runCalls[0], "--continue") {
		t.Errorf("append mode must append --continue: %v", f.runCalls[0])
	}
	last := f.runCalls[0][len(f.runCalls[0])-1]
	if !strings.Contains(last, "follow up") {
		t.Errorf("message not delivered: %q", last)
	}
}

func TestDispatchBusyIgnored(t *testing.T) {
	tk, d, f := setup(t, "")
	f.terminals = []herdr.Terminal{{Address: "t9", Name: "daily", State: "live"}}

	res := d.Dispatch(tk, "", "webhook")
	if res.Dispatched || res.Ignored != "busy" || res.HTTPCode != 202 {
		t.Fatalf("result = %+v", res)
	}
	if len(f.runCalls) != 0 {
		t.Errorf("busy task must not spawn, got %v", f.runCalls)
	}
	evs := d.Events.All()
	if len(evs) != 1 || evs[0].Result != "ignored-busy" || evs[0].Source != "webhook" {
		t.Errorf("events = %+v", evs)
	}
}

func TestDispatchNotFound(t *testing.T) {
	tk, d, _ := setup(t, "")
	if err := os.Remove(tk.PromptPath); err != nil {
		t.Fatal(err)
	}
	res := d.Dispatch(tk, "", "webhook")
	if res.HTTPCode != 404 || res.Result != "not-found" {
		t.Fatalf("result = %+v", res)
	}
}

func TestDispatchCoreDownRetry(t *testing.T) {
	tk, d, f := setup(t, "")
	f.failRun = 1 // first hc run fails with "core down"

	res := d.Dispatch(tk, "", "webhook")
	if !res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	if f.serverN != 1 {
		t.Errorf("hc server start called %d times, want 1", f.serverN)
	}
}

func TestEventsRecorded(t *testing.T) {
	tk, d, _ := setup(t, "")
	d.Dispatch(tk, "", "webhook")

	evs := d.Events.All()
	if len(evs) != 1 || evs[0].Task != "daily" || evs[0].Result != "dispatched" || evs[0].Source != "webhook" {
		t.Errorf("events = %+v", evs)
	}
}

func contains(argv []string, s string) bool {
	for _, a := range argv {
		if a == s {
			return true
		}
	}
	return false
}
