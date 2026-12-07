package web

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"time"

	"github.com/Lineance/herdgate/internal/model"
	"github.com/Lineance/herdgate/internal/task"
)

//go:embed dashboard.html
var dashHTML string

var dashTmpl = template.Must(template.New("dash").Parse(dashHTML))

type agentRow struct {
	Name   string
	State  string
	Status string // OSC 7501: idle | working | done | blocked | error (live agents only)
	Busy   bool   // live and actually working: a dispatch would be skipped or injected
	Cwd    string
	Uptime string
}

type taskRow struct {
	Name       string
	Schedule   string
	Persistent bool
}

type dashData struct {
	Timers    string
	Agents    []agentRow
	Events    []model.Event
	Tasks     []taskRow // definition-layer view incl. persistent flag (P2-16)
	HerdrDown bool
}

// dashboardHandler implements GET / and GET /ui: everything is queried live
// on every request (spec §4.6: no cache, no persistence).
func (h *handlers) dashboardHandler(w http.ResponseWriter, r *http.Request) {
	timers := h.sysc.ListTimersText(h.d.Cfg.Systemd.UnitPrefix + "*.timer")

	terms, herr := h.d.HC.LsAll()
	herdrDown := herr != nil
	if herdrDown {
		slog.Warn("dashboard: hc ls failed", "err", herr) // P2-3
	}
	agents := make([]agentRow, 0, len(terms))
	for i := range terms {
		tm := terms[i]
		ref := tm.Name
		if ref == "" {
			ref = tm.Address
		}
		row := agentRow{
			Name:   ref,
			State:  tm.State,
			Cwd:    tm.Cwd,
			Uptime: uptimeSince(tm.Started),
		}
		if tm.State == "live" {
			if raw, err := h.d.HC.Get(ref); err == nil {
				row.Status = extractStatus(raw)
			}
			if row.Status == "" {
				row.Status = "working" // live but no status report yet
			}
			switch row.Status {
			case "working", "blocked", "error", "":
				row.Busy = true
			}
		}
		agents = append(agents, row)
	}

	tres, terr := task.Discover(h.d.Cfg.Roots.Paths)
	var trows []taskRow
	if terr == nil {
		for _, tk := range tres.Tasks {
			pers := "false"
			if tk.Toml.Schedule.Persistent != nil && *tk.Toml.Schedule.Persistent {
				pers = "true"
			}
			trows = append(trows, taskRow{
				Name: tk.Name, Schedule: scheduleSummary(&tk.Toml), Persistent: pers == "true",
			})
		}
	}
	data := dashData{Timers: timers, Agents: agents, Events: h.d.Events.All(), Tasks: trows, HerdrDown: herdrDown}
	// the page changes between deploys; never let browsers heuristically cache it
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = dashTmpl.Execute(w, data)
}

// extractStatus pulls the OSC 7501 status string from raw hc get JSON,
// best-effort: any parse trouble yields "".
func extractStatus(raw string) string {
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return ""
	}
	if v, ok := m["status"].(string); ok {
		return v
	}
	return ""
}

// uptimeSince renders a coarse uptime from a herdr "started" timestamp.
// Unparseable input renders as "-".
func uptimeSince(started string) string {
	st, err := time.ParseInLocation("2006-01-02 15:04:05", started, time.Local)
	if err != nil {
		return "-"
	}
	d := time.Since(st)
	switch {
	case d < time.Minute:
		return "<1m"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}
