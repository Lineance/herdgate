package schedule

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"text/template"

	"github.com/Lineance/herdgate/internal/config"
	"github.com/Lineance/herdgate/internal/model"
)

// auxUnit is one generated auxiliary unit (a timer, a path watcher, ...).
type auxUnit struct {
	Name    string // unit file name
	Content string
	Enable  bool // carries an [Install] section → participates in enable bookkeeping
}

// systemdEscape renders an instance name the way systemd-escape --path
// does: '/' becomes '-', safe characters stay, everything else becomes
// \xNN.
func systemdEscape(s string) string {
	s = strings.TrimLeft(s, "/") // a leading slash vanishes (systemd -p semantics)
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == ':', c == '.', c == '_':
			b.WriteByte(c)
		case c == '/':
			b.WriteByte('-')
		default:
			fmt.Fprintf(&b, "\\x%02x", c)
		}
	}
	return b.String()
}

// alarmInstance is the alarm template instance poking one task: every
// trigger without its own script converges here. The instance is escaped
// like any systemd unit name.
func alarmInstance(cfg config.Config, task string) string {
	return strings.TrimSuffix(cfg.Systemd.UnitPrefix, "-") + "@" + systemdEscape(task) + ".service"
}

// runnerInstance runs one script inside the generic runner template.
func runnerInstance(cfg config.Config, script string) string {
	return strings.TrimSuffix(cfg.Systemd.UnitPrefix, "-") + "-run@" + systemdEscape(script) + ".service"
}

// SingletonUnits renders the two static template services: the alarm
// dispatcher (runs dispatch.sh <task>) and the generic script runner.
// Content depends only on config, so reconcile rewrites them only when it
// changes; they carry no [Install] and are never enabled themselves.
func SingletonUnits(cfg config.Config) map[string]string {
	prefix := strings.TrimSuffix(cfg.Systemd.UnitPrefix, "-")
	dispatch := filepath.Join(triggerDir(cfg), "dispatch.sh")
	alarm := "[Unit]\nDescription=herdgate alarm dispatcher\n\n[Service]\nType=oneshot\nExecStart=/bin/bash " + dispatch + " %I\n"
	runner := "[Unit]\nDescription=herdgate script runner\n\n[Service]\nType=oneshot\nExecStart=/bin/bash %I\n"
	return map[string]string{
		prefix + "@.service":     alarm,
		prefix + "-run@.service": runner,
	}
}

// ExpandTasks renders the desired auxiliary units for every task: generic
// registrations plus the legacy [schedule]/oncalendar sugar (which expands
// to the timer registration). Content lines pass through verbatim; the
// template owns everything else. Per-problem warnings are collected, never
// fatal.
func ExpandTasks(cfg config.Config, tasks []model.Task, regs map[string]regTemplate) ([]auxUnit, []string) {
	var out []auxUnit
	var warnings []string
	seen := map[string]bool{}
	runnerSeen := map[string]string{} // instance → task/label (finding #7)
	add := func(t model.Task, u auxUnit, w string) {
		if w != "" {
			warnings = append(warnings, w)
			return
		}
		if seen[u.Name] {
			warnings = append(warnings, fmt.Sprintf("task %q: duplicate unit %s: skipped", t.Name, u.Name))
			return
		}
		seen[u.Name] = true
		out = append(out, u)
	}
	for _, t := range tasks {
		// legacy [schedule] sugar: one timer per task, all calendars in one unit
		if len(t.Toml.Schedule.OnCalendar) > 0 {
			lines := make([]string, 0, len(t.Toml.Schedule.OnCalendar)+1)
			for _, cal := range t.Toml.Schedule.OnCalendar {
				lines = append(lines, "OnCalendar="+cal)
			}
			persistent := "true"
			if t.Toml.Schedule.Persistent != nil && !*t.Toml.Schedule.Persistent {
				persistent = "false"
			}
			lines = append(lines, "Persistent="+persistent)
			reg, w := lookupReg(t, "timer", regs)
			if w != "" {
				warnings = append(warnings, w)
				continue
			}
			u, w := renderAux(cfg, t, reg, t.Name, "", lines)
			add(t, u, w)
		}
		idx := 0
		for _, trig := range t.Toml.Trigger {
			idx++
			typ := trig.Type
			if typ == "" {
				typ = "timer"
			}
			label := trig.Name
			if label == "" {
				label = trig.Script
			}
			if label == "" {
				label = fmt.Sprintf("trig-%d", idx)
			}
			lines := append([]string(nil), trig.Lines...)
			if trig.OnCalendar != "" {
				lines = append(lines, "OnCalendar="+trig.OnCalendar)
			}
			if trig.Script != "" {
				// finding #7: systemd-escape folds '/' to '-', so a/b.sh and
				// a-b.sh share one runner instance — flag the collision
				inst := runnerInstance(cfg, filepath.Join(triggerDir(cfg), trig.Script))
				if prev, dup := runnerSeen[inst]; dup {
					warnings = append(warnings, fmt.Sprintf(
						"task %q: trigger %q runner instance collides with %s (systemd-escape): skipped",
						t.Name, label, prev))
					continue
				}
				runnerSeen[inst] = t.Name + "/" + label
			}
			reg, w := lookupReg(t, typ, regs)
			if w != "" {
				warnings = append(warnings, w)
				continue
			}
			u, w := renderAux(cfg, t, reg, label, trig.Script, lines)
			add(t, u, w)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, warnings
}

// lookupReg resolves a registration template by type name.
func lookupReg(t model.Task, typ string, regs map[string]regTemplate) (regTemplate, string) {
	reg, ok := regs[typ]
	if !ok {
		return regTemplate{}, fmt.Sprintf("task %q: unknown registration type %q: skipped", t.Name, typ)
	}
	return reg, ""
}

// renderAux renders one auxiliary unit from the registration template and
// the trigger's lines; a non-empty warning means the unit was skipped.
func renderAux(cfg config.Config, t model.Task, reg regTemplate, label, script string, lines []string) (auxUnit, string) {
	// finding #2: task names and labels land in unit file names and Unit=
	// instances — reject anything that could traverse or confuse, and
	// escape the rest into systemd-safe form
	if strings.Contains(label, "/") || strings.Contains(label, "..") ||
		strings.Contains(t.Name, "/") || strings.Contains(t.Name, "..") {
		return auxUnit{}, fmt.Sprintf("task %q: unsafe name or label %q: skipped", t.Name, label)
	}
	if len(lines) == 0 {
		return auxUnit{}, fmt.Sprintf("task %q: trigger %q has no content lines: skipped", t.Name, label)
	}
	var unit string
	if script != "" {
		unit = runnerInstance(cfg, filepath.Join(triggerDir(cfg), script))
	} else {
		unit = alarmInstance(cfg, t.Name)
	}
	// stdlib text/template with missingkey=error: a typo'd placeholder in a
	// template fails loudly instead of silently rendering wrong units
	tmpl, err := template.New(reg.Suffix).Option("missingkey=error").Parse(reg.Text)
	if err != nil {
		return auxUnit{}, fmt.Sprintf("task %q: registration %q does not parse: %v: skipped", t.Name, reg.Suffix, err)
	}
	var buf bytes.Buffer
	err = tmpl.Execute(&buf, map[string]string{
		"Task": t.Name, "Label": label, "Lines": strings.Join(lines, "\n"), "Unit": unit,
	})
	if err != nil {
		return auxUnit{}, fmt.Sprintf("task %q: registration %q failed to render: %v: skipped", t.Name, reg.Suffix, err)
	}
	text := buf.String()
	if !strings.Contains(text, "Unit=") {
		return auxUnit{}, fmt.Sprintf(
			"task %q: registration %q rendered without a Unit= pairing: skipped",
			t.Name, reg.Suffix)
	}
	name := cfg.Systemd.UnitPrefix + systemdEscape(t.Name) + "-trig-" + systemdEscape(label) + "." + reg.Suffix
	if label == t.Name {
		name = cfg.Systemd.UnitPrefix + systemdEscape(t.Name) + "." + reg.Suffix
	}
	return auxUnit{Name: name, Content: text, Enable: hasInstallSection(text)}, ""
}

// hasInstallSection reports whether a rendered unit carries an [Install]
// section (exact line match) and thus participates in enable bookkeeping.
func hasInstallSection(content string) bool {
	for _, ln := range strings.Split(content, "\n") {
		if strings.TrimSpace(ln) == "[Install]" {
			return true
		}
	}
	return false
}
