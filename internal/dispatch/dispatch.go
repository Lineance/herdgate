// Package dispatch implements the spec §4.3 state machine. Step 1 (locate the
// task) belongs to the caller; this package covers steps 2-7.
package dispatch

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lineance/herdgate/internal/herdr"
	"github.com/Lineance/herdgate/internal/model"
	"github.com/Lineance/herdgate/internal/store"
	"github.com/Lineance/herdgate/internal/task"
)

// Dispatcher holds the dependencies of the spec §4.3 state machine.
// Dispatch serializes on mu: the check-then-act pair must not interleave,
// otherwise concurrent triggers double-spawn (review P1-7).
type Dispatcher struct {
	HC              *herdr.Client
	Events          *store.Ring
	DefaultTemplate string

	mu sync.Mutex
}

// Dispatch runs one trigger through the spec §4.3 state machine.
// source is a free-form self-reported tag (timer unit says "timer", the CLI
// says "manual", HTTP arrivals default to "webhook"); it is informational only.
// task.Paths must already be resolved; EnsureDirs runs here.
func (d *Dispatcher) Dispatch(t model.Task, message, source string) model.DispatchResult {
	d.mu.Lock()
	defer d.mu.Unlock()

	res := model.DispatchResult{HTTPCode: 202}
	defer d.record(t.Name, source, &res)

	// step 1: prompt.md must exist; read it once (P2-5: no second read that
	// could race with deletion and dispatch placeholder text as the prompt).
	prompt, err := os.ReadFile(t.PromptPath)
	if os.IsNotExist(err) {
		res.HTTPCode = 404
		res.Result = "not-found"
		res.Ignored = "task not found"
		slog.Warn("dispatch: prompt.md missing", "task", t.Name)
		return res
	}
	if err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		slog.Error("dispatch: prompt.md unreadable", "task", t.Name, "err", err)
		return res
	}

	// step 2: only a LIVE terminal is busy; finished/idle terminals are
	// execution history and must be re-dispatched (P0-1).
	terms, err := d.ensureCore(func() ([]herdr.Terminal, error) { return d.HC.LsAll() })
	if err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		slog.Error("dispatch: herdr unavailable", "task", t.Name, "err", err)
		return res
	}
	if liveTerminal(terms, t.Name) {
		res.Ignored = "busy"
		res.Result = "ignored-busy"
		slog.Warn("dispatch ignored, task busy", "task", t.Name)
		return res
	}

	// steps 3-4: toml defaults + paths (resolved by caller); ensure dirs.
	if err := task.EnsureDirs(t.Paths); err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		slog.Error("dispatch: ensure dirs", "task", t.Name, "err", err)
		return res
	}

	// step 5: effective template — task-level template.md > task.toml > hub default;
	// task-level templates are registered by reconcile as task-<name> (spec §5)
	name := t.Toml.Template
	if name == "" {
		if _, serr := os.Stat(filepath.Join(t.Dir, "template.md")); serr == nil {
			name = "task-" + t.Name
		}
	}
	if name == "" {
		name = d.DefaultTemplate
	}
	argv, instructions, err := d.HC.TemplateCommand(name)
	if err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		slog.Error("dispatch: template", "task", t.Name, "err", err)
		return res
	}
	first := assemble(instructions, string(prompt), message, t.Paths)

	// step 6: spawn; append mode resumes the latest session via --continue.
	runArgv := argv
	if t.Toml.Run.Mode == "append" {
		runArgv = append(runArgv, "--continue")
	}
	// ttl=rm: native remove-on-exit (spec §3.3, P1-1).
	if t.Toml.Terminal.TTL == "rm" {
		runArgv = append(runArgv, "--rm")
	}
	if err := d.HC.RunBG(t.Name, t.Paths.Workspace, runArgv, first); err != nil {
		// spec §7: try to bring the herdr core up once, then retry (P1-8).
		slog.Warn("dispatch: run failed, trying hc server start", "task", t.Name, "err", err)
		if serr := d.HC.ServerStart(); serr != nil {
			res.HTTPCode = 500
			res.Result = "error"
			res.Ignored = fmt.Sprintf("run: %v; server start: %v", err, serr)
			return res
		}
		if err = d.HC.RunBG(t.Name, t.Paths.Workspace, runArgv, first); err != nil {
			res.HTTPCode = 500
			res.Result = "error"
			res.Ignored = err.Error()
			slog.Error("dispatch: run after recovery", "task", t.Name, "err", err)
			return res
		}
	}

	// step 7 (lazy, P1-1): sweep finished terminals of this task past TTL.
	d.sweep(t, terms)

	res.Dispatched = true
	res.Result = "dispatched"
	return res
}

// ensureCore runs op; on failure tries `hc server start` once and retries op
// exactly once (P1-8, spec §7). Shared by every herdr call path.
func (d *Dispatcher) ensureCore(op func() ([]herdr.Terminal, error)) ([]herdr.Terminal, error) {
	terms, err := op()
	if err == nil {
		return terms, nil
	}
	slog.Warn("dispatch: herdr unavailable, trying hc server start", "err", err)
	if serr := d.HC.ServerStart(); serr != nil {
		return nil, fmt.Errorf("herdr unavailable: %v; server start: %v", err, serr)
	}
	return op()
}

// sweep removes finished terminals of this task older than ttl (P1-1).
// forever sweeps nothing; rm terminals never linger (handled by --rm).
func (d *Dispatcher) sweep(t model.Task, terms []herdr.Terminal) {
	ttl := t.Toml.Terminal.TTL
	if ttl == "" || ttl == "forever" || ttl == "rm" {
		return
	}
	dur, err := time.ParseDuration(ttl)
	if err != nil {
		slog.Warn("dispatch: bad ttl, treating as forever", "task", t.Name, "ttl", ttl)
		return
	}
	for i := range terms {
		tm := &terms[i]
		if tm.State != "finished" || (tm.Name != t.Name && tm.Address != t.Name) {
			continue
		}
		// parse in local time: the started stamp was formatted from local Now
		st, perr := time.ParseInLocation("2006-01-02 15:04:05", tm.Started, time.Local)
		if perr != nil || time.Since(st) <= dur {
			continue
		}
		if err := d.HC.Rm(tm.Address); err != nil {
			slog.Warn("dispatch: ttl sweep rm failed", "terminal", tm.Address, "err", err)
		}
	}
}

func (d *Dispatcher) record(task, source string, res *model.DispatchResult) {
	result := res.Result
	if result == "" && res.Dispatched {
		result = "dispatched"
	}
	d.Events.Add(model.Event{Task: task, Source: source, Result: result})
}

// liveTerminal reports whether a live terminal matches a task by name/address.
func liveTerminal(terms []herdr.Terminal, name string) bool {
	for i := range terms {
		if (terms[i].Name == name || terms[i].Address == name) && terms[i].State == "live" {
			return true
		}
	}
	return false
}

// assemble builds the first message: template instructions + prompt
// (+ optional message), with path placeholders replaced (spec §4.3 step 5).
func assemble(instructions, prompt, message string, p model.Paths) string {
	var b strings.Builder
	if instructions != "" {
		b.WriteString(instructions)
		b.WriteString("\n\n")
	}
	b.WriteString(prompt)
	if message != "" {
		b.WriteString("\n\n")
		b.WriteString(message)
	}
	return inject(b.String(), p)
}

// inject replaces the documented placeholders with resolved paths.
func inject(s string, p model.Paths) string {
	return strings.NewReplacer(
		"{dir}", p.Dir,
		"{workspace}", p.Workspace,
		"{outcome}", p.Outcome,
	).Replace(s)
}
