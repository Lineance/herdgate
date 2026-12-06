package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaults(t *testing.T) {
	c := Defaults()
	if c.Listen.Addr != "127.0.0.1:8090" {
		t.Errorf("addr = %q, want 127.0.0.1:8090", c.Listen.Addr)
	}
	if c.Token != "" {
		t.Errorf("token default should be empty (auth off), got %q", c.Token)
	}
	if c.Template != "bolt" {
		t.Errorf("template = %q, want bolt", c.Template)
	}
	if len(c.Roots) != 2 || c.Roots[0] != "<cloud-root>" || c.Roots[1] != "<local-root>" {
		t.Errorf("roots = %v, want [cloudspace localspace]", c.Roots)
	}
	if c.Herdr.HC != "/usr/local/bin/hc" {
		t.Errorf("herdr.hc = %q, want /usr/local/bin/hc", c.Herdr.HC)
	}
	if c.Systemd.Scope != "user" || c.Systemd.UnitPrefix != "agent-" {
		t.Errorf("systemd = %s/%s, want user/agent-", c.Systemd.Scope, c.Systemd.UnitPrefix)
	}
}

func TestLoadOverride(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "hub.toml")
	content := `
token = "abc"
template = "codex-review"
roots = ["/mnt/cloud", "/mnt/local"]

[listen]
addr = "127.0.0.1:9999"

[herdr]
hc = "/bin/true"

[systemd]
unit_prefix = "x-"
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.Listen.Addr != "127.0.0.1:9999" || c.Token != "abc" || c.Template != "codex-review" {
		t.Errorf("override not applied: %+v", c.Listen)
	}
	if len(c.Roots) != 2 || c.Roots[0] != "/mnt/cloud" {
		t.Errorf("roots = %v", c.Roots)
	}
	if c.Herdr.HC != "/bin/true" || c.Systemd.UnitPrefix != "x-" {
		t.Errorf("herdr/systemd not applied: %q %q", c.Herdr.HC, c.Systemd.UnitPrefix)
	}
}

func TestLoadMissingFile(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "missing.toml"))
	if err != nil {
		t.Fatalf("missing file should yield defaults, got %v", err)
	}
	if c.Listen.Addr != "127.0.0.1:8090" {
		t.Error("defaults not applied")
	}
}

func TestLoadBadToml(t *testing.T) {
	p := filepath.Join(t.TempDir(), "hub.toml")
	if err := os.WriteFile(p, []byte("[listen\naddr="), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Error("bad toml should return an error")
	}
}
