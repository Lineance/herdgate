// Package web serves the hub HTTP API and the read-only dashboard.
// Task roots are scanned per request: the hub keeps no task state.
package web

import (
	"net"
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
	mux.HandleFunc("POST /task/{name}/send", h.agent(h.sendHandler))
	mux.HandleFunc("POST /agents/{name}/rm", h.guard(h.rmAgent))
	mux.HandleFunc("POST /reconcile", h.guard(h.reconcileHandler))
	mux.HandleFunc("GET /tasks", h.tasksHandler)
	mux.HandleFunc("GET /health", h.healthHandler)
	mux.HandleFunc("GET /{$}", h.dashboardHandler)
	mux.HandleFunc("GET /ui", h.dashboardHandler)
	return mux
}

// Trust domains (spec §4.2): reads are public; guard covers browser-driven
// writes (X-Token header or the persistent hubtoken cookie); agent covers
// agent-driven writes (/send), trusted from a loopback peer without a token
// and degraded to token auth when the hub binds a non-loopback address.
func (h *handlers) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if h.d.Cfg.Listen.Token != "" && h.tokenOf(r) != h.d.Cfg.Listen.Token {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

// agent enforces the loopback trust domain for agent writes: loopback
// peers on a loopback-bound hub are trusted; anything else needs the
// token — and with an empty token a non-loopback bind fails closed
// (finding #8: /send has external side effects).
func (h *handlers) agent(next http.HandlerFunc) http.HandlerFunc {
	openBind := !isLoopbackAddr(h.d.Cfg.Listen.Addr)
	return func(w http.ResponseWriter, r *http.Request) {
		if !loopback(r) || openBind {
			if h.d.Cfg.Listen.Token == "" {
				writeErr(w, http.StatusForbidden, "send needs a token when the hub is not loopback-bound")
				return
			}
			if h.tokenOf(r) != h.d.Cfg.Listen.Token {
				writeErr(w, http.StatusUnauthorized, "unauthorized")
				return
			}
		}
		next(w, r)
	}
}

// tokenOf reads the X-Token header or, as fallback, the persistent hubtoken
// cookie the dashboard sets once.
func (h *handlers) tokenOf(r *http.Request) string {
	if tok := r.Header.Get("X-Token"); tok != "" {
		return tok
	}
	if ck, err := r.Cookie("hubtoken"); err == nil {
		return ck.Value
	}
	return ""
}

// loopback reports whether the request comes from a loopback peer. Only
// the RemoteAddr is trusted: X-Forwarded-For is client-controlled.
func loopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isLoopbackAddr reports whether a listen address binds only loopback;
// "localhost" counts, bare hostnames other than that do not.
func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return host == "localhost"
}
