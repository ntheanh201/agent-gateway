# AAP conformance suite

Replayable checks for the [Agent-Application Protocol](https://github.com/) RFC,
section 20.2. This directory is deliberately outside `api/` and `web/`: the
suite is a black-box client of a running Application, not Go code.

```
conformance/aap/
  run.py          standard-library runner (Python 3, no deps)
  cases/*.json    one file per case: request/response steps or an Agent scenario
  README.md       this file
```

The gateway under test is the **Application** (`/agent/v1/*`, portal
`/api/*`), registered agents are **Agents**, and profiles/Grants belong to
**Users**.

## Quick start

```sh
# 1. create the fixtures once (see "Fixtures" below) and save them as aap-fixtures.json

# 2. run every case
python3 conformance/aap/run.py --base http://127.0.0.1:8820 \
  --fixtures aap-fixtures.json

# Agent-side rows only, no server needed
python3 conformance/aap/run.py --self-test

# one case
python3 conformance/aap/run.py --base http://127.0.0.1:8820 --fixtures … --only 13
```

Output is one line per case with the RFC section and the role the row is about:

```
PASS  20.2-01-direct-write-confirmation-required §9.4  application  …
SKIP  20.2-02-no-grant                           §8.4  application  missing fixtures: agent_key
```

Exit code 0 when nothing failed; skips are reported but do not fail the run.
`--list` prints the catalog without contacting a server.

## Options

| Option | Meaning |
|---|---|
| `--base` | Application origin, default `http://127.0.0.1:8820` |
| `--fixtures` | Fixtures JSON: keys, tool names, emails, link id |
| `--agent-key` / `--owner-agent-key` | override the two keys from the fixture file |
| `--tool-restart` / `--tool-metric` | full MCP tool names used by the write/read cases |
| `--shift-lead`, `--ops-engineer`, `--admin` | `email:password` portal logins (Dex) |
| `--only TEXT` | run cases whose id contains TEXT |
| `--self-test` | only the Agent-side scenarios against a local fake server |
| `--max-wait` | largest `Retry-After` the reference Agent will honour (65 s) |
| `--timeout` | per-request HTTP timeout |

Portal logins are done through the same Dex form flow as `seed_demo.py`.
Nothing is installed; both the runner and the agent client use only the
standard library.

## Case format

A case is one JSON object. `driver: "steps"` (default) replays HTTP requests;
`driver: "scenario"` runs a named Agent check in `run.py`.

```json
{
  "id": "20.2-01-direct-write-confirmation-required",
  "title": "A direct write with an Agent Key returns 403 confirmation-required",
  "section": "9.4",
  "role": "application",
  "requires": ["agent_key", "tool_restart"],
  "steps": [
    {
      "name": "write tool called directly",
      "as": "agent",
      "request": {
        "method": "POST",
        "path": "/agent/v1/tools/{{tool_restart}}",
        "headers": {"Act-For": "{{ops_engineer_email}}"},
        "body": {"service_id": "svc-0789", "reason": "conformance"}
      },
      "expect": {
        "status": 403,
        "content_type": "application/problem+json",
        "json": {"type": "urn:agentapp:problem:confirmation-required",
                 "proposals_url": "*"}
      }
    }
  ]
}
```

* `as`: `agent` (Bearer Agent Key), `portal:<role>` (human session),
  or `none`.
* `request` values go through `{{variable}}` substitution. Variables come from
  the CLI, the fixture file, and earlier `capture` blocks.
* `capture`: `{"name": "$.json.path"}` or
  `{"name": {"path": "$.grants", "where": {"agent_id": "{{agent_id}}"}, "field": "id"}}`
  (first matching item). Negative list indexes work (`$.events[-1].id`).
* `capture_headers`: `{"name": "Retry-After"}`.
* `expect.status`: int or list; `expect.content_type`; `expect.headers`
  (`"*"` = any non-empty); `expect.json` is a recursive subset (`"*"` = any
  non-empty); `expect.json_not`, `expect.body_contains`,
  `expect.body_not_contains`.
* `repeat`: `{"times": 400, "until_status": 429}` (the last response is
  checked; requests may be slow because the rate limit is real).
* `cooldown`: seconds to wait after a passing case (used after the 429 burst).
* `requires`: fixture tokens. A case whose tokens are not configured is
  reported `SKIP`, never silently omitted.
* `notes`: why a case is shaped the way it is.

## Coverage: the 13 rows of §20.2

| §20.2 row | Case | Role |
|---|---|---|
| direct write → `403 confirmation-required` (§9.4) | `20.2-01` | Application |
| no Grant → `403 no-grant` + `portal_url` (§8.4) | `20.2-02` | Application |
| revoked Grant fails next request and sends `grant.revoked` (§7.4) | `20.2-03` | Application |
| Proposal approved once, second approval fails (§10.2.1) | `20.2-04` | Application |
| approval with an Agent Key is rejected (§10.3.2) | `20.2-05` | Application |
| `effect` from the stored request, not Agent text (§10.1.4) | `20.2-06` | Application |
| resume with `Last-Event-ID` in order (§11.4.3) | `20.2-07` | Application (Agent side: `AAPAgent.open_stream`) |
| resume from an older id sends `stream.gap` (§11.4.4) | `20.2-08` | Application |
| missed ack stays in catch-up (§11.5.2) | `20.2-09` | Application |
| Agent drops a duplicate event (§11.5.4) | `20.2-10` | **Agent** |
| 2×`ping_interval` silence reconnects (§11.4.2) | `20.2-11` | **Agent** |
| same `Idempotency-Key` runs once (§13.2) | `20.2-12` | Application |
| `429` + `Retry-After` (§15.2, §15.3) | `20.2-13` (header, Application) and `20.2-13b` (wait, **Agent**) | both |

Extra cases the task asked for:

| Check | Case | Section |
|---|---|---|
| discovery document has every MUST member | `extra-discovery-members` | §5.2 |
| OpenAPI 3.1 with `x-risk` on every operation | `extra-openapi-31-x-risk` | §9.1, §12.1 |
| problem+json on errors | `extra-problem-json-errors` | §14.1 |
| `Act-For` for another user on an owner agent → 403 | `extra-act-for-owner-agent` | §6.7 |
| link code works once, then `external:` resolves | `extra-link-code-single-use` | §7.7.4 |
| a chat link works only for the Agent that redeemed it | `extra-link-scoped-to-agent` | §7.7.2 |
| users agent without `Act-For` → `400 act-for-required` | `extra-act-for-required` | §8.3 |

### Application rows vs Agent rows

The suite has two halves:

* **Application rows** (`role: application`) are black-box HTTP replays. They
  fail when the gateway violates the RFC.
* **Agent rows** (`role: agent`) exercise the reference `AAPAgent` in
  `run.py`: SSE parsing, `Last-Event-ID`, dedupe by event id, ack,
  exponential backoff with jitter, and honouring `Retry-After`. The dedupe,
  reconnect and Retry-After checks run against a local fake SSE/HTTP server so
  they do not depend on the Application and can time-compress the 15 s ping
  (`--self-test`). `20.2-07` and `20.2-09` use the same agent class against the
  real stream.

## Fixtures

The cases expect a deployment seeded with (your own seeding script creates them):

* agent `ops-shift-assistant`, owner `ops.engineer`, audience `users`, max risk
  `destructive`, Ops tools, approved by `admin`;
* a Grant for `shift.lead` (`read`) and one for `ops.engineer` (up to
  `destructive`);
* a chat link `external:telegram:880123456` for `shift.lead`;
* an owner-audience agent `metrics-reporter-aap` for the §6.7 case;
* a second users agent `link-probe-aap` with its own Grant from `shift.lead`,
  used to prove a chat link belongs to one Agent;
* `aap-fixtures.json` with the keys (shown once), ids, tool names and emails.

The runner reads that file with `--fixtures`. Some cases mutate fixtures and
restore them (the revoked Grant is recreated; Proposals are rejected at the
end). The 429 case deliberately exhausts the per-Agent rate limit and then
waits out the window (`cooldown`).

## Known limits

* Row 11.4.4 uses `Last-Event-ID: 0` as "older than the log". A server that
  treats `0` as "start from the beginning" fails the case; that is a real
  deviation from §11.4.4.
* The 429 case needs `rate_per_minute` to be low enough for 400 calls to trip
  it; with the default 60/min it does.
* `Retry-After` in HTTP-date form is not parsed; only delta-seconds are.
* SSE reconnect timing is checked with a compressed ping interval locally; the
  real Application's keepalive is observed indirectly by the live scenarios.
