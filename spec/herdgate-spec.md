# herdgate specification

> Scheduling and dispatch layer for personal agents, on top of herdr-core.
>
> Status: v1.0 (2026-12-07) — minimal token auth, no defensive design,
> simplest implementation that works.
>
> Runs on any Linux host with systemd user units and herdr-core; authored on
> Raspberry Pi OS (arm64).

## 1. Goals and non-goals

### Goals

- Add **timer / webhook / manual** triggering on top of herdr-core, with all
  three converging into a single dispatch entry point.
- **Tasks are folders**: the definition layer (`prompt.md` / `task.toml`)
  is physically separated from the work layer (`[paths].workspace`).
- **Declarative scheduling**: `oncalendar` entries in `task.toml` are
  translated into systemd user timer units whose lifecycle the hub manages.
- **Agents are decoupled**: herdr's native template system owns agent,
  harness and model choices; the hub only references a template name.
- **A minimal read-only dashboard**: registered timers, live agent status
  and uptime, recent dispatch events.
- Lightweight: one static Go binary, resident memory target < 30 MB, zero
  polling; definition changes take effect through a one-shot reconcile.

### Non-goals (v1)

- Task queues / retries: a trigger fires the dispatch; a re-trigger while the
  task is running is ignored.
- Multi-user / multi-token.
- Push notifications (left for later).
- A heavy dashboard: no editing, charts, alerting or persisted history.
- A task execution history database (herdr terminals plus journald cover it).
- Input-file shipping for remote tasks (§9); local tasks reach inputs
  naturally via `{dir}`.

## 2. System roles

```
triggers (all plain system mechanisms; the hub only adds the network entry)
  systemd *.timer   scheduled        → ExecStart: curl POST /task/<name>
  webhook           external / API   → POST /task/<name>
              ↓ everything converges on the single execution entry
herdgate dispatch(task name):
  read task.toml + prompt.md → hc run --bg --cwd <workspace> <template> <prompt>
              ↓
herdr-core persistent terminal (monitored live from desktop or phone)
```

| Component | Responsibility | Deliberately not doing |
|---|---|---|
| systemd timer | fire one curl at the hub (trigger) | read config, execute, know about `hc` |
| herdgate | webhook entry; schedule→timer reconcile; the only dispatch implementation; terminal TTL cleanup | poll, run its own scheduler, touch the sync drive internals |
| herdr-core | persistent terminals, live monitoring | scheduling |
| sync drive | store task roots, sync across devices | know about agents |
| agent (template) | do the work inside the task workspace | spawn sub-agents (convention) |

### Invariants

1. **Single execution entry point**: `POST /task/<name>`. Calling `hc run`
   directly is a debugging escape hatch only.
2. **Control-plane changes apply via reconcile** (once at startup, plus
   manual or remote triggers). No resident file watching. `prompt.md` and
   workspace changes need no action — they are read at dispatch time.
3. **The filesystem is the task registry.** The hub keeps no task state of
   its own (stateless hub).
4. **systemd stays a dumb alarm clock.** Unit files are hub-generated and
   never hand-edited.
5. **The hub and the sync drive are decoupled.** Task roots are plain
   configured paths; an unmounted or missing root is skipped at discovery,
   and local tasks are unaffected.

## 3. Task format

### 3.1 Roots (configurable; location is the sync semantics)

| Root (default) | Meaning | Visible on other devices |
|---|---|---|
| `~/herdgate/cloud/<task>/` | **sync-type**: placed on any sync drive mount, editable everywhere | yes |
| `~/herdgate/local/<task>/` | **local-type**: this machine only, zero sync overhead | no |

- Root paths are configurable in `[roots]` and the array accepts any number
  of entries.
- **Location is the semantics**: which root a task lives in decides whether
  it syncs; `task.toml` does not restate it.
- A missing or unmounted root is skipped at discovery; other roots are
  unaffected.

### 3.2 A task is a folder

```
<root>/<task-name>/            definition layer: small files only
  ├─ prompt.md     required. plain prompt body (no frontmatter),
  │                read fresh at every dispatch
  ├─ task.toml     optional. [paths] plus scheduling / mode / terminal config
  └─ (input files may live here; the agent reads them via {dir})

work layer (paths from [paths], decoupled from the definition layer):
  workspace = configured path (default <root>/<task>/workspace/)  ← agent cwd
  outcome   = configured path (default = workspace)               ← final artifacts;
                                                                    point it back at the
                                                                    cloud root to make them
                                                                    visible everywhere
```

Why the split: the sync root only carries lightweight definition files, so
high-frequency agent writes never cross the sync/FUSE boundary. Location is
the abstraction — create or edit a task from any device, run with zero sync
overhead locally, publish artifacts back to the sync root.

### 3.3 `task.toml` schema (every field optional)

```toml
template = "default"                # optional; herdr template name
                                    # (falls back to gate.toml's template)

[paths]                             # work layer and artifact paths (§3.2)
workspace = ""                      # default = <task>/workspace/
outcome   = ""                      # default = workspace (point at the cloud
                                    #   root to make artifacts visible everywhere)

[schedule]                          # omit the section = no timer; webhook/manual only
oncalendar = [                      # systemd OnCalendar expressions; array = multiple
  "Mon *-*-* 08:00:00",             #   every Monday at 08:00
  "Fri *-*-* 17:30:00",
]                                   # full syntax: ranges, lists, steps, months, ...
persistent = true                   # default true: missed times while the host was
                                    #   down re-run once at boot

[run]
mode = "fresh"                      # fresh (default) | append (see below)

[terminal]
ttl = "forever"                     # forever (default; the terminal IS the history)
                                    # | rm (dispatch passes hc run --rm: removed on exit)
                                    # | <duration> (lazy TTL cleanup)

[[trigger]]                         # optional; one entry per trigger registration
type = "timer"                      # registration template name (assets/registrations)
name = "pr"                         # unit label; default: script name or index
lines = [                           # raw content lines for the [<suffix>] section
  "OnCalendar=*-*-* *:00/15:00",    #   passed through verbatim — systemd validates
]
script = "pr.sh"                    # optional: script in gate.toml's [trigger].dir;
                                    #   omit = the default alarm (dispatch.sh)
```

- `mode` decides what a trigger means while a terminal of the same task is
  still live (the terminal's own lifetime is `ttl`'s business, not `mode`'s):
  - `fresh` (default): an independent session per trigger. While that live
    terminal is still working (OSC status `working`/`blocked`/`error`, or no
    status yet) the trigger is **ignored** and logged — two agents on one task
    at the same time are never wanted. Once its turn has ended (`done`/`idle`)
    a new session is started; releasing the old one (`ttl`, `hc rm`) is the
    operator's job, not the gate's.
  - `append`: one conversation per task. A trigger while a terminal is live is
    delivered into it with `hc send` (immediately, mid-turn included); with no
    live terminal the template command gets `--continue`, resuming the most
    recent session in that cwd.
  - Requires the agent CLI behind the template to support `--continue`
    (pi/claude do natively); otherwise adjust the template.
- `oncalendar` syntax is systemd's own calendar expression
  (`systemd.time(7)`); no five-field cron translation is introduced.
- `[[trigger]]` entries use an array of tables instead of
  `[trigger.<script>]` to **defuse the TOML dot trap**: `[trigger.pr.sh]`
  silently parses as a nested table and loses the script name. Hand-edit
  safe.
- A `[[trigger]]` entry whose script does not exist is not scheduled
  (manual runs still work); the hub warns once.

### 3.4 Naming

- The folder name is also the herdr terminal name and the webhook route.
- **Globally unique across roots**: the same name under two roots disables
  **both** (dispatch answers 409) until one is renamed.
- Allowed characters: letters, digits, hyphens (URL routing needs it;
  no spaces, no `/`).

## 4. The hub

### 4.1 Configuration (`gate.toml`)

Default path: `~/.config/herdgate/gate.toml` (override with `-config`).

```toml
[listen]
addr = "127.0.0.1:8090"             # loopback only; exposure (reverse proxy /
                                    #   tunnel) is up to the operator
token = "<random-string>"           # writes need an X-Token header or the
                                    #   persistent hubtoken cookie; GET and the
                                    #   dashboard are unauthenticated
template = "default"                # default herdr template name

[roots]
paths = ["/srv/herdgate/cloud", "/srv/herdgate/local"]

[herdr]
hc = "/usr/local/bin/hc"

[systemd]
scope = "user"
unit_prefix = "herd-task-"

[store]
dir = ""                            # event log dir; empty = ~/.local/state/herdgate

[notify]
dir = ""                            # channel scripts; empty = send endpoint off

[registrations]
dir = ""                            # unit registration templates; empty = ~/.config/herdgate/registrations

[trigger]
dir = ""                            # inbound trigger scripts (dispatch.sh); empty = ~/.config/herdgate/trigger
```

### 4.2 HTTP API

Writes (`POST /task/<name>`, `POST /reconcile`, `POST /agents/<name>/rm`)
require an `X-Token` header or the persistent `hubtoken` cookie that the
dashboard sets after one entry, matching `gate.toml`'s token; `GET` and the
dashboard are unauthenticated. Three trust domains: public reads; token
writes (above); and agent writes — `POST /task/<name>/send` from a loopback
peer needs no token, and a non-loopback bind degrades it to token auth
(only the socket peer address is trusted, never forwarded headers). Errors
are uniform JSON: `{"error": "..."}`.

| Method | Path | Behavior | Success response |
|---|---|---|---|
| POST | `/task/<name>` | **the single dispatch entry** (§4.3); optional body `{"message":"..."}` | `202` JSON |
| GET | `/tasks` | scan roots live: name, path, schedule, mode, template, running | `200` JSON array |
| POST | `/reconcile` | run one schedule alignment (after creating/changing tasks) | `200` alignment summary |
| POST | `/agents/<name>/rm` | remove a finished terminal (equivalent to `hc rm <name>`) | `200` JSON |
| POST | `/task/<name>/send` | run the task's registered notify script (§4.7); body `{"channel","text"}` | `200`/`502` JSON |
| GET | `/health` | liveness probe | `200` |
| GET | `/` and `/ui` | minimal read-only dashboard (§4.6) | `200` HTML |

### 4.3 Dispatch state machine (the core; the only implementation)

```
dispatch(name, message?):
  1. locate the task: scan roots → <root>/<name>/prompt.md
     missing → 404 {"error":"task not found"}
  2. terminal state: hc ls for existence, OSC 7501 status via hc get
     ├─ no live terminal → dispatch (append adds --continue)
     ├─ live + append → hc send the message into it → 202 {injected:true}
     ├─ live + fresh + done/idle → start an independent session
     ├─ live + fresh + working/blocked/error/none → ignore + log
     │                                            → 202 {dispatched:false}
     └─ blocked additionally flags "needs human" on the dashboard
  3. parse task.toml (parse error → warn + all defaults; the prompt is the
     intent, config is garnish — dispatch never blocks on it)
  4. resolve paths: dir=<root>/<name>; workspace=paths.workspace or
     <dir>/workspace/; outcome=paths.outcome or workspace;
     mkdir -p workspace (and outcome when different)
  5. read prompt.md; assemble the first message: template instructions +
     prompt (+ message in fresh mode), with {dir} {workspace} {outcome}
     placeholders replaced by the real paths
  6. hc run --bg --name <name> --cwd <workspace> <template> "<first message>"
```

- Concurrency: no locks, no queues. Same-name mutual exclusion falls out of
  the fresh-mode ignore rule; different tasks run in parallel.
- Every dispatch appends an event to the `[store].dir` JSONL log (§4.1);
  the event schema carries a reserved `dedup_key` for future at-most-once
  integration (the §9 outlook).
- `prompt.md` is read once per dispatch (step 5) and never cached — the
  stateless-hub principle.

### 4.4 Control plane: schedule → systemd user units (reconcile)

**When it runs (one-shot; no resident watching)**

- hub startup: one full alignment
- `herdgate reconcile` (local command) or `POST /reconcile` (remote/shortcut):
  one manual alignment
- after creating or changing scheduled tasks: run reconcile once
  (daemon-reload is idempotent; extra runs are harmless)

**Algorithm (declarative alignment)**

```
desired set = the two static singleton services (alarm dispatcher + script runner)
            + every valid task's auxiliary units: the [schedule] sugar and each
              [[trigger]] entry expanded through its registration template
current set = unit files under the prefix (service/timer/path) in the user dir

for each desired unit:
  missing or content differs
    → write → daemon-reload → enable --now (units carrying [Install]:
      timers and paths; the singletons never carry one and are never enabled)
  content unchanged but disabled → re-enable (self-heals a manual disable
    or a partial previous run)
anything current but not desired (task deleted / schedule removed / script
  removed):
  → disable --now (if [Install]) → delete the unit files → daemon-reload
duplicate-disabled tasks: treated as not desired (units removed), warning logged
a configured root missing on disk: skip stale removal entirely (a failed
  mount must never look like "all schedules gone"), warning logged
```

**Generated units** (user units, `~/.config/systemd/user/`)

Two static singletons (content is config-only; rewritten only when it
changes; never enabled themselves):

`<prefix>@.service` — the alarm dispatcher:
```ini
[Unit]
Description=herdgate alarm dispatcher
[Service]
Type=oneshot
ExecStart=/bin/bash <trigger dir>/dispatch.sh %i
```

`<prefix>-run@.service` — the generic script runner:
```ini
[Unit]
Description=herdgate script runner
[Service]
Type=oneshot
ExecStart=/bin/bash %i
```

One auxiliary unit per trigger, assembled from the registration template
plus the task's verbatim content lines plus one pairing line:

`<prefix><name>.timer` (from the [schedule] sugar or a timer trigger):
```ini
[Unit]
Description=herdgate <name>: <label>
[Timer]
OnCalendar=<one line per toml calendar>
Persistent=<default true>
Unit=<prefix>@<name>.service            ← appended by the assembler
[Install]
WantedBy=timers.target                  ← from the registration template
```

Script triggers pair with the runner instead:
`Unit=<prefix>-run@<systemd-escaped script path>.service`. Scripts are
wrapped in `/bin/bash` because the sync-drive round-trip strips the exec
bit; there is no chmod and no TimeoutStartSec — scripts manage their own
timeout (the notify contract made the same choice).

**Prerequisites (one-time per host)**: `loginctl enable-linger <user>` so
user units run at boot. The hub process itself runs as
`~/.config/systemd/user/herdgate.service` (`Restart=always`, same user
scope).

### 4.5 When changes take effect

| Change | Effect |
|---|---|
| `prompt.md` / anything inside the workspace | **immediate** — read at dispatch, reconcile irrelevant |
| `task.toml` schedule or trigger added/modified | run `herdgate reconcile` (or `POST /reconcile`) once |
| task deleted / schedule removed | same (orphan timers are removed) |
| hub restart | automatic full alignment at startup |

### 4.6 Read-only web dashboard (minimal)

- Routes: `GET /` and `GET /ui` serve the same page; Go `html/template`
  embedded in the binary, zero frontend dependencies, zero build step.
- Three sections, all read live on every request (no cache, no persistence):
  1. **Timers**: task name, OnCalendar expression, next fire time
     (`systemctl --user list-timers 'herd-task-*'`), persistent flag.
  2. **Agents** (`hc ls --all --json`, then `hc get <t> --json` per live
     terminal): name, state (live/finished), OSC 7501 status
     (idle/working/done/blocked/error), a separate `busy` mark (live and
     actually working — `live` alone only means the process exists), uptime
     derived from start time, cwd.
     One subprocess per terminal — negligible at personal scale; a future
     `connect` socket API can remove the subprocess cost.
  3. **Recent dispatch events**: in-memory ring buffer, last 100 entries
     (time, task, source, result).
- Refresh: a manual reload button (no auto-refresh, no long polling, no
  WebSocket); responses carry `Cache-Control: no-store` so browsers never
  serve a stale page across deploys.
- Auth: dashboard reads are unauthenticated (the service binds loopback
  only); every write requires the X-Token header or the persistent
  `hubtoken` cookie — entered once, remembered by the browser (400-day cap).
- Mobile: viewport-aware layout, wide tables scroll horizontally, 16px
  inputs (avoids iOS focus zoom).
- Explicit non-goals: no editing, no charts, no history persistence.
- Event source tags (caller-reported, informational): hub-generated curl
  sends `X-Source: timer`; the CLI marks `manual`; plain HTTP defaults to
  `webhook`.

### 4.7 Trigger registrations and script triggers

**Everything is a trigger**: every `[[trigger]]` entry = one auxiliary
systemd unit (from a registration template) plus one activation script.
herdgate ships two registration templates (`timer`, `path`) and the default
`dispatch.sh`; users add more templates or scripts as plain files — the hub
never implements a channel itself, and systemd is the only validator
(content lines pass through verbatim, no whitelist).

**Script location**: all trigger scripts live in ONE dir (`gate.toml`
`[trigger].dir`; the official `dispatch.sh` lives there too). `task.toml`
references them by file name — no per-task directory, no second resolution
rule.

**Declaration** in `task.toml`:
```toml
[[trigger]]
type  = "timer"                       # registration template (timer | path | user-added)
name  = "pr"                          # unit label; default: script name or index
lines = ["OnCalendar=*-*-* *:00/15:00"]   # content lines, passed through verbatim
script = "pr.sh"                      # optional: run this script instead of dispatch.sh
```
Omitting `script` = the default alarm (`dispatch.sh`, which runs
`herdgate dispatch <task>`); giving `script` pairs the unit with the
generic runner. Legacy `oncalendar = "..."` on a `[[trigger]]` entry is
timer sugar, exactly equivalent to `lines = ["OnCalendar=..."]`.

**Execution model**: systemd activates the unit; the paired service runs
the script (or the alarm); the alarm POSTs the hub through the thin CLI.
A script decides for itself whether there is work and calls the hub — the
polling example below applies verbatim, just keep the script in the shared
dir.

**Script output contract** (any language):
```bash
#!/bin/bash
new=$(curl -sf api.github.com/repos/me/x/pulls | jq length) || exit 1
old=$(cat /tmp/prcount 2>/dev/null || echo 0)
if [ "$new" -gt "$old" ]; then
  echo $new > /tmp/prcount
  curl -s -X POST -H "X-Token: $TOKEN" -H "X-Source: $0" \
       -H "Content-Type: application/json" \
       -d '{"message":"new PR found, please summarize"}' \
       http://127.0.0.1:8090/task/pr-review
fi
```

- Work found: the script POSTs `/task/<own task>` itself (JSON
  `{"message": "..."}`, standard dispatch; `X-Token` read from gate.toml).
- No work: exit 0 silently.
- Non-zero exit: the error lands in the journal; scripts manage their own
  timeout (no TimeoutStartSec since the shared runner cannot vary it).
- **Trigger semantics stay local**: the script only decides whether to
  dispatch; the dispatch target can point at a remote machine via the
  task's `[node].machine` field (§9) — decisions local, execution remote,
  concerns orthogonal.

**Implementation details**

- Units: `<prefix><task>[-trig-<label>].<suffix>` (user scope, managed by
  the same reconcile as everything else; the two singletons are written
  alongside and never enabled).
- The runner wraps scripts in `/bin/bash` (the sync round-trip strips the
  exec bit); no chmod, no per-trigger timeout.
- Content lines are not validated by the hub; systemd is the only
  validator (load failures surface as reconcile warnings after
  daemon-reload).
- Path-based cascades ("A's outcome dir is B's inbox") are pure systemd
  choreography via the path registration; long-running subscriptions (a
  resident script POSTing per event) keep working unchanged.

**Notify contract (the return path; agents push text to the user)**: a
channel is a script plus a `[[notify]]` declaration in `task.toml` (name +
file under `gate.toml`'s `[notify].dir`; empty dir = endpoint off) — the
same registry philosophy as triggers; the hub ships feishu/telegram/ntfy
example scripts and never implements a channel itself.

- `POST /task/<name>/send` `{"channel":"telegram","text":"..."}`: the
  channel resolves against the task's own `[[notify]]` entries (names are
  task-scoped); loopback trust domain (§4.2); 4 KiB text cap; 30/min
  hub-wide fixed-window rate limit; execution is synchronous, no outbox —
  retrying is the caller's job; events land in the log as `source=send`.
- **Input**: stdin carries the text verbatim; `HERD_CHANNEL`/`HERD_TASK`
  env; argv is always empty (no quoting hazards); cwd is the script's dir;
  a 30s hard timeout kills the whole process group and counts as failure.
- **Output**: exit 0 = `200`; non-zero exit or timeout = `502` with the
  captured output (capped at 4 KiB) as `detail`; **stdout is never
  delivered to the user** — scripts do all delivering; the hub records
  diagnostics only.

### 4.8 CLI (same binary; a thin client over the API)

`herdgate` is one binary in two shapes: `serve` is the resident daemon (used
by systemd); every other subcommand is a thin wrapper over the HTTP API —
it reads addr/token from gate.toml and adds **no logic of its own**, so new
server capabilities are automatically available on the CLI:

| Command | Equivalent API |
|---|---|
| `herdgate serve` | start the resident daemon (systemd uses this) |
| `herdgate reconcile` | POST /reconcile |
| `herdgate dispatch <name> [message]` | POST /task/<name> |
| `herdgate status` | GET /tasks + `systemctl --user list-timers 'herd-task-*'` |
| `herdgate health` | GET /health |

Shortest path to trigger a task by hand: `herdgate dispatch daily-report`.
CLI-dispatched events are tagged `manual`.

## 5. Agents (herdr templates; independent of the hub)

- Agent / harness / model choices live in herdr's native template system
  (`~/.config/herdr-core/templates/<name>.md`), fully decoupled from the
  hub: the hub knows template names only — never commands, models or env.
- Template frontmatter: `name`, `description`, `command` (the launch
  binary, model flags and any env wiring the CLI needs).
- Switching model or harness = edit or add a template; **zero changes** in
  the hub or task.toml.
- `task.toml` `template` (optional) names a template; default falls back to
  `gate.toml`'s `template`; a task-local `<task>/template.md` overrides
  everything (highest priority; upserted into the herdr templates dir at
  dispatch time as `task-<name>`, so edits take effect without a reconcile).
- Agent behavior conventions (written into template instructions; two or
  three lines, the rest is common sense; paths are injected via the
  `{dir}` / `{workspace}` / `{outcome}` placeholders):
  - input files are in `{dir}` (possibly dropped from a phone); work and
    intermediates go in `{workspace}`; final artifacts go to `{outcome}`;
  - when done or stuck, end the turn — the hub detects completion through
    terminal status; never dispatch new tasks at itself; never spawn
    sub-agents;
  - heavy I/O stays inside `{workspace}` (usually local disk, no sync
    overhead); only final artifacts go to `{outcome}`.
- Terminal name = task name; the herdr record of that terminal is the
  task's execution history.
- Reserved for later (herdr-native; the spec does not implement):
  `--on <machine>` multi-machine dispatch (a task.toml `on` field passed
  through), and the `connect`/`schema` OpenRPC API (the hub may drop CLI
  subprocesses for a socket if performance ever demands it).

## 6. Change → effect matrix

| Change | Webhook / manual | Schedule (timer) |
|---|---|---|
| new task (prompt.md [+task.toml]) | dispatchable immediately (read fresh) | run reconcile once to register the timer |
| edit prompt.md | immediate | immediate |
| edit task.toml schedule/trigger | immediate (mode etc.) | reconcile needed |
| task deleted | dispatch 404 (registered timers removed by reconcile) | |
| duplicate name across roots | warned at reconcile; both disabled (dispatch 409) | |

reconcile = once at hub startup + `herdgate reconcile` / `POST /reconcile`.

## 7. Edge cases and accepted trade-offs

| Situation | Behavior | Trade-off note |
|---|---|---|
| timer fires but the hub is down | curl fails, that run is lost (journald keeps the trace) | accepted for v1; systemd `Restart=always` keeps the dead window to seconds |
| host was down for a scheduled time | `Persistent=true` re-runs once at boot | semantically right for daily/weekly granularity |
| task folder deleted by the sync drive mid-run | the agent finishes (cwd gone, it may error out naturally); no retry | known boundary, accepted |
| herdr core is down | dispatch errors and logs; the hub tries `hc server start` once, then warns | escalation to a human only if the restart fails; terminals survive via herdr's keep/OSC 7577 recovery |
| task.toml syntax error | warning + the task runs on defaults | the prompt is the intent; config is garnish |
| trigger storm (rapid re-firing) | same task ignored; different tasks parallel with no global cap (v1; personal scale, low frequency) | |

## 8. Deployment checklist

1. Build `herdgate` → `/usr/local/bin/herdgate` (cross-compile with
   `GOOS=linux GOARCH=arm64` for embedded hosts).
2. Write `gate.toml` (roots / listen / template).
3. Register a herdr template `~/.config/herdr-core/templates/<name>.md`
   (§5; `command` carries the agent CLI and model flags).
4. User unit `herdgate.service` (`Restart=always`).
5. `loginctl enable-linger <user>`.
6. Exposure (optional): any tunnel or reverse proxy, e.g.
   `tailscale serve --bg --https=8448 http://127.0.0.1:8090`.
7. First task: create the folder + prompt.md → `POST /task/<name>` to
   verify → add `[schedule]` if wanted.

## 9. v2 outlook: distributed execution (design settled)

**Principle**: the decision plane (triggers) always stays on the always-on
local host; the execution plane (paths + agent session) can be declared on
a remote machine. herdr federation (`hc machine add` + `--on`) provides
the transport; the hub only passes it through.

### task.toml addition (v2)
```
[node]
machine = "bigbox"    # default = local; declares where workspace/outcome live
```

### dispatch changes (implemented)
1. pass `--on <machine>` through to `hc run`
2. remote mkdir: `hc exec --on <machine> mkdir -p <workspace>`
   (replacing the local mkdir)
3. machine names are validated against `hc machine ls` at dispatch; an
   unknown machine is a `500` with no fallback to local. The busy check and
   the TTL sweep stay local-only until `hc ls` aggregates remote terminals
   — a double dispatch of a remote task is caught by hc's unique live
   names instead (accepted trade-off; revisit on a real deployment).

### Trigger plane unchanged
Timers (local dumb alarms), webhooks and trigger scripts all stay local.
A script still only decides whether to dispatch; `on=` points the dispatch
at a remote machine — decisions on the always-on host, execution remote,
concerns orthogonal.

### Input shipping: deliberately not built
Remote tasks solve inputs in their own environment (e.g. mounting the same
sync drive remotely); `{dir}` only carries input semantics for local tasks.
The hub never moves files.

### Prerequisite (deployment, not code)
Remote machines run herdr-core with a resident core (linger/systemd) —
native herdr capability.
