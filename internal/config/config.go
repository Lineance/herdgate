// Package config parses the hub's own configuration (hub.toml).
// All fields have defaults; an empty token disables write auth (spec §4.1).
package config

import (
	"os"

	toml "github.com/pelletier/go-toml/v2"
)

// Config is the hub's own runtime configuration.
type Config struct {
	Listen struct {
		Addr string `toml:"addr"` // loopback only, e.g. 127.0.0.1:8090
	} `toml:"listen"`
	Token    string   `toml:"token"`    // empty = write auth disabled
	Template string   `toml:"template"` // default herdr template for dispatch
	Roots    []string `toml:"roots"`    // task roots (cloud root first, local root second)
	Herdr    struct {
		HC string `toml:"hc"` // hc CLI path
	} `toml:"herdr"`
	Systemd struct {
		Scope      string `toml:"scope"`       // "user" (v1 is user-level only)
		UnitPrefix string `toml:"unit_prefix"` // prefix for generated units
	} `toml:"systemd"`
}

// Defaults returns the built-in defaults (spec §4.1).
func Defaults() Config {
	var c Config
	c.Listen.Addr = "127.0.0.1:8090"
	c.Template = "bolt"
	c.Roots = []string{"<cloud-root>", "<local-root>"}
	c.Herdr.HC = "/usr/local/bin/hc"
	c.Systemd.Scope = "user"
	c.Systemd.UnitPrefix = "agent-"
	return c
}

// Load reads hub.toml on top of defaults. A missing file yields defaults (nil error);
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
