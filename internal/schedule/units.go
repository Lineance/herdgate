package schedule

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lineance/herdgate/internal/config"
	"github.com/Lineance/herdgate/internal/model"
)

// DesiredUnits renders every unit file that should exist for the given tasks.
// Key = unit file name, value = full content.
//
// Schedule tasks render as <prefix><task>.timer firing <prefix><task>.service,
// which pokes the hub webhook. Script triggers render as
// <prefix><task>-trig-<script>.{service,timer} running the script directly
// (spec §4.7). Tasks without schedule/triggers render nothing.
func DesiredUnits(cfg config.Config, tasks []model.Task) (map[string]string, []string) {
	units := map[string]string{}
	var warnings []string
	url := "http://" + cfg.Listen.Addr + "/task/"

	for _, t := range tasks {
		// schedule units key off the [schedule] section only; a trigger's
		// calendar renders as its own -trig- units below (never both)
		if len(t.Toml.Schedule.OnCalendar) > 0 {
			svc := fmt.Sprintf(`[Unit]
Description=herdgate task: %[1]s

[Service]
Type=oneshot
ExecStart=/usr/bin/curl -s -X POST -H "X-Token: %[2]s" \
  -o /dev/null -w "%%{http_code}" \
  %[3]s%[1]s`, t.Name, cfg.Listen.Token, url)
			units[cfg.Systemd.UnitPrefix+t.Name+".service"] = svc + "\n"

			var cals []string
			for _, cal := range t.Toml.Schedule.OnCalendar {
				cals = append(cals, "OnCalendar="+cal)
			}
			persistent := "true"
			if t.Toml.Schedule.Persistent != nil && !*t.Toml.Schedule.Persistent {
				persistent = "false"
			}
			timer := fmt.Sprintf(`[Unit]
Description=herdgate schedule: %[1]s

[Timer]
%[2]s
Persistent=%[3]s

[Install]
WantedBy=timers.target`, t.Name, strings.Join(cals, "\n"), persistent)
			units[cfg.Systemd.UnitPrefix+t.Name+".timer"] = timer + "\n"
		}

		for _, trig := range t.Toml.Trigger {
			if trig.OnCalendar == "" {
				// P2-11: an empty calendar renders a broken OnCalendar= line
				// that fails daemon-reload (and can abort the whole reconcile)
				warnings = append(warnings, fmt.Sprintf(
					"task %q: trigger %q has empty oncalendar: skipped", t.Name, trig.Script))
				continue
			}
			scriptPath := filepath.Join(t.Dir, "trigger", trig.Script)
			if _, err := os.Stat(scriptPath); err != nil {
				warnings = append(warnings, fmt.Sprintf(
					"task %q: trigger %q has no script on disk: skipped", t.Name, trig.Script))
				continue
			}
			base := cfg.Systemd.UnitPrefix + t.Name + "-trig-" + trig.Script
			// wrap with bash: the FUSE/WebDAV round-trip strips the exec bit,
			// so invoking the script directly would fail with EACCES
			svc := fmt.Sprintf(`[Unit]
Description=herdgate trigger: %[1]s/%[2]s

[Service]
Type=oneshot
ExecStart=/bin/bash %[3]s`, t.Name, trig.Script, scriptPath)
			if trig.Timeout != "" {
				svc += fmt.Sprintf("\nTimeoutStartSec=%s", trig.Timeout)
			}
			units[base+".service"] = svc + "\n"

			timer := fmt.Sprintf(`[Unit]
Description=herdgate trigger schedule: %[1]s/%[2]s

[Timer]
OnCalendar=%[3]s

[Install]
WantedBy=timers.target`, t.Name, trig.Script, trig.OnCalendar)
			units[base+".timer"] = timer + "\n"
		}
	}
	return units, warnings
}
