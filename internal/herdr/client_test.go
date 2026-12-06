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
	if err := c.RunBG("日报", "<cloud-root>/日报/workspace", argv, "do the thing"); err != nil {
		t.Fatal(err)
	}
	want := []string{"hc", "run", "--bg", "--name", "日报",
		"--cwd", "<cloud-root>/日报/workspace",
		"env", "PI_HOME=/x", "pi-bolt", "--continue", "do the thing"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("argv = %v, want %v", got, want)
	}
}

func TestRunBGEmptyArgv(t *testing.T) {
	c := Client{HC: "hc", Runner: func(argv ...string) (string, error) {
		t.Error("must not run with empty argv")
		return "", nil
	}}
	if err := c.RunBG("x", "/y", nil, "m"); err == nil {
		t.Error("empty argv should error")
	}
}

func TestTemplateCommandFromFile(t *testing.T) {
	dir := t.TempDir()
	content := "---\nname: bolt\ndescription: default executor\ncommand: env PI_HOME=<herdr-dir>/pi-home/agent pi-bolt\n---\nWork inside cwd. Report back."
	if err := os.WriteFile(filepath.Join(dir, "bolt.md"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	c := Client{TplDir: dir}

	argv, instructions, err := c.TemplateCommand("bolt")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"env", "PI_HOME=<herdr-dir>/pi-home/agent", "pi-bolt"}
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
