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
)

// Dispatcher holds the dependencies of the spec §4.3 state machine.
// Dispatch serializes on mu: the check-then-act pair must not interleave,
// otherwise concurrent triggers double-spawn (review P1-7).
type Dispatcher struct {
	HC              *herdr.Client
	Events          *store.Ring
	Log             *store.Log // daily JSONL event log; nil-safe
	DefaultTemplate string

	mu sync.Mutex
}

// Dispatch runs one trigger through the spec §4.3 state machine.
// source is a free-form self-reported tag (timer unit says "timer", the CLI
// says "manual", HTTP arrivals default to "webhook"); it is informational only.
// task.Paths must already be resolved; EnsureDirs runs here.
func (d *Dispatcher) Dispatch(t model.Task, message, source string) model.DispatchResult {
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
	// execution history and must be re-dispatched (P0-1). The check is
	// local-only: remote (machine) terminals are invisible until hc ls
	// aggregates them — a double dispatch of a remote task is caught by
	// hc's unique live names instead (accepted §9 trade-off).
	terms, err := withCoreRecovery(d, d.HC.LsAll)
	if err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		slog.Error("dispatch: herdr unavailable", "task", t.Name, "err", err)
		return res
	}
	// mode decides what a live terminal means: append sends the trigger into the
	// running session (one more message in the same conversation); fresh starts an
	// independent session, but only once the previous turn has ended — two agents
	// on one task at the same time are never wanted. Releasing a finished session
	// stays the operator's business (ttl, hc rm).
	if addr := liveTerminalAddr(terms, t.Name); addr != "" && t.Toml.Run.Mode != "append" {
		switch d.HC.Status(addr) {
		case "done", "idle":
			// previous turn over: fall through and spawn a fresh session
		default:
			res.Ignored = "busy"
			res.Result = "ignored-busy"
			slog.Warn("dispatch ignored, task still working", "task", t.Name, "terminal", addr)
			return res
		}
	}
	if addr := liveTerminalAddr(terms, t.Name); addr != "" && t.Toml.Run.Mode == "append" {
		payload := message
		if payload == "" {
			payload = string(prompt)
		}
		if err := d.HC.Send(addr, payload); err != nil {
			res.HTTPCode = 500
			res.Result = "error"
			res.Ignored = err.Error()
			slog.Error("dispatch: send into live terminal", "task", t.Name, "terminal", addr, "err", err)
			return res
		}
		res.Injected = true
		res.Result = "injected"
		return res
	}

	// steps 3-4: toml defaults + paths (resolved by caller); validate the
	// machine (spec §9) and ensure dirs — locally or on the task's machine.
	if machine := t.Toml.Node.Machine; machine != "" {
		ok, merr := withCoreRecovery(d, func() (bool, error) { return d.HC.MachineExists(machine) })
		if merr != nil {
			res.HTTPCode, res.Result, res.Ignored = 500, "error", fmt.Sprintf("machine ls: %v", merr)
			return res
		}
		if !ok {
			slog.Warn("dispatch: unknown machine", "task", t.Name, "machine", machine)
			res.HTTPCode, res.Result, res.Ignored = 500, "error", "unknown machine: "+machine
			return res
		}
	}
	if err := d.HC.EnsureDirs(t.Toml.Node.Machine, t.Paths.Workspace, t.Paths.Outcome); err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		slog.Error("dispatch: ensure dirs", "task", t.Name, "err", err)
		return res
	}

	// the remaining check-then-act pair (busy → run) must not interleave
	// (P1-7); everything above is idempotent pre-flight (finding #3: a
	// slow machine must not stall every other dispatch)
	d.mu.Lock()
	defer d.mu.Unlock()

	// step 5: effective template — task-level template.md > task.toml > hub
	// default; a task-local template is upserted into the herdr templates dir
	// right here, so edits take effect at the next dispatch (spec §5)
	name := t.Toml.Template
	tplPath := filepath.Join(t.Dir, "template.md")
	if name == "" {
		if b, serr := os.ReadFile(tplPath); serr == nil {
			name = "task-" + t.Name
			if uerr := d.HC.UpsertTemplate(name, string(b)); uerr != nil {
				// finding #4: never dispatch against a half-registered template
				slog.Warn("dispatch: task template upsert failed, falling back to hub default", "task", t.Name, "err", uerr)
				name = ""
			}
		} else if !os.IsNotExist(serr) {
			slog.Warn("dispatch: task template unreadable", "task", t.Name, "err", serr)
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
	rmOnExit := t.Toml.Terminal.TTL == "rm"
	if err := d.HC.RunBG(t.Name, t.Paths.Workspace, runArgv, first, rmOnExit, t.Toml.Node.Machine); err != nil {
		// spec §7: try to bring the herdr core up once, then retry (P1-8).
		slog.Warn("dispatch: run failed, trying hc server start", "task", t.Name, "err", err)
		if serr := d.HC.ServerStart(); serr != nil {
			res.HTTPCode = 500
			res.Result = "error"
			res.Ignored = fmt.Sprintf("run: %v; server start: %v", err, serr)
			return res
		}
		if err = d.HC.RunBG(t.Name, t.Paths.Workspace, runArgv, first, rmOnExit, t.Toml.Node.Machine); err != nil {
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

// withCoreRecovery runs op, retrying once after `hc server start` on
// failure (P1-8, spec §7). One helper for every herdr call path.
func withCoreRecovery[T any](d *Dispatcher, op func() (T, error)) (T, error) {
	v, err := op()
	if err == nil {
		return v, nil
	}
	slog.Warn("dispatch: herdr unavailable, trying hc server start", "err", err)
	if serr := d.HC.ServerStart(); serr != nil {
		var zero T
		return zero, fmt.Errorf("herdr unavailable: %v; server start: %v", err, serr)
	}
	return op()
}

// sweep removes finished terminals of this task older than ttl (P1-1).
// forever sweeps nothing; rm terminals never linger (handled by --rm).
// Local-only: remote terminals are invisible to hc ls here (spec §9).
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
		if perr != nil {
			slog.Warn("dispatch: ttl sweep cannot parse Started", "terminal", tm.Address, "started", tm.Started) // finding #17
			continue
		}
		if time.Since(st) <= dur {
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
	e := model.Event{Time: time.Now().Format("2006-01-02 15:04:05"), Task: task, Source: source, Result: result}
	if err := d.Log.Append(e); err != nil {
		slog.Warn("dispatch: event log append failed", "task", task, "err", err)
	}
	d.Events.Add(e)
}

// liveTerminalAddr returns the address of the task's live terminal, or "".
func liveTerminalAddr(terms []herdr.Terminal, name string) string {
	for i := range terms {
		if terms[i].State != "live" {
			continue
		}
		if terms[i].Name == name || terms[i].Address == name {
			return terms[i].Address
		}
	}
	return ""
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
