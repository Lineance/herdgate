package herdr

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLsAll(t *testing.T) {
	fake := func(argv ...string) (string, error) {
		want := []string{"hc", "ls", "--all", "--json"}
		if !reflect.DeepEqual(argv, want) {
			t.Errorf("argv = %v, want %v", argv, want)
		}
		return `{"terminals":[{"address":"t5","agent":"bash","cwd":"/mnt/data","state":"live","started":"2026-12-06 04:08:30"}]}`, nil
	}
	c := Client{HC: "hc", Runner: fake}

	terms, err := c.LsAll()
	if err != nil {
		t.Fatal(err)
	}
	if len(terms) != 1 || terms[0].Address != "t5" || terms[0].State != "live" {
		t.Errorf("terminals = %+v", terms)
	}
}

func TestLsAllError(t *testing.T) {
	c := Client{HC: "hc", Runner: func(argv ...string) (string, error) {
		return "", fmt.Errorf("boom")
	}}
	if _, err := c.LsAll(); err == nil {
		t.Error("runner error must propagate")
	}
}

func TestRunBGArgs(t *testing.T) {
	var got []string
	c := Client{HC: "hc", Runner: func(argv ...string) (string, error) {
		got = argv
		return "", nil
	}}
	argv := []string{"env", "PI_HOME=/x", "pi-bolt", "--continue"}
	if err := c.RunBG("daily-report", "/srv/herdgate/cloud/daily-report/workspace", argv, "do the thing", false); err != nil {
		t.Fatal(err)
	}
	want := []string{"hc", "run", "--bg", "--name", "daily-report",
		"--cwd", "/srv/herdgate/cloud/daily-report/workspace",
		"env", "PI_HOME=/x", "pi-bolt", "--continue", "do the thing"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

// regression: --rm is an hc run flag; putting it in the template argv made the
// agent CLI reject it (ttl=rm never worked with a pi/pi-bolt template)
func TestRunBGRmBeforeArgv(t *testing.T) {
	var got []string
	c := Client{HC: "hc", Runner: func(argv ...string) (string, error) {
		got = argv
		return "", nil
	}}
	if err := c.RunBG("t", "/w", []string{"pi-bolt"}, "m", true); err != nil {
		t.Fatal(err)
	}
	want := []string{"hc", "run", "--bg", "--name", "t", "--cwd", "/w", "--rm", "pi-bolt", "m"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

func TestRunBGEmptyArgv(t *testing.T) {
	c := Client{HC: "hc", Runner: func(argv ...string) (string, error) {
		t.Error("must not run with empty argv")
		return "", nil
	}}
	if err := c.RunBG("x", "/y", nil, "m", false); err == nil {
		t.Error("empty argv should error")
	}
}

func TestTemplateCommandFromFile(t *testing.T) {
	dir := t.TempDir()
	content := "---\nname: default\ndescription: default executor\ncommand: env AGENT_HOME=/opt/herdr/home pi-agent\n---\nWork inside cwd. Report back."
	if err := os.WriteFile(filepath.Join(dir, "default.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Client{TplDir: dir}

	argv, instructions, err := c.TemplateCommand("default")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"env", "AGENT_HOME=/opt/herdr/home", "pi-agent"}
	if !reflect.DeepEqual(argv, want) {
		t.Errorf("argv = %v, want %v", argv, want)
	}
	if instructions != "Work inside cwd. Report back." {
		t.Errorf("instructions = %q", instructions)
	}
}

func TestTemplateCommandMissingFile(t *testing.T) {
	c := Client{TplDir: t.TempDir()}
	argv, instructions, err := c.TemplateCommand("ghost")
	if err != nil {
		t.Fatal(err)
	}
	if len(argv) != 1 || argv[0] != "ghost" || instructions != "" {
		t.Errorf("missing template should degrade to raw program, got %v %q", argv, instructions)
	}
}
