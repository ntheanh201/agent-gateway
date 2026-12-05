<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="web/public/logo-horizontal-dark.png">
    <img src="web/public/logo-horizontal.png" alt="MCP Relay" width="420">
  </picture>
</p>

# MCP Relay

[English](README.md) · [Tiếng Việt](README.vi.md)

[![CI](https://github.com/tuananh/mcp-relay/actions/workflows/ci.yml/badge.svg)](https://github.com/tuananh/mcp-relay/actions/workflows/ci.yml)

MCP Relay là nền tảng self-hosted để quản lý MCP server, profile, API key, OAuth client và AI task. Repo bao gồm:

| Thư mục | Mô tả |
| --- | --- |
| [`api/`](api) | Go API server: REST endpoint, OAuth 2.1 authorization server, MCP proxy và task runner |
| [`web/`](web) | Web console React, xây dựng với [Vite+](https://viteplus.dev), React 19, Tailwind v4 và Radix UI; font chữ dùng [Recursive](https://fonts.google.com/specimen/Recursive) từ Google Fonts |
| [`docs/spec/`](docs/spec) | Đặc tả API và UI |

## Kiến trúc

![Kiến trúc MCP Relay](docs/screenshots/architecture.png)

MCP Relay nằm giữa AI client, identity provider và MCP server. LLM client kết nối qua endpoint profile được kiểm soát, người dùng đăng nhập qua OIDC, và mọi tool call đều được phân quyền, proxy và audit.

### Agent Gateway

![Kiến trúc Agent Gateway](docs/screenshots/agent-gateway-architecture.png)

Agent Gateway thêm một lớp agent lên trên chính relay này. Người dùng vẫn dùng endpoint profile MCP, còn agent có key `agt_` riêng và ba điểm vào nữa: agent API (`/agent/v1`), A2A proxy (`/a2a/{agent}`) và nhận trace OTLP (`/v1/traces`), cộng với LLM plane tuỳ chọn qua một LLM gateway. Mọi điểm vào dùng chung một lớp kiểm soát: agent registry, grant, risk gate biến lệnh ghi thành proposal để người duyệt, policy CEL, guardrails, audit và kill switch. Agent và MCP server được công bố qua ARD discovery, còn trace đi về backend tracing của bạn.

![Các đường gọi của Agent Gateway](docs/screenshots/agent-gateway-call-paths.png)

Bên gọi tìm tài nguyên qua ARD trước, rồi gọi qua profile MCP, agent API hoặc A2A proxy. Cả ba đường đều đi qua cùng một gate. Xem [Tích hợp agent của bạn](docs/agent-integration.vi.md).

## Ảnh chụp màn hình

| Login | Profile |
| --- | --- |
| ![Login](docs/screenshots/login.png) | ![Quản lý profile](docs/screenshots/profiles.png) |

| Task editor | Đăng ký MCP server |
| --- | --- |
| ![Tạo task](docs/screenshots/task-create.png) | ![Đăng ký server](docs/screenshots/register.png) |

## Vì sao chọn MCP Relay

Khi đưa MCP vào tổ chức, các câu hỏi thực tế thường là: MCP server nào đã được duyệt, ai được dùng công cụ nào, mỗi người xác thực với từng dịch vụ gốc ra sao, và làm sao để audit những gì đã xảy ra. MCP Relay được xây dựng quanh những yêu cầu đó.

- **Catalog được duyệt.** Admin đăng ký, review MCP server, publish lên registry và kiểm soát các tool mà từng server được phép expose. Người dùng chỉ thấy những server đã được duyệt.
- **Mỗi người dùng có endpoint MCP riêng.** Mỗi người cài các server đã duyệt vào profile của mình. Mỗi profile có endpoint MCP riêng (`/api/profiles/<profile>/mcp`) để kết nối với AI chat client hoặc agent.
- **Credential riêng, không chia sẻ.** OAuth với dịch vụ gốc được xử lý theo từng installation: MCP Relay chạy authorization code + PKCE và hỗ trợ Dynamic Client Registration (DCR) khi provider cho phép. Client secret và token được mã hóa at-rest, gắn với profile resource và chỉ dùng cho endpoint của profile đó.
- **Identity và access control.** OIDC login, xác thực bằng session/API key và RBAC quyết định ai được publish server, quản lý người dùng, chạy task hoặc quản trị OAuth client.
- **Audit logging.** Thay đổi profile, cài đặt server, review registry, tool call và task run đều được ghi vào audit log.
- **Quản lý LLM provider tập trung.** Admin cấu hình credential cho OpenAI, OpenAI-compatible, Anthropic và Bedrock một lần. Provider secret chỉ nằm phía server và không bao giờ được chia sẻ cho người dùng cuối; task dùng provider đã cấu hình theo quyền của người dùng.
- **Tự động hóa mà không lộ credential.** Task kết hợp prompt, MCP tool và các output action — structured output, email, webhook hoặc task chain — trong khi credential và policy vẫn ở phía server.
- **Self-hosted theo thiết kế.** Chạy trên Postgres, S3-compatible object storage và OIDC provider sẵn có, không cần control plane bên ngoài.

## Bắt đầu nhanh

Yêu cầu: Go 1.26+, Node 22.22+ (hoặc 24.15+/26+), Docker (cho Postgres, Dex và Garage).

```bash
# 1. Khởi động Postgres, Dex (OIDC) và Garage (S3)
make deps

# 2. Cấu hình và chạy Go API
cp hack/env.example api/.env
make api            # http://127.0.0.1:3000, tự chạy migration khi khởi động

# 3. Ở terminal khác, chạy web console
make web-install
make web            # http://127.0.0.1:5173 (proxy /api tới :3000)
```

Đăng nhập bằng tài khoản Dex demo:

- email: `admin@example.com`
- password: `password`

Tài khoản đầu tiên được tạo sẽ tự động có role **Super Admin**.

### Build kiểu production

```bash
make build
STATIC_DIR=web/dist ./api/bin/mcp-relay
```

Dependency stack dùng Docker host networking (Linux) để Postgres, Dex và Garage truy cập được qua `127.0.0.1`; trên Docker Desktop, thay `network_mode: host` bằng mapping `ports:` tương ứng (5432, 5556, 3900-3903). Garage dùng trực tiếp official image: `server --single-node --default-bucket` tự tạo layout, development access key cố định và asset bucket.

Postgres 19 lưu dữ liệu dưới `/var/lib/postgresql/<major>/docker`. Volume `mcp-relay-pgdata` từ thiết lập Postgres 16 không đọc được bằng image 19 (container từ chối khởi động thay vì tự init lại). Chỉ xóa volume Postgres để bắt đầu lại mà vẫn giữ dữ liệu Garage: `docker compose down && docker volume rm mcp-relay_mcp-relay-pgdata`.

Go server phục vụ SPA đã build và fallback về `index.html` cho client-side route (request HTML), trong khi API route không tồn tại trả về JSON 404.

## Biến môi trường

Toàn bộ biến và giá trị mặc định được ghi trong [`api/internal/config/config.go`](api/internal/config/config.go) và [`hack/env.example`](hack/env.example). API sẽ load `.env` nếu có.

Các biến chính:

- `SESSION_SECRET` / `IRON_SECRET` (≥32 ký tự) — ký cookie và seal secret. Iron output tương thích byte với `@hapi/iron`.
- `DATABASE_URL` — Postgres. Migration được embed và tự chạy, theo dõi trong bảng `_migrations`.
- `OIDC_ISSUER_URL`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` — OIDC login (authorization code + PKCE + nonce).
- `CORS_ORIGIN` — origin của web console; cũng dùng để tạo `redirect_uri` OIDC và redirect sau khi login.
- `AWS_*`, `S3_*` — S3-compatible storage cho logo MCP server. Compose stack khởi động [Garage](https://garagehq.deuxfleurs.fr/) và tạo sẵn bucket `mcp-relay-assets`; có thể dùng bất kỳ S3-compatible store nào.
- `TASK_PROCESS_INTERVAL_MS`, `MAX_TOOL_ROUNDTRIPS` — tinh chỉnh task runner.
- `AWS_SES_FROM` hoặc `RESEND_API_KEY`/`RESEND_FROM` — email output của task.
- `WEBHOOK_POLICY_ALLOW_INTERNAL` — SSRF allow-list cho webhook output action.

## API

API bao gồm:

- Session/OIDC auth (`/api/auth/*`), API key auth (bearer token `mcpr_…`), user, RBAC và audit log
- MCP server registry, review workflow, tool discovery, MCP proxy SSE/streamable và profile
- Profile installation (lọc tool được phép, cấu hình DCR/OAuth)
- OAuth 2.1 authorization server: DCR, PKCE authorization, consent, token, refresh, revoke, well-known document
- Task template, run, background task runner, tool-call loop, output dạng structured/log/email/webhook/task chain
- Model provider (OpenAI, OpenAI-compatible, Anthropic, Bedrock) với Iron-sealed secret
- Presigned logo URL trên S3 và multipart upload

Xem [`docs/spec/`](docs/spec) để biết request/response contract chính xác.

### Wire identifier

Các identifier ở protocol dùng giá trị cố định: API key dùng prefix `mcpr_`, các thành phần OAuth dùng `mcprelay_*`, và session cookie là `sessionId`. API key phải được cấp lại; OAuth client/token dùng identifier cũ phải đăng ký lại hoặc xác thực lại.

## Web console

Web console bao gồm:

- Profile (tạo/quản lý/chi tiết/sửa/template)
- MCP server (xem/cài đặt/đăng ký/tạo) và review registry dành cho admin
- API key, client app, tài liệu
- Task (tạo/quản lý/sửa, lịch sử run)
- Model provider (admin)
- User, role, audit log và activity
- Quản trị OAuth client và màn hình OAuth consent

UI dùng Tailwind v4 `oklch` design token, Radix primitive và lucide icon, với Vite+ cho dev/build/test/format/lint.

## Testing

```bash
make test-go          # Go unit + integration test (Postgres thật, OIDC mock)
make test-web         # Vitest component test
```

`make test-go` cần Postgres cục bộ tại `postgresql://postgres:password@127.0.0.1:5432/postgres` (ghi đè bằng `TEST_ADMIN_DATABASE_URL`). Mỗi test tự tạo và xóa database riêng.

## Tài liệu

- [`docs/spec/`](docs/spec) — đặc tả API và UI
- [`docs/TESTING.md`](docs/TESTING.md) — thiết lập testing và integration test
- [`docs/agent-integration.vi.md`](docs/agent-integration.vi.md) — tích hợp agent với Agent Gateway (MCP tool, A2A, LLM, trace)
- [`deploy/`](deploy) — chạy Agent Gateway cho một đội trên một máy Docker

## License

MIT
