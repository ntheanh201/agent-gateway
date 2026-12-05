# Tích hợp agent của bạn với Agent Gateway

[English](agent-integration.md)

Tài liệu này dành cho các đội tự xây agent và muốn đưa agent vào Agent Gateway dùng chung. Nội dung gồm: khai báo
những gì, agent gọi MCP tool, gọi agent khác và gọi LLM qua gateway ra sao, và công việc của agent hiện lên trace
thế nào. Ví dụ dùng `$GATEWAY` cho địa chỉ gốc của gateway (ví dụ `http://gateway.internal:8820`).

## Gateway làm gì, phần nào vẫn là của đội bạn

Đội bạn giữ framework, prompt, code và nơi chạy agent. Gateway không xây hay host agent. Nó là chỗ duy nhất nơi
mọi agent được **khai báo**, mọi lời gọi được **kiểm soát**, và công việc được **trace**.

Có thể áp dụng theo ba mức, mức nào cũng dùng được ngay:

| Mức | Đội bạn làm | Đội bạn nhận được |
| --- | --- | --- |
| 1. Khai báo | Đăng ký agent: owner, mục đích, endpoint, các tool, model và agent nó dùng | Agent hiện trên bản đồ và trong discovery; người khác biết agent tồn tại và ai chịu trách nhiệm |
| 2. Đi qua gateway | Cho lời gọi MCP tool, lời gọi agent với agent (A2A) và lời gọi LLM đi qua gateway | Phân quyền, chặn theo mức rủi ro, người duyệt cho thao tác ghi, rate limit, guardrail, audit, kill switch |
| 3. Trace | Truyền tiếp `traceparent` theo chuẩn W3C, và nếu muốn thì gửi span của mình | Mỗi việc là một trace xuyên qua agent, tool và model |

![Các đường gọi của Agent Gateway](screenshots/agent-gateway-call-paths.png)

Bên gọi tìm tài nguyên qua ARD, rồi gọi qua profile MCP, agent API hoặc A2A proxy, và cả ba đều đi qua cùng một gate.

Lời gọi không đi qua gateway vẫn khai báo được. Trên bản đồ chúng hiện là "declared, not governed".

## Các khái niệm sẽ gặp

- **Agent**: một danh tính đã đăng ký, có owner, trạng thái (`pending`, `active`, `suspended`, `revoked`), mức
  rủi ro tối đa, danh sách tool (không bắt buộc) và rate limit.
- **Agent key** (`agt_…`): bearer token agent gửi kèm mỗi request. Chỉ hiện một lần khi cấp; cất vào kho secret.
- **Profile**: tập MCP server và tool, kèm credential để gọi chúng. Agent loại hosted dùng profile của owner.
- **Mức rủi ro** của tool: `read`, `write` hoặc `destructive`. Lệnh đọc chạy ngay. Lệnh ghi và lệnh phá huỷ
  thành một **Proposal** chờ người duyệt trên console; agent nhận kết quả sau.
- **Audience**: `owner` (agent chỉ làm thay owner) hoặc `users` (agent làm thay bất kỳ người dùng nào đã cấp
  quyền; mỗi request ghi rõ người đó trong header `Act-For`).
- **Grant**: quyền một người dùng cấp cho agent loại `users` để làm thay mình, có trần rủi ro, danh sách tool và
  hạn dùng riêng.
- **Policy và guardrail**: luật do admin gateway đặt (điều kiện CEL; kiểm tra nội dung request và response). Đội
  bạn thấy quyết định của chúng dưới dạng lỗi hoặc proposal, mô tả ở dưới.

## Bước 1: khai báo agent

Đăng nhập console, mở **Agents → New agent**. Chọn loại:

- **Hosted here**: agent gọi tool qua gateway nhưng không ai gọi agent qua gateway. Chọn một profile.
- **External**: agent phục vụ A2A (agent khác hoặc người dùng gọi tới nó), hoặc đội bạn muốn agent hiện trên bản
  đồ cùng các phụ thuộc. Điền A2A endpoint.

Các trường cần điền:

| Trường | Bắt buộc | Ghi chú |
| --- | --- | --- |
| Name | có | Chữ thường, duy nhất, không đổi về sau. Tên nằm trong URL (`/a2a/<name>`) và trace. |
| Description, Purpose | có | Agent làm gì và để làm gì, mỗi ý một hai câu. Người duyệt và người cấp quyền đọc phần này. |
| Team, Framework | có | Ví dụ `Payments`, `LangGraph 1.2`. |
| Max risk | có | Mức rủi ro cao nhất agent được dùng. Bắt đầu từ `read`. |
| Allowed tools | không | Để trống là mọi tool profile hoặc grant cho phép. Liệt kê ra để thu hẹp. |
| Rate limit | không | Số lời gọi mỗi phút, mỗi ngày, số proposal mỗi ngày. |
| Audience | có | `owner`, trừ khi agent phục vụ nhiều người dùng. |
| Endpoint URL, Card URL | external | Địa chỉ gốc A2A; card mặc định ở `<endpoint>/.well-known/agent-card.json`. |
| Upstream auth | external | Bearer token gateway gửi tới agent của bạn. Chỉ ghi, không đọc lại được. |
| A2A callers | external | `allowlist` (chỉ những agent bạn liệt kê) hoặc `registered` (mọi agent đang active). |
| Prompt summary | nên có | Tóm tắt system prompt yêu cầu agent làm gì. Không dán secret. |
| Declared dependencies | nên có | LLM (`via: aigw` hoặc `direct`), MCP server (`via: gateway` hoặc `direct`), ghi chú. |
| Discoverable | không | Đưa agent vào ARD discovery của gateway. |

Agent bắt đầu ở trạng thái `pending`. Người quản lý registry xem và duyệt. Khi mở rộng một agent đang active
(tăng mức rủi ro, thêm tool, nâng limit) thì agent quay lại chờ duyệt; thu hẹp thì không.

Khi agent đã `active`, mở agent và bấm **Issue key**. Chép key `agt_…` vào kho secret. Key có thể đặt hạn và thu
hồi từng cái. Khi xoay key, cấp key mới trước rồi mới thu hồi key cũ.

## Bước 2: cho lời gọi đi qua gateway

Mọi endpoint dành cho agent nhận `Authorization: Bearer agt_…`. Agent có audience `users` gửi thêm
`Act-For: <user id hoặc email>` ở mỗi request. Lỗi trả về dạng `application/problem+json` (RFC 9457), có `type`
như `urn:agentapp:problem:no-grant` và một `hint`.

### MCP tool

Trỏ bất kỳ MCP client nào hỗ trợ Streamable HTTP tới:

```
POST $GATEWAY/agent/v1/mcp
Authorization: Bearer agt_…
Act-For: jane.doe@example.org        # chỉ khi audience=users
traceparent: 00-<trace id>-<span id>-01   # không bắt buộc, xem Bước 3
```

Endpoint chỉ nhận JSON-RPC qua POST, không có luồng server-sent (`GET` trả 405). `tools/list` trả về các tool
agent được dùng, sau khi đã áp profile, grant, danh sách tool của agent và trần rủi ro.

```sh
curl -s $GATEWAY/agent/v1/mcp \
  -H "Authorization: Bearer $AGENT_KEY" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"inventory_get_item","arguments":{"id":"42"}}}'
```

Python với MCP SDK chính thức:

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

**Thao tác ghi cần người duyệt.** Khi agent gọi tool `write` hoặc `destructive`, lời gọi chưa chạy. Kết quả tool
báo cần duyệt và kèm `structuredContent.proposal` gồm `id`, `state`, `effect`, `approval_url`, `expires_at`. Agent
nên báo người dùng vào URL đó để duyệt, và không gọi lại: gọi lại sẽ tạo thêm một proposal nữa. Lấy kết quả bằng
một trong hai cách:

- gọi `GET $GATEWAY/agent/v1/proposals/{id}` cho tới khi `state` là `executed`, `failed`, `rejected` hoặc
  `expired` (khi đã chạy, `result` chứa kết quả của tool);
- hoặc đọc luồng sự kiện (ở dưới), nơi gateway gửi `agentapp.proposal.executed` và các sự kiện cùng loại.

Kết quả tool mang chữ từ hệ thống phía sau là đầu vào không tin cậy. Gateway có thể đánh dấu hoặc chặn nội dung
trông giống prompt injection, và che secret, dữ liệu cá nhân nó tìm thấy. Trong prompt của mình, vẫn coi kết quả
tool là dữ liệu, không phải chỉ thị.

### Cùng các tool đó ở dạng REST

Nếu không dùng MCP client, mỗi tool cũng là một thao tác HTTP:

- `GET $GATEWAY/agent/v1/openapi.json` kèm key trả về tài liệu OpenAPI 3.1 liệt kê các tool agent được gọi, mỗi
  tool một operation, có `x-risk` trên từng operation.
- `POST $GATEWAY/agent/v1/tools/{name}` với tham số là body JSON. Lệnh đọc trả `200 {"result": …}`. Lệnh ghi trả
  `403 urn:agentapp:problem:confirmation-required` kèm `proposals_url` và gợi ý.
- `POST $GATEWAY/agent/v1/proposals` với
  `{"method":"POST","path":"/agent/v1/tools/<name>","body":{…},"reason":"lý do"}` tạo proposal và trả
  `201 {id, state, effect, approval_url, expires_at}`.
- `GET $GATEWAY/agent/v1/me` cho agent biết nó là ai, trần quyền của nó, và người dùng nào đã cấp gì.

Gửi `Idempotency-Key: <uuid>` với các POST có thể gửi lại. Cùng key, cùng request thì gateway trả lại response đã
lưu; cùng key mà request khác thì bị từ chối.

### Sự kiện

`GET $GATEWAY/agent/v1/events/stream` là luồng server-sent các CloudEvent của agent: grant được tạo hoặc thu hồi,
proposal đã chạy, lỗi, bị từ chối hoặc hết hạn. Kết nối lại với `Last-Event-ID` để đọc tiếp; dùng
`GET $GATEWAY/agent/v1/events?after=<id>` để đọc bù, và `POST $GATEWAY/agent/v1/events/{id}/ack` để xác nhận. Luồng
đóng khi agent bị suspend hoặc revoke.

### Gọi agent khác (A2A)

Mọi agent external đang active đều gọi được tại `$GATEWAY/a2a/<name>`. Dùng bất kỳ A2A 1.0 client nào (binding
JSON-RPC), xác thực bằng key của chính agent mình:

```sh
# card của agent đích, đã được viết lại để trỏ về gateway
curl -s -H "Authorization: Bearer $AGENT_KEY" $GATEWAY/a2a/planner-agent/.well-known/agent-card.json

curl -s $GATEWAY/a2a/planner-agent \
  -H "Authorization: Bearer $AGENT_KEY" -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"Dự báo capacity cho service X tuần tới"}]}}}'
```

`SendStreamingMessage` được stream thẳng, không đệm. Agent đời cũ 0.3 (`message/send`) đi qua nguyên vẹn. Gateway
kiểm tra lần lượt: kill switch chung, agent gọi đang active, agent đích đang active, agent gọi có trong danh sách
được gọi, rate limit, policy, rồi guardrail trên phần chữ của message. Khi từ chối, gateway trả lỗi JSON-RPC:

| Mã | Lý do | Cần làm |
| --- | --- | --- |
| -32010 | `UNAUTHENTICATED` | Gửi key `agt_` hợp lệ. |
| -32011 | `CALLER_DISABLED` | Agent của bạn đang bị suspend hoặc revoke; hỏi owner. |
| -32012 | `TARGET_UNAVAILABLE` / `TARGET_NOT_FOUND` | Agent đích chưa active, chưa có endpoint, hoặc sai tên. |
| -32013 | `CALLER_NOT_ALLOWED` | Nhờ owner agent đích thêm agent của bạn vào danh sách được gọi, hoặc một policy đã chặn. |
| -32014 | `RATE_LIMITED` | Chờ rồi gọi lại; theo `Retry-After`. |
| -32015 | `CONTENT_BLOCKED` | Guardrail chặn message (ví dụ có secret trong nội dung). |
| -32016 | `UPSTREAM_ERROR` | Agent đích lỗi hoặc không kết nối được. |

### Cho agent khác gọi tới (A2A)

Để nhận lời gọi qua gateway, agent của bạn cần:

1. Phục vụ agent card A2A 1.0 tại `/.well-known/agent-card.json` với `name`, `description`,
   `supportedInterfaces` (một mục `JSONRPC`), `version`, `capabilities`, `defaultInputModes`,
   `defaultOutputModes` và ít nhất một `skill` có `id`, `name`, `description`, `tags`. SDK chính thức
   ([Python](https://github.com/a2aproject/a2a-python), [Go](https://github.com/a2aproject/a2a-go),
   [JS](https://github.com/a2aproject/a2a-js), [Java](https://github.com/a2aproject/a2a-java)) sinh sẵn card này.
2. Gateway truy cập được tới agent. Địa chỉ nội bộ phải được người vận hành cho phép
   (`A2A_ALLOW_INTERNAL_HOSTS`).
3. Nhận bearer token của gateway nếu bạn đã đặt **Upstream auth**, và từ chối nơi gọi khác nếu muốn gateway là
   lối vào duy nhất.

Trên console, mở agent và bấm **Fetch card**; gateway lấy card và báo lỗi nếu có. Sau đó chọn ai được gọi agent.
Mỗi request tới agent của bạn mang `X-Agent-Gateway-Caller: <tên agent gọi>` và một `traceparent` là con của span
của gateway.

### Gọi LLM

Khi người vận hành đã nối một LLM gateway (LiteLLM hoặc tương thích), owner của agent xin quyền LLM trên trang agent
(thẻ **LLM access**): model, ngân sách và chu kỳ. Sau khi được duyệt, bấm **Issue key** trên thẻ đó để nhận key cho
LLM gateway, chỉ hiện một lần. Dùng key với bất kỳ client tương thích OpenAI nào, tại địa chỉ LLM gateway ghi trên
trang. Chi phí, token và các lời gọi gần đây hiện trên trang agent; suspend agent hoặc bật kill switch sẽ khoá key.

Nếu agent gọi model trực tiếp, hãy khai báo (`via: direct`) để bản đồ thể hiện phụ thuộc đó.

### Đưa REST API của đội bạn thành tool

Nếu đội bạn có một REST service, đăng ký tài liệu OpenAPI 3.x (JSON) ở mục **OpenAPI servers**. Mỗi operation thành
một MCP tool. Ghi mức rủi ro trên từng operation bằng `x-risk: read | write | destructive`; nếu không có, gateway
dựa vào HTTP method (`GET`/`HEAD` là read, `DELETE` là destructive, còn lại là write). Định nghĩa tool được ghim:
khi spec làm mới thay đổi mô tả hay schema của một tool, tool đó bị ẩn và lời gọi bị từ chối cho tới khi admin chấp
nhận thay đổi.

## Bước 3: trace

1. **Truyền tiếp `traceparent`.** Nhận header này ở request đến và gửi một span con ở mọi lời gọi ra: MCP, A2A và
   LLM. Gateway cũng làm vậy ở mọi chặng nó xử lý, và trả header `traceparent` trong response. SDK OpenTelemetry
   nào cũng làm việc này qua phần instrumentation HTTP.
2. **Gửi span của mình (không bắt buộc).** Export trace OTLP/HTTP tới `$GATEWAY/v1/traces` bằng agent key:

   ```sh
   export OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=$GATEWAY/v1/traces
   export OTEL_EXPORTER_OTLP_TRACES_HEADERS="Authorization=Bearer $AGENT_KEY"
   export OTEL_SERVICE_NAME=<tên agent>
   ```

   Nhận cả body JSON lẫn protobuf, có nén gzip cũng được. Dùng quy ước GenAI của OpenTelemetry khi phù hợp
   (`gen_ai.operation.name`, `gen_ai.request.model`, `gen_ai.usage.input_tokens`, `gen_ai.agent.name`). Span hiện
   trong màn trace của console cạnh span của gateway, và được chuyển tiếp tới hệ thống tracing của người vận hành
   dưới tên agent của bạn. Trace chỉ gồm span của bạn, khi chưa có lời gọi nào đi qua gateway, cũng hiện trong
   danh sách; owner và admin thấy được.

## Các lỗi có thể gặp ở `/agent/v1`

| Status và `type` | Ý nghĩa |
| --- | --- |
| 401 `unauthorized` | Thiếu key, sai key, key hết hạn hoặc đã thu hồi. |
| 403 `agent-disabled` | Agent đang pending, suspended hoặc revoked, hoặc kill switch đang bật. |
| 400 `act-for-required` | Agent loại `users` gọi mà thiếu `Act-For`. |
| 403 `act-for-forbidden` | Agent loại `owner` định làm thay người khác. |
| 403 `no-grant` | Người dùng chưa cấp quyền cho agent; gửi họ tới `grant_url`. |
| 403 `scope-missing` | Tool nằm ngoài danh sách tool hoặc trần rủi ro của agent hay của grant. |
| 403 `confirmation-required` | Lệnh ghi qua REST; hãy tạo proposal. |
| 403 `forbidden` | Một policy đã chặn lời gọi; `detail` ghi tên policy. |
| 429 `rate-limited` | Vượt limit; chờ `Retry-After` giây. |
| 422 `idempotency-key-reuse` | Cùng `Idempotency-Key` nhưng request khác. |
| 502 `upstream-error` | MCP server hoặc API phía sau tool bị lỗi. |

## Discovery

Gateway công bố manifest [Agentic Resource Discovery](https://agenticresourcediscovery.org/spec) tại
`$GATEWAY/.well-known/ard.json`, liệt kê các agent và MCP server bật discoverable, cùng endpoint tìm kiếm
(`POST $GATEWAY/api/ard/search` với `{"query":{"text":"…"}}`). Bật discoverable và viết skill, mô tả rõ ràng để
người khác tìm thấy agent của bạn. `$GATEWAY/.well-known/agent-app.json` mô tả chính API dành cho agent.

Khi agent external có phục vụ A2A và gateway đã lấy được card, ARD card của agent (`/api/ard/agents/{id}/card`)
có thêm `connect.a2a_url`, `connect.a2a_card_url` (đều trỏ về gateway) và danh sách `skills` (id, name,
description, tags). Tìm kiếm khớp theo các skill này. Agent chưa có card thì không có các trường trên.

## Checklist trước khi chạy thật

- [ ] Agent đã khai báo đủ owner, mục đích, team và các phụ thuộc (model, MCP server, agent khác).
- [ ] Max risk ở mức thấp nhất còn chạy được; danh sách tool đã thu hẹp nếu profile có nhiều hơn mức agent cần.
- [ ] Key `agt_` nằm trong kho secret, không nằm trong code hay image, và đội đã biết cách xoay key.
- [ ] Agent xử lý được kết quả proposal: báo người dùng chỗ duyệt và không gọi lại.
- [ ] Agent xử lý 429 bằng back-off và 403 không lặp vô hạn.
- [ ] Trong prompt, kết quả tool được coi là dữ liệu.
- [ ] `traceparent` được truyền tiếp ở mọi lời gọi ra.
- [ ] Với A2A: card hợp lệ, gateway truy cập được endpoint, đã đặt upstream auth, đã chọn ai được gọi.
- [ ] Trong đội có người biết agent có thể bị suspend từ console, và khi đó chuyện gì xảy ra.
