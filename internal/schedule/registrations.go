package schedule

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Lineance/herdgate/internal/config"
)

// regTemplate is one unit registration: a literal systemd unit text with
// {{task}}/{{label}}/{{lines}}/{{unit}} placeholders. The template file
// name's extension is the extension of the generated units (timer.timer →
// herd-task-*.timer); the section header is authored in real systemd syntax,
// so a template can be checked with systemd-analyze verify.
type regTemplate struct {
	Suffix string // unit extension, from the template file name
	Text   string // the unit text
}

// suffixRe pins the suffix to a safe lowercase unit extension (it lands in
// file names and section headers).
var suffixRe = regexp.MustCompile(`^[a-z]+$`)

// loadRegistrations reads every file in dir as a registration template;
// per-file problems become warnings, a missing dir is a setup error
// pointing at the shipped assets.
func loadRegistrations(dir string) (map[string]regTemplate, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf(
				"registrations dir %s missing: copy assets/registrations/* there (see README)", dir)
		}
		return nil, nil, err
	}
	regs := map[string]regTemplate{}
	var warnings []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			continue
		}
		ext := filepath.Ext(name)
		if ext == "" || ext == "." || !suffixRe.MatchString(strings.TrimPrefix(ext, ".")) {
			warnings = append(warnings, fmt.Sprintf("registration %s: extension must be .[a-z]+: skipped", name)) // finding #19
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("registration %s: %v", name, err))
			continue
		}
		regs[strings.TrimSuffix(name, ext)] = regTemplate{
			Suffix: strings.TrimPrefix(ext, "."),
			Text:   string(b),
		}
	}
	return regs, warnings, nil
}

// registrationsDir resolves the registration template dir: [registrations].dir
// or the config-dir default.
func registrationsDir(cfg config.Config) string {
	if cfg.Registrations.Dir != "" {
		return cfg.Registrations.Dir
	}
	return config.DefaultRegistrationsDir()
}

// triggerDir resolves the inbound trigger script dir: [trigger].dir or the
// config-dir default.
func triggerDir(cfg config.Config) string {
	if cfg.Trigger.Dir != "" {
		return cfg.Trigger.Dir
	}
	return config.DefaultTriggerDir()
}
