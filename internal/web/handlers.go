package web

import (
	"encoding/json"
	"net/http"
	"strings"

	"agent-hub/internal/herdr"
	"agent-hub/internal/model"
	"agent-hub/internal/schedule"
	"agent-hub/internal/task"
)

// handlers holds the HTTP layer's dependencies.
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
		_ = json.NewDecoder(r.Body).Decode(&body) // empty body is fine
	}

	t, ok := h.locate(name)
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	res := h.disp(*t, body.Message, h.sourceOf(r))
	w.Header().Set("X-Hub-Result", res.Result)
	writeJSON(w, res.HTTPCode, res)
}

// locate finds a task by name across the configured roots.
func (h *handlers) locate(name string) (*model.Task, bool) {
	tasks, _, err := task.Discover(h.d.Cfg.Roots.Paths)
	if err != nil {
		return nil, false
	}
	for i := range tasks {
		if tasks[i].Name == name {
			tasks[i].Paths = task.Resolve(tasks[i].Dir, tasks[i].Toml)
			return &tasks[i], true
		}
	}
	return nil, false
}

// tasksHandler implements GET /tasks: live scan, no cache.
func (h *handlers) tasksHandler(w http.ResponseWriter, r *http.Request) {
	tasks, warnings, err := task.Discover(h.d.Cfg.Roots.Paths)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	terms, _ := h.d.HC.LsAll()
	type row struct {
		Name      string `json:"name"`
		Dir       string `json:"dir"`
		Scheduled bool   `json:"scheduled"`
		Schedule  string `json:"schedule"`
		Mode      string `json:"mode"`
		Template  string `json:"template"`
		Running   bool   `json:"running"`
	}
	out := make([]row, 0, len(tasks)+len(warnings))
	for _, t := range tasks {
		out = append(out, row{
			Name:      t.Name,
			Dir:       t.Dir,
			Scheduled: t.Scheduled,
			Schedule:  strings.Join(t.Toml.Schedule.OnCalendar, "; "),
			Mode:      t.Toml.Run.Mode,
			Template:  t.Toml.Template,
			Running:   findLive(terms, t.Name),
		})
	}
	for _, wn := range warnings {
		out = append(out, row{Name: wn}) // duplicate-name warnings surface inline
	}
	writeJSON(w, http.StatusOK, out)
}

// reconcileHandler implements POST /reconcile (spec §4.4).
func (h *handlers) reconcileHandler(w http.ResponseWriter, r *http.Request) {
	tasks, _, err := task.Discover(h.d.Cfg.Roots.Paths)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	rep, warnings, err := schedule.Reconcile(h.d.Cfg, tasks, h.sysc)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"created": rep.Created, "updated": rep.Updated,
		"removed": rep.Removed, "warnings": warnings,
	})
}

func (h *handlers) healthHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "pass"})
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
