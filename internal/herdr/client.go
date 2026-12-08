// Package herdr wraps the hc CLI. It is the only place herdgate talks to
// herdr; swapping the CLI for the connect socket API touches this package only.
package herdr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Runner executes one hc invocation and returns its stdout.
type Runner func(argv ...string) (string, error)

// Client talks to herdr through the hc CLI.
type Client struct {
	HC     string // hc CLI path
	TplDir string // herdr templates dir; empty = <userconfig>/herdr-core/templates
	Runner Runner // injectable for tests; nil = exec the real hc
}

// New returns a client with the default exec-based runner.
func New(hc string) Client {
	return Client{HC: hc, Runner: cliRunner}
}

func cliRunner(argv ...string) (string, error) {
	var out, errb bytes.Buffer
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := err.Error()
		if errb.Len() > 0 {
			msg += ": " + strings.TrimSpace(errb.String())
		}
		return out.String(), fmt.Errorf("hc %s: %s", strings.Join(argv[1:2], " "), msg)
	}
	return out.String(), nil
}

// Terminal is one herdr terminal as reported by `hc ls --all --json`.
// Unknown fields are tolerated: only these keys are read.
type Terminal struct {
	Address string `json:"address"`
	Name    string `json:"name"` // set by hc run --name; may be empty for auto ids
	Agent   string `json:"agent"`
	Cwd     string `json:"cwd"`
	State   string `json:"state"` // live | finished
	Started string `json:"started"`
}

// LsAll returns every terminal (live and finished) from `hc ls --all --json`.
func (c Client) LsAll() ([]Terminal, error) {
	out, err := c.Runner(c.HC, "ls", "--all", "--json")
	if err != nil {
		return nil, err
	}
	var doc struct {
		Terminals []Terminal `json:"terminals"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return nil, fmt.Errorf("parse hc ls output: %w", err)
	}
	return doc.Terminals, nil
}

// Get returns the raw JSON state of one terminal (includes OSC 7501 status).
func (c Client) Get(name string) (string, error) {
	return c.Runner(c.HC, "get", name, "--json")
}

// DefaultTemplatesDir returns the herdr templates directory
// (~/.config/herdr-core/templates).
func DefaultTemplatesDir() string {
	base, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(base, "herdr-core", "templates")
}

// UpsertTemplate writes content as <name>.md into the templates dir,
// creating the dir as needed. Task-local template.md lands here at dispatch
// time so edits take effect without a reconcile (spec §5).
func (c Client) UpsertTemplate(name, content string) error {
	dir := c.TplDir
	if dir == "" {
		dir = DefaultTemplatesDir()
	}
	if dir == "" {
		return fmt.Errorf("no templates dir resolvable")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(dir, name+".md")
	// finding #14: temp file + rename, so a concurrent hc run never reads
	// a truncated half-template
	tmp, err := os.CreateTemp(dir, ".template-*")
	if err != nil {
		return err
	}
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close() // cleanup errors cannot mask the write failure
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// TemplateCommand resolves a herdr template into the launch argv plus the
// instruction body (spec §5). A missing template file degrades gracefully:
// the name itself is used as a raw program (hc native behavior).
func (c Client) TemplateCommand(name string) (argv []string, instructions string, err error) {
	dir := c.TplDir
	if dir == "" {
		base, e := os.UserConfigDir()
		if e != nil {
			return nil, "", e
		}
		dir = filepath.Join(base, "herdr-core", "templates")
	}
	b, err := os.ReadFile(filepath.Join(dir, name+".md"))
	if os.IsNotExist(err) {
		return []string{name}, "", nil // raw program fallback
	}
	if err != nil {
		return nil, "", err
	}
	// Split "--- frontmatter --- body" without a YAML parser: only the
	// command line is needed, everything else stays herdr's business.
	parts := strings.SplitN(string(b), "---", 3)
	if len(parts) < 3 {
		return []string{name}, "", nil
	}
	for _, line := range strings.Split(parts[1], "\n") {
		if s := strings.TrimSpace(line); strings.HasPrefix(s, "command:") {
			if rest := strings.TrimSpace(strings.TrimPrefix(s, "command:")); rest != "" {
				argv = strings.Fields(rest)
			}
			break
		}
	}
	if len(argv) == 0 {
		argv = []string{name}
	}
	instructions = strings.TrimSpace(parts[2])
	return argv, instructions, nil
}

// MachineExists reports whether the named machine is configured
// (hc machine ls). Unknown fields in the listing are tolerated.
func (c Client) MachineExists(name string) (bool, error) {
	out, err := c.Runner(c.HC, "machine", "ls", "--json")
	if err != nil {
		return false, err
	}
	var doc struct {
		Machines []struct {
			Name string `json:"name"`
		} `json:"machines"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		return false, fmt.Errorf("parse hc machine ls output: %w", err)
	}
	for _, m := range doc.Machines {
		if m.Name == name {
			return true, nil
		}
	}
	return false, nil
}

// ExecOn runs one command on a machine without a terminal (e.g. the remote
// mkdir -p for a task's dirs); hc's own timeout applies.
func (c Client) ExecOn(machine string, argv ...string) (string, error) {
	if len(argv) == 0 {
		return "", fmt.Errorf("empty argv for exec on %s", machine)
	}
	full := append([]string{c.HC, "exec", "--on", machine}, argv...)
	return c.Runner(full...)
}

// EnsureDirs creates the task's workspace and outcome dirs, locally or —
// when a machine is named — remotely via hc exec.
func (c Client) EnsureDirs(machine string, dirs ...string) error {
	if machine == "" {
		for _, dir := range dirs {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
		}
		return nil
	}
	args := append([]string{"mkdir", "-p"}, dirs...)
	_, err := c.ExecOn(machine, args...)
	return err
}

// RunBG spawns argv in a persistent background terminal whose first message is
// firstMessage (spec §4.3 step 6). rm is an hc flag and must precede argv, or
// the agent CLI would receive it (ttl=rm, spec §3.3). A non-empty machine
// targets a remote herdr via --on (spec §9).
func (c Client) RunBG(name, cwd string, argv []string, firstMessage string, rm bool, machine string) error {
	if len(argv) == 0 {
		return fmt.Errorf("empty argv for terminal %s", name)
	}
	full := []string{c.HC, "run", "--bg", "--name", name, "--cwd", cwd}
	if machine != "" {
		full = append(full, "--on", machine)
	}
	if rm {
		full = append(full, "--rm")
	}
	full = append(full, argv...)
	full = append(full, firstMessage)
	_, err := c.Runner(full...)
	return err
}

// Send injects a message into a live terminal.
func (c Client) Send(name, message string) error {
	_, err := c.Runner(c.HC, "send", name, message)
	return err
}

// Status returns the OSC 7501 status of a terminal (idle|working|done|
// blocked|error), or "" when it reports none.
func (c Client) Status(name string) string {
	raw, err := c.Get(name)
	if err != nil {
		return ""
	}
	var m map[string]any
	if json.Unmarshal([]byte(raw), &m) != nil {
		return ""
	}
	v, _ := m["status"].(string)
	return v
}

// Rm removes a finished terminal.
func (c Client) Rm(name string) error {
	_, err := c.Runner(c.HC, "rm", name)
	return err
}

// ServerStart starts the herdr core if it is not running (spec §7).
func (c Client) ServerStart() error {
	_, err := c.Runner(c.HC, "server", "start")
	return err
}
