// Package model holds shared types used across herdgate packages.
package model

// Paths is the resolved working layout for one task (spec §4.3 step 4).
type Paths struct {
	Dir       string // definition folder: <root>/<name> (input files may live here)
	Workspace string // agent cwd (from [paths].workspace or default <dir>/workspace)
	Outcome   string // artifact dir (from [paths].outcome or default = Workspace)
}

// TriggerToml is one [[trigger]] entry. Generic form: type names a
// registration template, lines carries its content verbatim; a script moves
// activation to the runner singleton. Legacy: oncalendar alone is timer
// sugar. name labels the unit; empty derives from script or index.
type TriggerToml struct {
	Type       string   `toml:"type"`       // registration template name (timer | path | ...)
	Name       string   `toml:"name"`       // unit label; default: script name or index
	Script     string   `toml:"script"`     // file under [trigger].dir; empty = default dispatch
	Lines      []string `toml:"lines"`      // raw content lines for the [<suffix>] section
	OnCalendar string   `toml:"oncalendar"` // legacy sugar: a single timer calendar
}

// NotifyToml is one channel registration: a name plus a script under the
// hub's [notify].dir (spec §4.7 notify contract).
type NotifyToml struct {
	Name   string `toml:"name"`   // channel name used by POST /task/<name>/send
	Script string `toml:"script"` // file name under the notify dir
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
	Node struct {
		Machine string `toml:"machine"` // hc machine name; empty = dispatch locally
	} `toml:"node"`
	Run struct {
		Mode string `toml:"mode"` // "fresh" (default) | "append"
	} `toml:"run"`
	Terminal struct {
		TTL string `toml:"ttl"` // "forever" (default) | "rm" | duration
	} `toml:"terminal"`
	Trigger []TriggerToml `toml:"trigger"` // one entry per script in <task>/trigger/
	Notify  []NotifyToml  `toml:"notify"`  // one entry per channel the task sends through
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
	Dispatched bool   `json:"dispatched"`
	Injected   bool   `json:"injected"`
	Ignored    string `json:"ignored,omitempty"`
	Result     string `json:"result"`
	HTTPCode   int    `json:"-"`
}

// Event is one dispatch event, shown in the dashboard ring and persisted
// to the daily JSONL log.
type Event struct {
	Time     string `json:"time"`
	Task     string `json:"task"`
	Source   string `json:"source"` // timer | webhook | manual | send
	Result   string `json:"result"` // dispatched | ignored-busy | not-found | error
	Detail   string `json:"detail,omitempty"`
	DedupKey string `json:"dedup_key,omitempty"` // caller-set identity for at-most-once delivery
}
