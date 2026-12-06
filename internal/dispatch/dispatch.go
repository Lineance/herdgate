// Package dispatch implements the spec §4.3 state machine. Step 1 (locate the
// task) belongs to the caller; this package covers steps 2-7.
package dispatch

import (
	"fmt"
	"os"
	"strings"

	"agent-hub/internal/herdr"
	"agent-hub/internal/model"
	"agent-hub/internal/store"
	"agent-hub/internal/task"
)

// Dispatcher holds the dependencies of the spec §4.3 state machine.
type Dispatcher struct {
	HC              *herdr.Client
	Events          *store.Ring
	DefaultTemplate string // hub.toml template, used when task.toml has none
}

// Dispatch runs one trigger through the spec §4.3 state machine.
// source is a free-form self-reported tag (timer unit says "timer", the CLI
// says "manual", HTTP arrivals default to "webhook"); it is informational only.
// task.Paths must already be resolved; EnsureDirs runs here.
func (d *Dispatcher) Dispatch(t model.Task, message, source string) model.DispatchResult {
	res := model.DispatchResult{HTTPCode: 202}
	defer d.record(t.Name, source, &res)

	// 1. locate: prompt.md must exist (the caller resolved the task from it).
	if _, err := os.Stat(t.PromptPath); err != nil {
		res.HTTPCode = 404
		res.Result = "not-found"
		res.Ignored = "task not found"
		return res
	}

	// 2. terminal state: running tasks ignore every trigger, both modes.
	running := false
	if terms, err := d.HC.LsAll(); err == nil {
		running = findTerminal(terms, t.Name) != nil
	} else {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = fmt.Sprintf("herdr unavailable: %v", err)
		return res
	}
	if running {
		res.Ignored = "busy"
		res.Result = "ignored-busy"
		return res
	}

	// 3. task.toml was parsed by the caller with defaults merged.
	// 4. paths: workspace/outcome are resolved by the caller (task.Resolve).
	if err := task.EnsureDirs(t.Paths); err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		return res
	}

	// 5. template command + instructions, then placeholder injection.
	name := t.Toml.Template
	if name == "" {
		name = d.DefaultTemplate
	}
	argv, instructions, err := d.HC.TemplateCommand(name)
	if err != nil {
		res.HTTPCode = 500
		res.Result = "error"
		res.Ignored = err.Error()
		return res
	}
	first := assemble(instructions, mustRead(t.PromptPath), message, t.Paths)

	// 6. spawn: append mode resumes the latest session via --continue.
	runArgv := argv
	if t.Toml.Run.Mode == "append" {
		runArgv = append(runArgv, "--continue")
	}
	if err := d.HC.RunBG(t.Name, t.Paths.Workspace, runArgv, first); err != nil {
		// spec §7: try to bring the herdr core up once, then retry.
		if serr := d.HC.ServerStart(); serr == nil {
			err = d.HC.RunBG(t.Name, t.Paths.Workspace, runArgv, first)
		}
		if err != nil {
			res.HTTPCode = 500
			res.Result = "error"
			res.Ignored = err.Error()
			return res
		}
	}
	res.Dispatched = true
	res.Result = "dispatched"
	return res
}

func (d *Dispatcher) record(task, source string, res *model.DispatchResult) {
	result := res.Result
	if result == "" {
		switch {
		case res.Injected:
			result = "injected"
		case res.Dispatched:
			result = "dispatched"
		}
	}
	d.Events.Add(model.Event{Task: task, Source: source, Result: result})
}

// findTerminal matches a terminal by name or address.
func findTerminal(terms []herdr.Terminal, name string) *herdr.Terminal {
	for i := range terms {
		if terms[i].Name == name || terms[i].Address == name {
			return &terms[i]
		}
	}
	return nil
}

// assemble builds the first message: template instructions + prompt.md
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
	r := strings.NewReplacer(
		"{dir}", p.Dir,
		"{workspace}", p.Workspace,
		"{outcome}", p.Outcome,
	)
	return r.Replace(s)
}

// mustRead reports read failures as inline content so the state machine stays
// linear (prompt.md existence is checked by the caller).
func mustRead(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(prompt.md unreadable: %v)", err)
	}
	return string(b)
}
