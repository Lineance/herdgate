// Package schedule reconciles task.toml schedule/trigger declarations into
// systemd user units (spec §4.4). The hub is the control plane: it writes
// unit files and asks systemd to reload/enable; systemd itself is the data
// plane that fires the alarms.
package schedule

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Systemctl wraps the few systemctl --user calls reconcile needs.
// Runner is injectable for tests. UnitDir is the user unit directory
// (~/.config/systemd/user) where generated units live.
type Systemctl struct {
	Runner  func(argv ...string) (string, error) // injectable; nil = exec
	UnitDir string
}

// DefaultUnitDir returns the user unit directory for generated units.
func DefaultUnitDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "systemd", "user")
}

func (s Systemctl) run(argv ...string) (string, error) {
	full := append([]string{"systemctl", "--user"}, argv...)
	if s.Runner != nil {
		return s.Runner(full...)
	}
	var out, errb strings.Builder
	cmd := exec.Command(full[0], full[1:]...)
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := err.Error()
		if errb.Len() > 0 {
			msg += ": " + strings.TrimSpace(errb.String())
		}
		return out.String(), fmt.Errorf("%s: %s", strings.Join(full, " "), msg)
	}
	return out.String(), nil
}

// DaemonReload asks systemd to re-read unit files.
func (s Systemctl) DaemonReload() error {
	_, err := s.run("daemon-reload")
	return err
}

// EnableNow enables a unit and starts it if inactive.
func (s Systemctl) EnableNow(unit string) error {
	_, err := s.run("enable", "--now", unit)
	return err
}

// DisableNow disables a unit and stops it if active.
func (s Systemctl) DisableNow(unit string) error {
	_, err := s.run("disable", "--now", unit)
	return err
}

// Restart restarts a unit (rearms a timer after its calendar changed).
func (s Systemctl) Restart(unit string) error {
	_, err := s.run("restart", unit)
	return err
}

// IsEnabled reports whether the unit is enabled (P1-2: content-unchanged
// timers can still be disabled by hand or by a partial previous run).
func (s Systemctl) IsEnabled(unit string) bool {
	_, err := s.run("is-enabled", unit)
	return err == nil
}

// ListTimersText returns raw `list-timers` output for generated timers.
// Used by the dashboard.
func (s Systemctl) ListTimersText(pattern string) string {
	out, err := s.run("list-timers", "--all", "--no-pager", pattern)
	if err != nil {
		return err.Error()
	}
	return out
}
