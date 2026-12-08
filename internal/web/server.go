// Package web serves the hub HTTP API and the read-only dashboard.
// Task roots are scanned per request: the hub keeps no task state.
package web

import (
	"net/http"

	"github.com/Lineance/herdgate/internal/config"
	"github.com/Lineance/herdgate/internal/dispatch"
	"github.com/Lineance/herdgate/internal/herdr"
	"github.com/Lineance/herdgate/internal/schedule"
	"github.com/Lineance/herdgate/internal/store"
)

// Deps bundles what the HTTP layer needs from the rest of the hub.
type Deps struct {
	Cfg    config.Config
	HC     herdr.Client
	Events *store.Ring
	Log    *store.Log
}

// New builds the HTTP mux (Go 1.22+ method patterns).
func New(d Deps) *http.ServeMux {
	h := &handlers{
		d:    d,
		sysc: schedule.Systemctl{Runner: nil, UnitDir: schedule.DefaultUnitDir()},
		disp: (&dispatch.Dispatcher{HC: &d.HC, Events: d.Events, Log: d.Log, DefaultTemplate: d.Cfg.Listen.Template}).Dispatch,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /task/{name}", h.guard(h.dispatchHandler))
	mux.HandleFunc("POST /agents/{name}/rm", h.guard(h.rmAgent))
	mux.HandleFunc("POST /reconcile", h.guard(h.reconcileHandler))
	mux.HandleFunc("GET /tasks", h.tasksHandler)
	mux.HandleFunc("GET /health", h.healthHandler)
	mux.HandleFunc("GET /{$}", h.dashboardHandler)
	mux.HandleFunc("GET /ui", h.dashboardHandler)
	return mux
}

// guard enforces the write token on mutating endpoints. The token comes from
// the X-Token header or, as fallback, the persistent hubtoken cookie the
// dashboard sets once. An empty token in gate.toml disables auth (homelab
// default; spec §4.2).
func (h *handlers) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.d.Cfg.Listen.Token != "" {
			tok := r.Header.Get("X-Token")
			if tok == "" {
				if ck, err := r.Cookie("hubtoken"); err == nil {
					tok = ck.Value
				}
			}
			if tok != h.d.Cfg.Listen.Token {
				writeErr(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		next(w, r)
	}
}
