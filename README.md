# herdgate

<img src="assets/icon.svg" width="96" align="right" alt="herdgate icon">

[![ci](https://github.com/Lineance/herdgate/actions/workflows/ci.yml/badge.svg)](https://github.com/Lineance/herdgate/actions/workflows/ci.yml)
[![release](https://img.shields.io/github/v/release/Lineance/herdgate)](https://github.com/Lineance/herdgate/releases)
[![license](https://img.shields.io/badge/license-MIT-yellow.svg)](LICENSE)

A personal agent orchestration layer on top of herdr-core: **timer / webhook /
manual** triggers converge into a single dispatch entry point, with tasks
managed as plain folders.

> Full specification (semantics, boundaries and trade-offs):
> [spec/herdgate-spec.md](spec/herdgate-spec.md)

## How it fits together

```
triggers                     herdgate (Go, resident)                execution
systemd timer (dumb alarm) ──┐
webhook (scripts/agents) ────┼─→ POST /task/<name> → dispatch state machine
manual (CLI)             ────┘        ↓ placeholder injection {dir}{workspace}{outcome}
                                    hc run --bg --cwd <workspace> <template> <prompt>
                                        ↓
                                 herdr persistent terminals (live monitoring)
```

- Task definitions (`<root>/<task>/{prompt.md, task.toml}`) are
  decoupled from workspaces (`[paths].workspace`): sync roots carry only
  lightweight definition files; high-frequency writes stay on local disk.
- agent / harness / model choice lives in **herdr's native template system**
  (a separate layer); herdgate only references a template name.
- herdgate is stateless: the task registry is the filesystem, everything is
  read live.

## Requirements

- Linux with systemd (user units; `loginctl enable-linger <user>` recommended)
- herdr-core with the `hc` CLI installed (default path `/usr/local/bin/hc`)

## Install

From releases (linux amd64/arm64):

```bash
curl -sfL -o herdgate \
  https://github.com/Lineance/herdgate/releases/latest/download/herdgate-linux-arm64
sudo install -m 755 herdgate /usr/local/bin/herdgate
```

Or with a Go toolchain:

```bash
go install github.com/Lineance/herdgate@latest
```

Updating an existing deployment: re-run the install step with the new release
(or wrap it in a small script that also runs
`systemctl --user restart herdgate.service`), then
`herdgate reconcile` if unit naming changed.

## Configure

Default path `~/.config/herdgate/gate.toml`; every field has a default
(roots default to `~/herdgate/{cloud,local}`, the values below are a
deployment example). Once, copy the shipped registration templates and the
default dispatch script into their dirs:

```bash
mkdir -p ~/.config/herdgate/{registrations,trigger} ~/.local/state/herdgate
cp assets/registrations/*.toml ~/.config/herdgate/registrations/
cp assets/trigger/dispatch.sh ~/.config/herdgate/trigger/
chmod 600 ~/.config/herdgate/notify/*.sh   # channel scripts carry secrets
```

```toml
[listen]
addr = "127.0.0.1:8090"          # loopback only
token = "<random-string>"         # write auth; empty = auth disabled
template = "default"              # default herdr template

[roots]
paths = ["/srv/herdgate/cloud", "/srv/herdgate/local"]

[herdr]
hc = "/usr/local/bin/hc"

[systemd]
scope = "user"
unit_prefix = "herd-task-"

[store]
dir = ""                         # event log dir; empty = ~/.local/state/herdgate

[notify]
dir = ""                         # channel scripts; empty = send endpoint off

[registrations]
dir = ""                         # unit registration templates; empty = ~/.config/herdgate/registrations

[trigger]
dir = ""                         # inbound trigger scripts (dispatch.sh); empty = ~/.config/herdgate/trigger
```

## Usage

```bash
herdgate serve                     # resident: startup reconcile, then HTTP API
herdgate reconcile                 # align systemd timers after task changes
herdgate dispatch daily-report "focus on costs"  # trigger a task now
herdgate status                    # tasks + timers overview
herdgate health                    # probe
```

Web dashboard on `GET /ui` (read-only): timers, live agent status, recent
dispatches. Writes require the token once; the browser remembers it as a
persistent cookie.

## Task definition example (sync root: editable from any device)

```toml
# <cloud root>/daily-report/task.toml
[paths]
workspace = "<local root>/daily-report/"       # heavy writes stay local
outcome   = "<cloud root>/daily-report/outcome/" # artifacts back to the sync root

[schedule]
oncalendar = ["Mon..Fri *-*-* 09:00:00"]       # full systemd.time semantics
```

```markdown
<!-- prompt.md: plain text -->
Check container status, generate a daily report.
```

Flow: `herdgate reconcile` (register the timer) → at trigger time a dumb
alarm curl pokes the hub → the agent works in the workspace → artifacts land
in the outcome folder.

## Triggers (optional)

Everything is a trigger: one `[[trigger]]` entry in task.toml + one script
in the shared trigger dir. The hub ships `timer` and `path` (inotify)
registration templates and a default `dispatch.sh`; add your own as plain
files.

```toml
# gate.toml
[trigger]
dir = ""                         # default = ~/.config/herdgate/trigger

# task.toml — default alarm on a calendar (dispatch.sh runs herdgate dispatch)
[[trigger]]
type  = "timer"
lines = ["OnCalendar=*-*-* *:00/15:00"]

# task.toml — run a custom script instead (resolved from the trigger dir)
[[trigger]]
type   = "timer"
script = "pr.sh"
lines = ["OnCalendar=*-*-* *:00/15:00"]

# task.toml — inotify via the path registration (pure systemd, no hub code)
[[trigger]]
type  = "path"
name  = "inbox"
lines = ["PathModified=inbox/"]
```

Note: path units have no catch-up semantics — events while the host is
down are lost; scripts must tolerate that. `[[trigger]]` is an array of
tables (never `[trigger.xx.sh]` — the TOML dot trap).

## Agent integration

Agents use the same HTTP API as the CLI; [`SKILL.md`](SKILL.md) is the
agent-facing guide — install it into your agent harness as a skill. Never
expose `/task/<name>/send` through a reverse proxy on the hub machine — a
local proxy makes external traffic look loopback-trusted.

## Development

```bash
gofmt -w . && go vet ./... && golangci-lint run && go test ./...
```

Conventions: single-line English comments; single-line English commits;
one commit per feature.

## License

[MIT](LICENSE)
