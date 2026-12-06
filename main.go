// Command agent-hub runs the personal-agent trigger hub and its thin CLI
// (spec §4.8: subcommands other than serve are thin wrappers over the API).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"agent-hub/internal/config"
	"agent-hub/internal/herdr"
	"agent-hub/internal/schedule"
	"agent-hub/internal/store"
	"agent-hub/internal/task"
	"agent-hub/internal/web"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	cfgPath := fs.String("config", defaultConfigPath(), "path to hub.toml")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}
	args := fs.Args()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		fatal(err)
	}

	switch cmd {
	case "serve":
		serve(cfg)
	case "reconcile":
		code, body := api(cfg, http.MethodPost, "/reconcile", "")
		report(code, body)
	case "dispatch":
		if len(args) == 0 {
			fatal("dispatch requires a task name")
		}
		name := args[0]
		message := strings.Join(args[1:], " ")
		body, _ := json.Marshal(map[string]string{"message": message})
		code, out := api(cfg, http.MethodPost, "/task/"+name, string(body))
		report(code, out)
	case "status":
		code, body := api(cfg, http.MethodGet, "/tasks", "")
		report(code, body)
		if code < 400 {
			if timers := timerTable(cfg); timers != "" {
				fmt.Println(timers)
			}
		}
	case "health":
		code, body := api(cfg, http.MethodGet, "/health", "")
		report(code, body)
	default:
		usage()
		os.Exit(2)
	}
}

// serve runs the resident daemon: startup reconcile, then the HTTP API.
func serve(cfg config.Config) {
	hc := herdr.New(cfg.Herdr.HC)
	deps := web.Deps{Cfg: cfg, HC: hc, Events: store.New(100)}
	mux := web.New(deps)

	// startup align (spec §4.4)
	res, err := task.Discover(cfg.Roots.Paths)
	if err != nil {
		slog.Error("discover", "err", err)
	} else {
		for _, w := range res.Warnings {
			slog.Warn(w)
		}
		for _, m := range res.MissingRoots {
			slog.Warn("task root missing on disk", "root", m)
		}
		sysc := schedule.Systemctl{UnitDir: schedule.DefaultUnitDir()}
		rep, warnings, rerr := schedule.Reconcile(cfg, res.Tasks, res.MissingRoots, sysc)
		if rerr != nil {
			slog.Error("reconcile", "err", rerr)
		} else {
			for _, w := range warnings {
				slog.Warn(w)
			}
			slog.Info("reconcile", "created", rep.Created,
				"updated", rep.Updated, "removed", rep.Removed)
		}
	}

	slog.Info("listening", "addr", cfg.Listen.Addr)
	if err := http.ListenAndServe(cfg.Listen.Addr, mux); err != nil {
		slog.Error("http server", "err", err)
		os.Exit(1)
	}
}

// api is the thin HTTP client every non-serve subcommand uses.
func api(cfg config.Config, method, path, body string) (int, string) {
	url := "http://" + cfg.Listen.Addr + path
	req, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Listen.Token != "" {
		req.Header.Set("X-Token", cfg.Listen.Token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		fatal(fmt.Sprintf("hub unreachable at %s (is `agent-hub serve` running?)", url))
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		fatal(err)
	}
	return res.StatusCode, string(b)
}

// timerTable renders raw systemctl output for the generated timers.
func timerTable(cfg config.Config) string {
	pattern := cfg.Systemd.UnitPrefix + "*.timer"
	out, err := execCommand("systemctl", "--user", "list-timers", "--all", "--no-pager", pattern)
	if err != nil {
		return ""
	}
	return out
}

func execCommand(name string, args ...string) (string, error) {
	var out, errb strings.Builder
	cmd := exec.Command(name, args...)
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := err.Error()
		if errb.Len() > 0 {
			msg += ": " + strings.TrimSpace(errb.String())
		}
		return out.String(), fmt.Errorf("%s: %s", strings.Join(append([]string{name}, args...), " "), msg)
	}
	return out.String(), nil
}

func report(code int, body string) {
	fmt.Println(body)
	if code >= 400 {
		os.Exit(1)
	}
}

func defaultConfigPath() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return "hub.toml"
	}
	return filepath.Join(base, "agent-hub", "hub.toml")
}

func usage() {
	fmt.Fprintln(os.Stderr, `agent-hub — personal agent trigger hub

Usage:
  agent-hub serve [-config hub.toml]              run the daemon
  agent-hub reconcile [-config hub.toml]          align systemd timers with tasks
  agent-hub dispatch <task> [message] [-config ..] trigger a task now
  agent-hub status [-config hub.toml]             list tasks and timers
  agent-hub health [-config hub.toml]             check the daemon`)
}

func fatal(v any) {
	fmt.Fprintln(os.Stderr, "error:", v)
	os.Exit(1)
}
