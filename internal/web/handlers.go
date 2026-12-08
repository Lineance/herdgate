package web

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lineance/herdgate/internal/herdr"
	"github.com/Lineance/herdgate/internal/model"
	"github.com/Lineance/herdgate/internal/notify"
	"github.com/Lineance/herdgate/internal/schedule"
	"github.com/Lineance/herdgate/internal/task"
)

type handlers struct {
	d    Deps
	sysc schedule.Systemctl
	disp func(t model.Task, message, source string) model.DispatchResult

	sendMu    sync.Mutex
	sendWin   int64 // unix minute of the current fixed window
	sendCount int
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

// sendHandler implements POST /task/{name}/send: run the task's registered
// channel script with the text on stdin (spec §4.7 notify contract). The
// loopback trust domain governs access; execution is synchronous and the
// outcome lands in the event log with source=send.
func (h *handlers) sendHandler(w http.ResponseWriter, r *http.Request) {
	if h.d.Cfg.Notify.Dir == "" {
		writeErr(w, http.StatusNotFound, "notify disabled")
		return
	}
	if !h.allowSend() {
		writeErr(w, http.StatusTooManyRequests, "send rate limited")
		return
	}
	name := r.PathValue("name")
	var body struct {
		Channel string `json:"channel"`
		Text    string `json:"text"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<13) // 8 KiB request envelope
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil &&
			!strings.Contains(err.Error(), "EOF") {
			writeErr(w, http.StatusBadRequest, "bad request body: "+err.Error())
			return
		}
	}
	if body.Channel == "" || body.Text == "" || len(body.Text) > 4096 {
		writeErr(w, http.StatusBadRequest, "channel and text required; text limited to 4 KiB")
		return
	}
	ch := h.findChannel(name, body.Channel)
	if ch == nil {
		writeErr(w, http.StatusNotFound, "unknown task or channel")
		return
	}
	script := filepath.Join(h.d.Cfg.Notify.Dir, ch.Script)
	detail, err := notify.Run(script, ch.Name, name, body.Text)
	if err != nil {
		h.recordSend(name, "error", detail)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "send failed", "detail": detail})
		return
	}
	h.recordSend(name, "dispatched", detail)
	writeJSON(w, http.StatusOK, map[string]any{"sent": true, "channel": ch.Name, "detail": detail})
}

// allowSend applies the fixed-window send rate limit (30/min hub-wide) so
// a runaway process cannot flood the channel scripts.
func (h *handlers) allowSend() bool {
	now := time.Now().Unix() / 60
	h.sendMu.Lock()
	defer h.sendMu.Unlock()
	if h.sendWin != now {
		h.sendWin, h.sendCount = now, 0
	}
	if h.sendCount >= 30 {
		return false
	}
	h.sendCount++
	return true
}

// findChannel resolves a task's registered channel by name (live scan);
// nil when the task or the channel is unknown.
func (h *handlers) findChannel(taskName, channel string) *model.NotifyToml {
	res, err := task.Discover(h.d.Cfg.Roots.Paths)
	if err != nil {
		return nil
	}
	for i := range res.Tasks {
		if res.Tasks[i].Name != taskName {
			continue
		}
		for j := range res.Tasks[i].Toml.Notify {
			if res.Tasks[i].Toml.Notify[j].Name == channel {
				return &res.Tasks[i].Toml.Notify[j]
			}
		}
		return nil // task found, channel unknown
	}
	return nil
}

// recordSend appends a send event to the ring and the daily log.
func (h *handlers) recordSend(task, result, detail string) {
	e := model.Event{Time: time.Now().Format("2006-01-02 15:04:05"), Task: task, Source: "send", Result: result, Detail: detail}
	if err := h.d.Log.Append(e); err != nil {
		slog.Warn("send: event log append failed", "task", task, "err", err)
	}
	h.d.Events.Add(e)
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
