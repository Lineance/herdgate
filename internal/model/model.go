// Package model holds shared types used across agent-hub packages.
package model

// Paths is the resolved working layout for one task (spec §4.3 step 4).
type Paths struct {
	Dir       string // definition folder: <root>/<name> (input files may live here)
	Workspace string // agent cwd (from [paths].workspace or default <dir>/workspace)
	Outcome   string // artifact dir (from [paths].outcome or default = Workspace)
}

// TriggerToml configures one script trigger in <task>/trigger/<key> (spec §4.7).
type TriggerToml struct {
	OnCalendar string `toml:"oncalendar"` // schedule for the generated timer
	Timeout    string `toml:"timeout"`    // systemd TimeoutStartSec for the script
}

// TaskToml is the parsed task.toml. Every field is optional (spec §3.3).
type TaskToml struct {
	Template string `toml:"template"` // herdr template name; empty = hub default
	Paths    struct {
		Workspace string `toml:"workspace"` // agent cwd;empty = <dir>/workspace
		Outcome   string `toml:"outcome"`   // artifact dir;empty = workspace
	} `toml:"paths"`
	Schedule struct { // presence of oncalendar = scheduled task
		OnCalendar []string `toml:"oncalendar"`
		Persistent *bool    `toml:"persistent"` // nil = true
	} `toml:"schedule"`
	Run struct {
		Mode string `toml:"mode"` // "fresh" (default) | "append"
	} `toml:"run"`
	Terminal struct {
		TTL string `toml:"ttl"` // "forever" (default) | "rm" | duration
	} `toml:"terminal"`
	Trigger map[string]TriggerToml `toml:"trigger"`
}

// Defaults fills the documented defaults for fields the user left empty.
func (t *TaskToml) Defaults() {
	if t.Run.Mode == "" {
		t.Run.Mode = "fresh"
	}
	if t.Terminal.TTL == "" {
		t.Terminal.TTL = "forever"
	}
	if t.Schedule.Persistent == nil {
		trueVal := true
		t.Schedule.Persistent = &trueVal
	}
}

// Task is one discovered task: location, parsed toml and resolved paths.
type Task struct {
	Name       string
	Root       string // the root this task was found under
	Dir        string // definition folder <root>/<name>
	PromptPath string // <Dir>/prompt.md
	Toml       TaskToml
	Paths      Paths
	Scheduled  bool // len(Toml.Schedule.OnCalendar) > 0
}

// DispatchResult is the outcome of one dispatch attempt (spec §4.3).
type DispatchResult struct {
	Dispatched bool   // agent spawned (fresh) or task accepted
	Injected   bool   // append-mode continue into a previous session
	Ignored    string // non-empty when the trigger was ignored (busy etc.)
	HTTPCode   int
}

// Event is one dispatch event for the dashboard ring buffer.
type Event struct {
	Time   string
	Task   string
	Source string // timer | webhook | manual
	Result string // dispatched | ignored-busy | not-found | error
	Detail string
}
