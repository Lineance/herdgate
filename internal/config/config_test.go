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
	if c.Listen.Template != "default" {
		t.Errorf("template = %q, want default", c.Listen.Template)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir: %v", err)
	}
	wantRoots := []string{
		filepath.Join(home, "herdgate", "cloud"),
		filepath.Join(home, "herdgate", "local"),
	}
	if len(c.Roots.Paths) != 2 || c.Roots.Paths[0] != wantRoots[0] || c.Roots.Paths[1] != wantRoots[1] {
		t.Errorf("roots.paths = %v, want %v", c.Roots.Paths, wantRoots)
	}
	if c.Herdr.HC != "/usr/local/bin/hc" {
		t.Errorf("herdr.hc = %q, want /usr/local/bin/hc", c.Herdr.HC)
	}
	if c.Systemd.Scope != "user" || c.Systemd.UnitPrefix != "herd-task-" {
		t.Errorf("systemd = %s/%s, want user/herd-task-", c.Systemd.Scope, c.Systemd.UnitPrefix)
	}
	if c.Store.Dir != "" {
		t.Errorf("store.dir default should be empty (resolved at serve time), got %q", c.Store.Dir)
	}
}

func TestDefaultStateDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/tmp/state")
	if got, want := DefaultStateDir(), filepath.Join("/tmp/state", "herdgate"); got != want {
		t.Errorf("state dir = %q, want %q", got, want)
	}
	t.Setenv("XDG_STATE_HOME", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home dir")
	}
	if got, want := DefaultStateDir(), filepath.Join(home, ".local", "state", "herdgate"); got != want {
		t.Errorf("state dir = %q, want %q", got, want)
	}
}

// P0-2 regression: the gate.toml example printed in spec §4.1 and README must
// load byte-for-byte. If this test fails, the docs and the code have diverged.
func TestLoadSpecDocFormat(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "gate.toml")
	// verbatim from spec §4.1 (deployment example, generic values)
	content := `
[listen]
addr = "127.0.0.1:8090"
token = "<random-string>"
template = "default"

[roots]
paths = ["/srv/herdgate/cloud", "/srv/herdgate/local"]

[herdr]
hc = "/usr/local/bin/hc"

[systemd]
scope = "user"
unit_prefix = "herd-task-"

[store]
dir = ""

[notify]
dir = ""

[registrations]
dir = ""

[trigger]
dir = ""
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
	if c.Listen.Token != "<random-string>" {
		t.Errorf("listen.token = %q", c.Listen.Token)
	}
	if c.Listen.Template != "default" {
		t.Errorf("listen.template = %q", c.Listen.Template)
	}
	if len(c.Roots.Paths) != 2 || c.Roots.Paths[0] != "/srv/herdgate/cloud" {
		t.Errorf("roots.paths = %v", c.Roots.Paths)
	}
	if c.Herdr.HC != "/usr/local/bin/hc" || c.Systemd.UnitPrefix != "herd-task-" {
		t.Errorf("herdr/systemd not applied: %q %q", c.Herdr.HC, c.Systemd.UnitPrefix)
	}
	if c.Store.Dir != "" {
		t.Errorf("store.dir = %q, want empty (explicit empty stays empty)", c.Store.Dir)
	}
	if c.Notify.Dir != "" {
		t.Errorf("notify.dir = %q, want empty (empty = send off)", c.Notify.Dir)
	}
	if c.Registrations.Dir != "" || c.Trigger.Dir != "" {
		t.Errorf("registrations/trigger defaults should be empty (resolved at use site)")
	}
}

func TestLoadOverride(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "gate.toml")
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
	p := filepath.Join(t.TempDir(), "gate.toml")
	if err := os.WriteFile(p, []byte("[listen\naddr="), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(p); err == nil {
		t.Error("bad toml should return an error")
	}
}
