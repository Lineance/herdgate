---
name: herdgate
description: Dispatch tasks and send messages through a running herdgate hub from a shell. Use when the user asks to trigger a scheduled/agent task, check task status, or notify them through a herdgate channel.
---

# Using herdgate through its HTTP API

herdgate is a trigger hub: systemd timers, webhooks and manual calls all
converge on one dispatch endpoint. As an agent you talk to the hub's HTTP
API on loopback (default `http://127.0.0.1:8090`); the token lives in
`gate.toml` (`X-Token` header). `/send` from a loopback peer needs no token.

## Endpoints

```bash
# list tasks: name, schedule, mode, template, running state
curl -s -H "X-Token: $TOKEN" http://127.0.0.1:8090/tasks

# dispatch a task now (message is appended to the task's prompt)
curl -s -X POST -H "X-Token: $TOKEN" -H "Content-Type: application/json" \
     -d '{"message":"focus on costs today"}' \
     http://127.0.0.1:8090/task/daily-report

# send a message to the user through a channel the task registered
# (loopback needs no token; the channel must be declared in task.toml)
curl -s -X POST -H "Content-Type: application/json" \
     -d '{"channel":"telegram","text":"daily report done, 3 anomalies"}' \
     http://127.0.0.1:8090/task/daily-report/send
```

## Semantics you must respect

- `202` with `"result":"dispatched"` means a terminal was spawned for the
  task; `"result":"ignored-busy"` means it is already running — retry
  later, never force it.
- `404` means the task (or channel) is unknown; re-check `/tasks`.
- Work happens in the task's workspace; artifacts land in its outcome
  folder. Read artifacts from disk, do not expect them in the response.
- `/send` is synchronous: `200` means the channel script delivered, `502`
  with `detail` means it failed and you may retry once.
- Never dispatch a task from itself and never spawn sub-agents; the hub
  serializes per task and the ecosystem stays flat.

## Resident central agent

A task with `run.mode = "append"` and `terminal.ttl = "forever"` is a
resident agent: every dispatch continues the same session, so it can act
as a central coordinator — receiving instructions via dispatch, fanning out
`/task/<name>` calls to other tasks, and reporting back through `/send`.
