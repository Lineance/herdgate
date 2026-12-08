package schedule

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	toml "github.com/pelletier/go-toml/v2"

	"github.com/Lineance/herdgate/internal/config"
)

// regTemplate is one unit registration template: the unit suffix plus the
// fixed [Install] skeleton. Everything else in a generated unit is either
// mechanism ([Unit] header, the pairing Unit= line) or user content lines
// passed through verbatim — systemd is the only validator.
type regTemplate struct {
	Suffix  string   `toml:"suffix"`
	Install []string `toml:"install"`
}

// suffixRe pins the suffix to a safe lowercase unit extension (it lands in
// file names and section headers).
var suffixRe = regexp.MustCompile(`^[a-z]+$`)

// loadRegistrations reads <dir>/*.toml as registration templates; per-file
// problems become warnings, a missing dir is a setup error pointing at the
// shipped assets.
func loadRegistrations(dir string) (map[string]regTemplate, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, fmt.Errorf(
				"registrations dir %s missing: copy assets/registrations/*.toml there (see README)", dir)
		}
		return nil, nil, err
	}
	regs := map[string]regTemplate{}
	var warnings []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".toml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("registration %s: %v", name, err))
			continue
		}
		var rt regTemplate
		if err := toml.Unmarshal(b, &rt); err != nil {
			warnings = append(warnings, fmt.Sprintf("registration %s: %v", name, err))
			continue
		}
		if rt.Suffix == "" || !suffixRe.MatchString(rt.Suffix) {
			warnings = append(warnings, fmt.Sprintf("registration %s: suffix must be [a-z]+: skipped", name)) // finding #19
			continue
		}
		regs[strings.TrimSuffix(name, ".toml")] = rt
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
