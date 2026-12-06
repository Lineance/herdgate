package web

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/Lineance/herdgate/internal/herdr"
	"github.com/Lineance/herdgate/internal/model"
	"github.com/Lineance/herdgate/internal/schedule"
	"github.com/Lineance/herdgate/internal/task"
)

type handlers struct {
	d    Deps
	sysc schedule.Systemctl
	disp func(t model.Task, message, source string) model.DispatchResult
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// sourceOf resolves the self-reported source tag: the X-Source header wins
// (timer units always send "timer"), HTTP arrivals default to "webhook".
func (h *handlers) sourceOf(r *http.Request) string {
	if s := r.Header.Get("X-Source"); s != "" {
		return s
	}
	return "webhook"
}

// dispatchHandler implements POST /task/{name} (spec §4.2/§4.3).
func (h *handlers) dispatchHandler(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body struct {
		Message string `json:"message"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil &&
			!strings.Contains(err.Error(), "EOF") {
			// half-written JSON must not silently dispatch with no message (P2-4)
			writeErr(w, http.StatusBadRequest, "bad request body: "+err.Error())
			return
		}
	}

	res, err := task.Discover(h.d.Cfg.Roots.Paths)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	for _, d := range res.Disabled {
		if d == name {
			writeErr(w, http.StatusConflict, "task name is disabled (duplicate or invalid): "+name)
			return
		}
	}
	var t *model.Task
	for i := range res.Tasks {
		if res.Tasks[i].Name == name {
			t = &res.Tasks[i]
			break
		}
	}
	if t == nil {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	t.Paths = task.Resolve(t.Dir, t.Toml)

	dres := h.disp(*t, body.Message, h.sourceOf(r))
	w.Header().Set("X-Hub-Result", dres.Result)
	writeJSON(w, dres.HTTPCode, dres)
}

// tasksHandler implements GET /tasks: live scan, no cache.
func (h *handlers) tasksHandler(w http.ResponseWriter, r *http.Request) {
	res, err := task.Discover(h.d.Cfg.Roots.Paths)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	terms, err := h.d.HC.LsAll()
	if err != nil {
		slog.Warn("tasks: hc ls failed", "err", err) // P2-3
	}
	type row struct {
		Name      string `json:"name"`
		Dir       string `json:"dir"`
		Scheduled bool   `json:"scheduled"`
		Schedule  string `json:"schedule"`
		Mode      string `json:"mode"`
		Template  string `json:"template"`
		Running   bool   `json:"running"`
	}
	out := make([]row, 0, len(res.Tasks)+len(res.Warnings)+len(res.Disabled))
	for _, t := range res.Tasks {
		out = append(out, row{
			Name:      t.Name,
			Dir:       t.Dir,
			Scheduled: t.Scheduled,
			Schedule:  scheduleSummary(&t.Toml),
			Mode:      t.Toml.Run.Mode,
			Template:  t.Toml.Template,
			Running:   findLive(terms, t.Name),
		})
	}
	for _, wn := range res.Warnings {
		out = append(out, row{Name: wn}) // duplicate/invalid-name warnings surface inline
	}
	writeJSON(w, http.StatusOK, out)
}

// reconcileHandler implements POST /reconcile (spec §4.4).
// A missing configured root only skips stale removal (P1-3); it must never
// mass-disable timers.
func (h *handlers) reconcileHandler(w http.ResponseWriter, r *http.Request) {
	res, err := task.Discover(h.d.Cfg.Roots.Paths)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	rep, warnings, rerr := schedule.Reconcile(h.d.Cfg, res.Tasks, res.MissingRoots, h.sysc)
	if rerr != nil {
		writeErr(w, http.StatusInternalServerError, rerr.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"created": rep.Created, "updated": rep.Updated,
		"removed": rep.Removed, "warnings": append(warnings, res.Warnings...),
	})
}

// rmAgent implements POST /agents/<name>/rm: removes a finished terminal
// (the dashboard cleanup button). herdr refuses live terminals on its own.
func (h *handlers) rmAgent(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := h.d.HC.Rm(name); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": name})
}

func (h *handlers) healthHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "pass"})
}

// scheduleSummary renders the effective schedule: [schedule] calendars plus
// per-script trigger calendars (spec §3.3/§4.7).
func scheduleSummary(t *model.TaskToml) string {
	parts := append([]string(nil), t.Schedule.OnCalendar...)
	for _, trig := range t.Trigger {
		if trig.OnCalendar != "" {
			parts = append(parts, "trig/"+trig.Script+": "+trig.OnCalendar)
		}
	}
	return strings.Join(parts, "; ")
}

// findLive reports whether a live terminal matches a task by name/address.
func findLive(terms []herdr.Terminal, name string) bool {
	for _, tm := range terms {
		if (tm.Name == name || tm.Address == name) && tm.State == "live" {
			return true
		}
	}
	return false
}
