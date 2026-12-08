---
name: herdgate
description: Dispatch tasks and send notifications through a herdgate hub. Use when the user asks to trigger a task, check task status, or notify via a herdgate channel.
---

# herdgate

Trigger hub: timers, webhooks and manual calls all hit one dispatch
endpoint. Talk to the HTTP API on loopback (default
`http://127.0.0.1:8090`); the token is in `gate.toml` (`X-Token` header).
`/send` from localhost needs no token.

## API

```bash
# list tasks
curl -s -H "X-Token: $TOKEN" http://127.0.0.1:8090/tasks

# dispatch now (message is appended to the task's prompt)
curl -s -X POST -H "X-Token: $TOKEN" -H "Content-Type: application/json" \\
     -d '{"message":"focus on costs"}' \\
     http://127.0.0.1:8090/task/daily-report

# send text to the user via a channel declared in task.toml
# (localhost needs no token)
curl -s -X POST -H "Content-Type: application/json" \\
     -d '{"channel":"telegram","text":"report done, 3 anomalies"}' \\
     http://127.0.0.1:8090/task/daily-report/send
```

## Rules

- `202 "dispatched"` = spawned. `"ignored-busy"` = already running;
  retry later.
- `404` = unknown task or channel; re-check `/tasks`.
- Artifacts land in the task's outcome folder — read them from disk.
- `/send` is synchronous: `200` delivered, `502` failed (retry once).
  4 KiB text cap.
- Never dispatch a task from itself; no sub-agents.

## Resident coordinator

A task with `run.mode = "append"` + `terminal.ttl = "forever"` is a
resident session: dispatch feeds it messages, it fans out `/task/<name>`
calls and reports via `/send`.
