// Package config parses the hub's own configuration (gate.toml).
// The struct shape MUST match the documented example in spec §4.1 and
// README byte-for-byte: that exact text is a regression test below.
package config

import (
	"os"
	"path/filepath"

	toml "github.com/pelletier/go-toml/v2"
)

// Config is the hub's own runtime configuration.
type Config struct {
	Listen struct {
		Addr     string `toml:"addr"`     // loopback only, e.g. 127.0.0.1:8090
		Token    string `toml:"token"`    // empty = write auth disabled
		Template string `toml:"template"` // default herdr template for dispatch
	} `toml:"listen"`
	Roots struct {
		Paths []string `toml:"paths"` // task roots (cloud root first, local root second)
	} `toml:"roots"`
	Herdr struct {
		HC     string `toml:"hc"`     // hc CLI path
		TplDir string `toml:"tpldir"` // empty = ~/.config/herdr-core/templates
	} `toml:"herdr"`
	Systemd struct {
		Scope      string `toml:"scope"`       // "user" (v1 is user-level only)
		UnitPrefix string `toml:"unit_prefix"` // prefix for generated units
	} `toml:"systemd"`
	Store struct {
		Dir string `toml:"dir"` // event log dir; empty = ~/.local/state/herdgate
	} `toml:"store"`
	Notify struct {
		Dir string `toml:"dir"` // channel script dir; empty = send endpoint off
	} `toml:"notify"`
	Registrations struct {
		Dir string `toml:"dir"` // unit registration templates; empty = ~/.config/herdgate/registrations
	} `toml:"registrations"`
	Trigger struct {
		Dir string `toml:"dir"` // inbound trigger scripts (dispatch.sh); empty = ~/.config/herdgate/trigger
	} `toml:"trigger"`
}

// DefaultStateDir returns the hub's XDG state dir ($XDG_STATE_HOME/herdgate
// or ~/.local/state/herdgate); "" when the home dir is unknown, which
// disables event persistence.
func DefaultStateDir() string {
	if v := os.Getenv("XDG_STATE_HOME"); v != "" {
		return filepath.Join(v, "herdgate")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".local", "state", "herdgate")
}

// DefaultTriggerDir returns the inbound trigger script dir
// (~/.config/herdgate/trigger).
func DefaultTriggerDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "herdgate", "trigger")
}

// DefaultRegistrationsDir returns the unit registration template dir
// (~/.config/herdgate/registrations).
func DefaultRegistrationsDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "herdgate", "registrations")
}

// Defaults returns the built-in defaults (spec §4.1).
func Defaults() Config {
	var c Config
	c.Listen.Addr = "127.0.0.1:8090"
	c.Listen.Template = "default"
	if home, err := os.UserHomeDir(); err == nil {
		c.Roots.Paths = []string{
			filepath.Join(home, "herdgate", "cloud"),
			filepath.Join(home, "herdgate", "local"),
		}
	} else {
		c.Roots.Paths = []string{"/srv/herdgate/cloud", "/srv/herdgate/local"}
	}
	c.Herdr.HC = "/usr/local/bin/hc"
	c.Systemd.Scope = "user"
	c.Systemd.UnitPrefix = "herd-task-"
	return c
}

// Load reads gate.toml on top of defaults. A missing file yields defaults (nil error);
// a malformed file returns an error (a broken hub config must not fail silently).
func Load(path string) (Config, error) {
	c := Defaults()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err := toml.Unmarshal(b, &c); err != nil {
		return Defaults(), err
	}
	return c, nil
}
