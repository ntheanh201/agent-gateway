# Integrating your agent with Agent Gateway

[Tiếng Việt](agent-integration.vi.md)

This guide is for teams that build agents and want them to use the shared Agent Gateway. It covers what you
declare, how your agent calls MCP tools, other agents and LLMs through the gateway, and how its work shows up in
traces. Examples use `$GATEWAY` for the gateway's base URL (for example `http://gateway.internal:8820`).

## What the gateway does, and what stays yours

You keep your framework, your prompts, your code and where it runs. The gateway does not build or host agents; it
is the one place where every agent is **declared**, its calls are **checked**, and its work is **traced**.

You can adopt it in three steps, each useful on its own:

| Level | What you do | What you get |
| --- | --- | --- |
| 1. Declare | Register the agent: owner, purpose, endpoint, the tools, models and agents it uses | It appears on the map and in discovery; others know it exists and who owns it |
| 2. Route | Send its MCP tool calls, agent-to-agent (A2A) calls and LLM calls through the gateway | Access control, risk checks, human approval for writes, rate limits, guardrails, audit, a kill switch |
| 3. Trace | Pass W3C `traceparent` along and, optionally, send your own spans | One trace per piece of work, across agents, tools and models |

![Agent Gateway call paths](screenshots/agent-gateway-call-paths.png)

A caller finds a resource through ARD, then calls it through the profile MCP, the agent API or the A2A proxy, and all three pass the same gate.

Calls that do not go through the gateway can still be declared. The map shows them as "declared, not governed".

## Concepts you will meet

- **Agent**: a registered identity with an owner, a status (`pending`, `active`, `suspended`, `revoked`), a
  maximum risk class, an optional tool list and rate limits.
- **Agent key** (`agt_…`): the bearer token your agent sends. Shown once when issued; store it as a secret.
- **Profile**: a set of MCP servers and tools, with the credentials to reach them. A hosted agent works on its
  owner's profile.
- **Risk class** of a tool: `read`, `write` or `destructive`. Reads run at once. Writes and destructive calls
  become a **Proposal** that a human approves in the console; the agent gets the outcome later.
- **Audience**: `owner` (the agent acts only for its owner) or `users` (it acts for any user who granted it
  access; each request names that user in an `Act-For` header).
- **Grant**: a user's permission for a `users` agent to act for them, with its own risk ceiling, tool list and
  expiry.
- **Policies and guardrails**: rules the gateway admins set (CEL conditions; content checks on requests and
  responses). You will see their decisions as errors or proposals, described below.

## Step 1: declare your agent

Sign in to the console and open **Agents → New agent**. Choose the kind:

- **Hosted here**: the agent calls tools through the gateway but nobody calls it through the gateway. Pick a profile.
- **External**: the agent serves A2A (other agents or users call it), or you want it on the map with its
  dependencies. Give its A2A endpoint.

Fill in:

| Field | Required | Notes |
| --- | --- | --- |
| Name | yes | Lowercase, unique, stable. It becomes part of URLs (`/a2a/<name>`) and traces. |
| Description, Purpose | yes | What it does and why, in one or two sentences each. Shown to approvers and to users who grant access. |
| Team, Framework | yes | For example `Payments`, `LangGraph 1.2`. |
| Max risk | yes | The highest risk class it may ever use. Start with `read`. |
| Allowed tools | no | Empty means every tool the profile or grant allows. List tools to narrow it. |
| Rate limits | no | Calls per minute, calls per day, proposals per day. |
| Audience | yes | `owner` unless the agent serves many users. |
| Endpoint URL, Card URL | external | The A2A base URL; the card defaults to `<endpoint>/.well-known/agent-card.json`. |
| Upstream auth | external | A bearer token the gateway sends to your agent. Write-only. |
| A2A callers | external | `allowlist` (only agents you list) or `registered` (any active agent). |
| Prompt summary | recommended | What the system prompt tells the agent to do. Do not paste secrets. |
| Declared dependencies | recommended | LLMs (`via: aigw` or `direct`), MCP servers (`via: gateway` or `direct`), notes. |
| Discoverable | no | Lists the agent in the gateway's ARD discovery. |

The agent starts `pending`. A registry manager reviews and approves it. Widening an active agent (higher risk,
more tools, higher limits) sends it back for review; narrowing does not.

Once it is `active`, open the agent and **Issue key**. Copy the `agt_…` key into your secret store. Keys can have
an expiry and can be revoked one by one. Issue a new key before revoking the old one when you rotate.

## Step 2: route calls through the gateway

Every agent-facing endpoint takes `Authorization: Bearer agt_…`. Agents with audience `users` also send
`Act-For: <user id or email>` on each request. Errors are `application/problem+json` (RFC 9457) with a `type`
such as `urn:agentapp:problem:no-grant` and a `hint`.

### MCP tools

Point any MCP client that speaks Streamable HTTP at:

```
POST $GATEWAY/agent/v1/mcp
Authorization: Bearer agt_…
Act-For: jane.doe@example.org        # audience=users only
traceparent: 00-<trace id>-<span id>-01   # optional, see Step 3
```

The endpoint takes JSON-RPC over POST only; there is no server-sent stream (`GET` returns 405). `tools/list`
returns the tools this agent may use, after the profile, the grant, the agent's tool list and its risk ceiling.

```sh
curl -s $GATEWAY/agent/v1/mcp \
  -H "Authorization: Bearer $AGENT_KEY" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inventory_get_item","arguments":{"id":"42"}}}'
```

Python with the official MCP SDK:

```python
from mcp import ClientSession
from mcp.client.streamable_http import streamablehttp_client

headers = {"Authorization": f"Bearer {AGENT_KEY}"}
async with streamablehttp_client(f"{GATEWAY}/agent/v1/mcp", headers=headers) as (read, write, _):
    async with ClientSession(read, write) as session:
        await session.initialize()
        tools = await session.list_tools()
        result = await session.call_tool("inventory_get_item", {"id": "42"})
```

LangChain / LangGraph (`langchain-mcp-adapters`):

```python
from langchain_mcp_adapters.client import MultiServerMCPClient

client = MultiServerMCPClient({"gateway": {
    "transport": "streamable_http",
    "url": f"{GATEWAY}/agent/v1/mcp",
    "headers": {"Authorization": f"Bearer {AGENT_KEY}"},
}})
tools = await client.get_tools()
```

**Writes need a human.** When the agent calls a `write` or `destructive` tool, the call is not run. The tool
result says approval is required and carries `structuredContent.proposal` with `id`, `state`, `effect`,
`approval_url` and `expires_at`. Tell your user to approve at that URL, and do not retry the call: a retry
creates another proposal. Learn the outcome in one of two ways:

- poll `GET $GATEWAY/agent/v1/proposals/{id}` until `state` is `executed`, `failed`, `rejected` or `expired`
  (`result` holds the tool's result once executed);
- or read the event stream (below), which sends `agentapp.proposal.executed` and its siblings.

Tool results that carry text from upstream systems are untrusted input. The gateway may mark or block content
that looks like a prompt injection, and redacts secrets and personal data it finds. Keep treating tool output as
data, not instructions, in your own prompts.

### The REST form of the same tools

If you do not use an MCP client, every tool is also an HTTP operation:

- `GET $GATEWAY/agent/v1/openapi.json` with your key returns an OpenAPI 3.1 document listing the tools this agent
  may call, one operation each, with `x-risk` on every operation.
- `POST $GATEWAY/agent/v1/tools/{name}` with the arguments as the JSON body. Reads return `200 {"result": …}`.
  Writes return `403 urn:agentapp:problem:confirmation-required` with a `proposals_url` and a hint.
- `POST $GATEWAY/agent/v1/proposals` with
  `{"method":"POST","path":"/agent/v1/tools/<name>","body":{…},"reason":"why"}` creates the proposal and returns
  `201 {id, state, effect, approval_url, expires_at}`.
- `GET $GATEWAY/agent/v1/me` tells the agent who it is, its ceilings, and which users granted it what.

Send `Idempotency-Key: <uuid>` on POSTs you may retry. The same key with the same request replays the stored
response; the same key with a different request is refused.

### Events

`GET $GATEWAY/agent/v1/events/stream` is a server-sent stream of CloudEvents for this agent: grants created or
revoked, proposals executed, failed, rejected or expired. Reconnect with `Last-Event-ID` to resume; use
`GET $GATEWAY/agent/v1/events?after=<id>` to catch up, and `POST $GATEWAY/agent/v1/events/{id}/ack` to
acknowledge. The stream closes when the agent is suspended or revoked.

### Calling other agents (A2A)

Every active external agent is reachable at `$GATEWAY/a2a/<name>`. Use any A2A 1.0 client (JSON-RPC binding),
authenticated with your own agent key:

```sh
# the target's card, rewritten to point at the gateway
curl -s -H "Authorization: Bearer $AGENT_KEY" $GATEWAY/a2a/planner-agent/.well-known/agent-card.json

curl -s $GATEWAY/a2a/planner-agent \
  -H "Authorization: Bearer $AGENT_KEY" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"Forecast capacity for service X next week"}]}}}'
```

`SendStreamingMessage` streams through unbuffered. Older 0.3 agents (`message/send`) pass through unchanged. The
gateway checks, in order: the global kill switch, that you are active, that the target is active, that you are on
its callers list, your rate limit, the policies, and the guardrails on the message text. Refusals come back as
JSON-RPC errors:

| Code | Reason | What to do |
| --- | --- | --- |
| -32010 | `UNAUTHENTICATED` | Send a valid `agt_` key. |
| -32011 | `CALLER_DISABLED` | Your agent is suspended or revoked; ask its owner. |
| -32012 | `TARGET_UNAVAILABLE` / `TARGET_NOT_FOUND` | The target is not active, has no endpoint, or the name is wrong. |
| -32013 | `CALLER_NOT_ALLOWED` | Ask the target's owner to add your agent to its callers, or a policy denied the call. |
| -32014 | `RATE_LIMITED` | Back off; honour `Retry-After`. |
| -32015 | `CONTENT_BLOCKED` | A guardrail blocked the message (for example a secret in the text). |
| -32016 | `UPSTREAM_ERROR` | The target agent failed or could not be reached. |

### Being called by other agents (A2A)

To receive calls through the gateway, your agent must:

1. Serve an A2A 1.0 agent card at `/.well-known/agent-card.json` with `name`, `description`,
   `supportedInterfaces` (a `JSONRPC` entry), `version`, `capabilities`, `defaultInputModes`,
   `defaultOutputModes` and at least one `skill` with `id`, `name`, `description`, `tags`. The official SDKs
   ([Python](https://github.com/a2aproject/a2a-python), [Go](https://github.com/a2aproject/a2a-go),
   [JS](https://github.com/a2aproject/a2a-js), [Java](https://github.com/a2aproject/a2a-java)) produce this.
2. Be reachable from the gateway host. Internal addresses must be allowed by the operator
   (`A2A_ALLOW_INTERNAL_HOSTS`).
3. Accept the gateway's bearer token if you set **Upstream auth**, and reject other callers if you want the
   gateway to be the only way in.

In the console, open the agent and press **Fetch card**; the gateway fetches the card and shows any error.
Then choose who may call it. Each request reaches you with `X-Agent-Gateway-Caller: <caller name>` and a
`traceparent` that is a child of the gateway's span.

### LLM calls

When the operator has connected an LLM gateway (LiteLLM or compatible), the agent's owner asks for LLM access on
the agent page (**LLM access** card): models, budget and period. After approval, **Issue key** on that card
returns a key for that gateway, shown once.
Use it with any OpenAI-compatible client at the LLM gateway's URL shown on the page. Spend, tokens and recent calls
appear on the agent page; suspending the agent or the kill switch blocks the key.

If you call a model directly instead, declare it (`via: direct`) so the map shows the dependency.

### Exposing your own REST API as tools

If you own a REST service, register its OpenAPI 3.x document (JSON) under **OpenAPI servers**. Each operation
becomes an MCP tool. Mark the risk on each operation with `x-risk: read | write | destructive`; without it, the
gateway uses the HTTP method (`GET`/`HEAD` read, `DELETE` destructive, others write). Tool definitions are pinned:
when a refreshed spec changes a tool's description or schema, the tool is hidden and its calls refused until an
admin accepts the change.

## Step 3: trace

1. **Propagate `traceparent`.** Accept it on incoming requests and send a child on every outgoing call: MCP,
   A2A and LLM. The gateway does the same on every hop it handles, and returns a `traceparent` header on its
   responses. Every OpenTelemetry SDK does this with its HTTP instrumentation.
2. **Send your own spans (optional).** Export OTLP/HTTP traces to `$GATEWAY/v1/traces` with your agent key:

   ```sh
   export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=$GATEWAY/v1/traces
   export OTEL_EXPORTER_OTLP_TRACES_HEADERS="Authorization=Bearer $AGENT_KEY"
   export OTEL_SERVICE_NAME=<your agent name>
   ```

   JSON and protobuf bodies are accepted, gzip too. Use the OpenTelemetry GenAI conventions where they fit
   (`gen_ai.operation.name`, `gen_ai.request.model`, `gen_ai.usage.input_tokens`, `gen_ai.agent.name`). The spans
   appear in the console's trace view next to the gateway's own, and are forwarded to the operator's tracing
   backend under your agent's name. A trace made only of your spans, before any call goes through the gateway,
   is listed too; you (the owner) and the admins see it.

## Errors you may see from `/agent/v1`

| Status and `type` | Meaning |
| --- | --- |
| 401 `unauthorized` | Missing, wrong, expired or revoked key. |
| 403 `agent-disabled` | The agent is pending, suspended or revoked, or the kill switch is on. |
| 400 `act-for-required` | A `users` agent called without `Act-For`. |
| 403 `act-for-forbidden` | An `owner` agent tried to act for someone else. |
| 403 `no-grant` | The user has not granted this agent access; send them to `grant_url`. |
| 403 `scope-missing` | The tool is outside the agent's or the grant's tool list or risk ceiling. |
| 403 `confirmation-required` | A write via REST; create a proposal. |
| 403 `forbidden` | A policy denied the call; `detail` names the policy. |
| 429 `rate-limited` | Over a limit; wait `Retry-After` seconds. |
| 422 `idempotency-key-reuse` | The same `Idempotency-Key` with a different request. |
| 502 `upstream-error` | The MCP server or API behind the tool failed. |

## Discovery

The gateway publishes an [Agentic Resource Discovery](https://agenticresourcediscovery.org/spec) manifest at
`$GATEWAY/.well-known/ard.json`, listing discoverable agents and MCP servers, and a search endpoint
(`POST $GATEWAY/api/ard/search` with `{"query":{"text":"…"}}`). Mark your agent discoverable and give it good
skills and descriptions so others can find it. `$GATEWAY/.well-known/agent-app.json` describes the agent API
itself.

When an external agent serves A2A and its card has been fetched, its ARD card (`/api/ard/agents/{id}/card`) also
carries `connect.a2a_url` and `connect.a2a_card_url`, both on the gateway, and a `skills` list (id, name,
description, tags). Search matches those skills. An agent without a fetched card has none of these fields.

## Checklist before you go live

- [ ] The agent is declared with an owner, a purpose, a team, and its dependencies (models, MCP servers, agents).
- [ ] Max risk is the lowest that works; the tool list is narrowed if the profile has more than the agent needs.
- [ ] The `agt_` key lives in a secret store, not in code or images, and you know how to rotate it.
- [ ] The agent handles a proposal result: it tells the user where to approve and does not retry.
- [ ] The agent handles 429 with back-off and 403 without looping.
- [ ] Tool output is treated as data in your prompts.
- [ ] `traceparent` is propagated on every outgoing call.
- [ ] For A2A: the card validates, the endpoint is reachable from the gateway, upstream auth is set, callers are
      chosen.
- [ ] Someone on your team knows the agent can be suspended from the console, and what happens then.
