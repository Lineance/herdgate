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
	if c.Listen.Token != "" {
		t.Errorf("token default should be empty (auth off), got %q", c.Listen.Token)
	}
	if c.Listen.Template != "bolt" {
		t.Errorf("template = %q, want bolt", c.Listen.Template)
	}
	if len(c.Roots.Paths) != 2 || c.Roots.Paths[0] != "<cloud-root>" || c.Roots.Paths[1] != "<local-root>" {
		t.Errorf("roots.paths = %v, want [cloudspace localspace]", c.Roots.Paths)
	}
	if c.Herdr.HC != "/usr/local/bin/hc" {
		t.Errorf("herdr.hc = %q, want /usr/local/bin/hc", c.Herdr.HC)
	}
	if c.Systemd.Scope != "user" || c.Systemd.UnitPrefix != "agent-task-" {
		t.Errorf("systemd = %s/%s, want user/agent-task-", c.Systemd.Scope, c.Systemd.UnitPrefix)
	}
}

// P0-2 regression: the hub.toml example printed in spec §4.1 and README must
// load byte-for-byte. If this test fails, the docs and the code have diverged.
func TestLoadSpecDocFormat(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "hub.toml")
	// verbatim from spec §4.1 (token/template values generic)
	content := `
[listen]
addr = "127.0.0.1:8090"
token = "<随机串>"
template = "bolt"

[roots]
paths = ["<cloud-root>", "<local-root>"]

[herdr]
hc = "/usr/local/bin/hc"

[systemd]
scope = "user"
unit_prefix = "agent-task-"
`
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("spec §4.1 example must load: %v", err)
	}
	if c.Listen.Addr != "127.0.0.1:8090" {
		t.Errorf("listen.addr = %q", c.Listen.Addr)
	}
	if c.Listen.Token != "<随机串>" {
		t.Errorf("listen.token = %q", c.Listen.Token)
	}
	if c.Listen.Template != "bolt" {
		t.Errorf("listen.template = %q", c.Listen.Template)
	}
	if len(c.Roots.Paths) != 2 || c.Roots.Paths[0] != "<cloud-root>" {
		t.Errorf("roots.paths = %v", c.Roots.Paths)
	}
	if c.Herdr.HC != "/usr/local/bin/hc" || c.Systemd.UnitPrefix != "agent-task-" {
		t.Errorf("herdr/systemd not applied: %q %q", c.Herdr.HC, c.Systemd.UnitPrefix)
	}
}

func TestLoadOverride(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "hub.toml")
	content := `
[listen]
addr = "127.0.0.1:9999"
token = "abc"
template = "codex-review"

[roots]
paths = ["/mnt/cloud", "/mnt/local"]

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
	if c.Listen.Addr != "127.0.0.1:9999" || c.Listen.Token != "abc" || c.Listen.Template != "codex-review" {
		t.Errorf("override not applied: %+v", c.Listen)
	}
	if len(c.Roots.Paths) != 2 || c.Roots.Paths[0] != "/mnt/cloud" {
		t.Errorf("roots.paths = %v", c.Roots.Paths)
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
