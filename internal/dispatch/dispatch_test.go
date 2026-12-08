package dispatch

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lineance/herdgate/internal/herdr"
	"github.com/Lineance/herdgate/internal/model"
	"github.com/Lineance/herdgate/internal/store"
	"github.com/Lineance/herdgate/internal/task"
)

// fake is a scriptable, concurrency-safe herdr runner:
//   - hc ls reports f.terminals
//   - hc run fails f.failRun times, then records the call and registers a
//     live terminal for the --name value (simulating herdr state)
//   - hc rm removes that terminal (recorded in f.rmCalls)
//   - hc server start honors f.serverOK
type fake struct {
	status     string
	sendCalls  []string
	mu         sync.Mutex
	failNextLs bool // next hc ls fails (simulates core down)
	terminals  []herdr.Terminal
	runCalls   [][]string
	rmCalls    []string
	failRun    int
	serverOK   bool
	serverN    int
	started    string   // Started timestamp for terminals spawned by run
	sleepRun   bool     // small sleep on run, for concurrency tests
	machines   []string // names reported by hc machine ls
	execCalls  [][]string
}

func (f *fake) runner(argv ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(argv) == 0 || argv[0] != "hc" {
		return "", fmt.Errorf("unexpected invocation %v", argv)
	}
	switch argv[1] {
	case "machine":
		doc := strings.Builder{}
		doc.WriteString(`{"machines":[`)
		for i, m := range f.machines {
			if i > 0 {
				doc.WriteString(",")
			}
			fmt.Fprintf(&doc, `{"name":%q}`, m)
		}
		doc.WriteString("]}")
		return doc.String(), nil
	case "exec":
		cp := append([]string(nil), argv...)
		f.execCalls = append(f.execCalls, cp)
		return "", nil
	case "ls":
		if f.failNextLs {
			f.failNextLs = false
			return "", fmt.Errorf("core down")
		}
		doc := strings.Builder{}
		doc.WriteString(`{"terminals":[`)
		for i, tm := range f.terminals {
			if i > 0 {
				doc.WriteString(",")
			}
			fmt.Fprintf(&doc, `{"address":%q,"name":%q,"state":%q,"started":%q}`,
				tm.Address, tm.Name, tm.State, tm.Started)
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
		if f.sleepRun {
			time.Sleep(20 * time.Millisecond)
		}
		name := ""
		for i, a := range argv {
			if a == "--name" && i+1 < len(argv) {
				name = argv[i+1]
			}
		}
		f.terminals = append(f.terminals, herdr.Terminal{
			Address: "t-" + name, Name: name, State: "live", Started: f.started,
		})
		return "", nil
	case "get":
		doc := map[string]any{"address": argv[len(argv)-1]}
		if f.status != "" {
			doc["status"] = f.status
		}
		b, _ := json.Marshal(doc)
		return string(b), nil
	case "send":
		f.sendCalls = append(f.sendCalls, argv[len(argv)-1])
		return "", nil
	case "rm":
		target := argv[len(argv)-1]
		f.rmCalls = append(f.rmCalls, target)
		kept := f.terminals[:0]
		for _, tm := range f.terminals {
			if tm.Name != target && tm.Address != target {
				kept = append(kept, tm)
			}
		}
		f.terminals = kept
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
	res, err := task.Discover([]string{root})
	if err != nil || len(res.Tasks) != 1 || len(res.Warnings) != 0 {
		t.Fatalf("discover: %+v %v", res, err)
	}
	tk := res.Tasks[0]
	tk.Paths = task.Resolve(tk.Dir, tk.Toml)

	f := &fake{serverOK: true, started: time.Now().Format("2006-01-02 15:04:05")}
	hc := herdr.Client{HC: "hc", Runner: f.runner, TplDir: t.TempDir()} // empty dir: bolt.md missing
	d := &Dispatcher{HC: &hc, Events: store.New(50), DefaultTemplate: "default"}
	return tk, d, f
}

func TestDispatchFreshIdle(t *testing.T) {
	tk, d, f := setup(t, "")
	res := d.Dispatch(tk, "", "manual")

	if !res.Dispatched || res.HTTPCode != 202 {
		t.Fatalf("result = %+v", res)
	}
	if len(f.runCalls) != 1 {
		t.Fatalf("run calls = %v", f.runCalls)
	}
	argv := f.runCalls[0]
	want := []string{"hc", "run", "--bg", "--name", "daily",
		"--cwd", filepath.Join(tk.Dir, "workspace"), "default"}
	if !reflect.DeepEqual(argv[:len(want)], want) {
		t.Errorf("argv prefix = %v, want %v", argv[:len(want)], want)
	}
	for _, a := range argv {
		if a == "--continue" || a == "--rm" {
			t.Errorf("fresh/forever must not add %q: %v", a, argv)
		}
	}
	last := argv[len(argv)-1]
	if !strings.Contains(last, filepath.Join(tk.Dir, "workspace")) {
		t.Errorf("placeholders not injected: %q", last)
	}
}

// P0-1 regression: a finished terminal is history, not a busy task.
func TestDispatchFinishedRedispatch(t *testing.T) {
	tk, d, f := setup(t, "")
	f.terminals = []herdr.Terminal{{Address: "t-daily", Name: "daily", State: "finished"}}

	res := d.Dispatch(tk, "", "manual")
	if !res.Dispatched {
		t.Fatalf("finished terminal must redispatch, got %+v", res)
	}
	if len(f.runCalls) != 1 {
		t.Errorf("run calls = %v", f.runCalls)
	}
}

// fresh mode starts a new session once the previous turn has ended (status
// done/idle); releasing that husk itself stays the operator's job.
func TestDispatchFreshSpawnsAfterDone(t *testing.T) {
	tk, d, f := setup(t, "")
	f.status = "done"
	f.terminals = []herdr.Terminal{{Address: "t9", Name: "daily", State: "live"}}

	res := d.Dispatch(tk, "", "webhook")
	if !res.Dispatched || res.HTTPCode != 202 {
		t.Fatalf("result = %+v", res)
	}
	if len(f.runCalls) != 1 {
		t.Errorf("fresh mode must spawn a new session, got %v", f.runCalls)
	}
	if len(f.sendCalls) != 0 {
		t.Errorf("fresh mode must not send into the live session: %v", f.sendCalls)
	}
}

// fresh mode skips a live session that is still working: two agents on one task
// at the same time are never wanted.
func TestDispatchFreshSkipsWorking(t *testing.T) {
	tk, d, f := setup(t, "")
	f.status = "working"
	f.terminals = []herdr.Terminal{{Address: "t9", Name: "daily", State: "live"}}

	res := d.Dispatch(tk, "", "webhook")
	if res.Dispatched || res.Ignored != "busy" || res.HTTPCode != 202 {
		t.Fatalf("result = %+v", res)
	}
	if len(f.runCalls) != 0 {
		t.Errorf("must not spawn while working: %v", f.runCalls)
	}
}

// append mode steers a trigger into the live session instead of spawning.
func TestDispatchAppendSendsIntoLive(t *testing.T) {
	tk, d, f := setup(t, "[run]\nmode = \"append\"")
	f.terminals = []herdr.Terminal{{Address: "t9", Name: "daily", State: "live"}}

	res := d.Dispatch(tk, "more work", "webhook")
	if !res.Injected || res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	if len(f.runCalls) != 0 {
		t.Errorf("append with a live session must not spawn: %v", f.runCalls)
	}
	if len(f.sendCalls) != 1 || f.sendCalls[0] != "more work" {
		t.Errorf("send calls = %v", f.sendCalls)
	}
}

func TestDispatchPromptMissing(t *testing.T) {
	tk, d, _ := setup(t, "")
	if err := os.Remove(tk.PromptPath); err != nil {
		t.Fatal(err)
	}
	res := d.Dispatch(tk, "", "manual")
	if res.HTTPCode != 404 || res.Result != "not-found" {
		t.Fatalf("result = %+v", res)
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

func TestDispatchCoreDownRetry(t *testing.T) {
	tk, d, f := setup(t, "")
	f.failRun = 1 // first hc run fails with "core down"

	res := d.Dispatch(tk, "", "manual")
	if !res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	if f.serverN != 1 {
		t.Errorf("hc server start called %d times, want 1", f.serverN)
	}
}

func TestDispatchLsAllDownRecovers(t *testing.T) {
	tk, d, f := setup(t, "")
	f.failNextLs = true

	res := d.Dispatch(tk, "", "manual")
	if !res.Dispatched {
		t.Fatalf("ls failure recovery: result = %+v", res)
	}
}

func TestDispatchTTLRmFlag(t *testing.T) {
	tk, d, f := setup(t, "[terminal]\nttl = \"rm\"")
	res := d.Dispatch(tk, "", "manual")
	if !res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	if !contains(f.runCalls[0], "--rm") {
		t.Errorf("ttl=rm must append --rm: %v", f.runCalls[0])
	}
}

func TestDispatchTTLSweep(t *testing.T) {
	tk, d, f := setup(t, "[terminal]\nttl = \"1h\"")
	stale := time.Now().Add(-2 * time.Hour).Format("2006-01-02 15:04:05")
	f.terminals = []herdr.Terminal{{
		Address: "t-old", Name: "daily", State: "finished", Started: stale,
	}}

	res := d.Dispatch(tk, "", "manual")
	if !res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	if len(f.rmCalls) != 1 || f.rmCalls[0] != "t-old" {
		t.Errorf("sweep should rm the stale finished terminal, got %v", f.rmCalls)
	}
}

func TestDispatchTaskLocalTemplate(t *testing.T) {
	tk, d, f := setup(t, "")
	// the task folder ships its own template (frontmatter command + body);
	// dispatch upserts it into TplDir as task-<name>.md, so edits take
	// effect at once without a reconcile
	tpl := "---\nname: task-daily\ncommand: /bin/echo\n---\nTEMPLATE-INSTRUCTIONS"
	if err := os.WriteFile(filepath.Join(tk.Dir, "template.md"), []byte(tpl), 0o644); err != nil {
		t.Fatal(err)
	}

	res := d.Dispatch(tk, "", "manual")
	if !res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	reg, err := os.ReadFile(filepath.Join(d.HC.TplDir, "task-daily.md"))
	if err != nil || string(reg) != tpl {
		t.Errorf("upserted template = %q (%v), want %q", reg, err, tpl)
	}
	argv := f.runCalls[0]
	if !contains(argv, "/bin/echo") {
		t.Errorf("task-local template command not used: %v", argv)
	}
	last := argv[len(argv)-1]
	if !strings.Contains(last, "TEMPLATE-INSTRUCTIONS") || !strings.Contains(last, "Task brief") {
		t.Errorf("first message should combine template body + prompt.md: %q", last)
	}
}

func TestDispatchTTLSweepKeepsFresh(t *testing.T) {
	tk, d, f := setup(t, "[terminal]\nttl = \"1h\"")
	fresh := time.Now().Format("2006-01-02 15:04:05")
	f.terminals = []herdr.Terminal{{
		Address: "t-new", Name: "daily", State: "finished", Started: fresh,
	}}

	res := d.Dispatch(tk, "", "manual")
	if !res.Dispatched {
		t.Fatalf("result = %+v", res)
	}
	if len(f.rmCalls) != 0 {
		t.Errorf("fresh finished terminal must be kept, rm = %v", f.rmCalls)
	}
}

// P1-7 regression: concurrent triggers must not double-spawn.
func TestDispatchConcurrentSingleSpawn(t *testing.T) {
	tk, d, f := setup(t, "")
	f.sleepRun = true

	const n = 5
	var wg sync.WaitGroup
	var mu sync.Mutex
	ignored := 0
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res := d.Dispatch(tk, "", "webhook")
			mu.Lock()
			defer mu.Unlock()
			if res.Ignored != "" {
				ignored++
			}
		}()
	}
	wg.Wait()

	if len(f.runCalls) != 1 {
		t.Errorf("concurrent triggers spawned %d agents, want 1 (runs=%v)", len(f.runCalls), f.runCalls)
	}
	if ignored != n-1 {
		t.Errorf("ignored = %d, want %d", ignored, n-1)
	}
}

func TestEventsRecorded(t *testing.T) {
	tk, d, _ := setup(t, "")
	d.Dispatch(tk, "", "manual")

	evs := d.Events.All()
	if len(evs) != 1 || evs[0].Task != "daily" || evs[0].Result != "dispatched" || evs[0].Source != "manual" {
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
