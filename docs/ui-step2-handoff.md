# Step 2 Handoff — Agent Farm Control Plane, Protobuf/ConnectRPC & Embedded Web UI

This handoff captures everything needed to finish integrating the **Step 1** Web UI (`ui/`) with `sandbox-controlplane` (`cmd/sandbox-controlplane` + `internal/controlplane`) in a separate branch or session.

---

## 1. Current Baseline (What Already Exists in This Repo)

### Completed Step 1 Artifacts (`ui/`)
- **`ui/packages/tokens`** (`@agent-farm/tokens`): Terrazzo v2 config compiling `design-system/agent-farm/tokens.json` → `dist/tokens.css` (`131` tokens), plus `shadcn-bridge.css` and `base.css`.
- **`ui/packages/openui-lib`** (`@agent-farm/openui-lib`): Self-hosted OpenUI component library (`Stack`, `TextBlock`, `Callout`, `StatusList`, `StatusItem`, `KeyValueList`, `KeyValue`, `CodeBlock`, `ActionRow`, `ActionButton`, `@CopyToClipboard`), generated `dist/openui.spec.json`, and `dist/openui-system-prompt.txt` (`6,003` bytes).
- **`ui/packages/core`** (`@agent-farm/core`): `v1alpha1` phase normalization, Zod 4 `createSandboxSchema` (matching CEL & `kennel_webhook.go`), strictly in-memory `tokenStore`, typed `ControlPlaneClient`, and unit tests.
- **`ui/apps/web`** (`@agent-farm/web`): React 19 + Vite 8 + Tailwind CSS v4 + self-hosted `IBM Plex Sans` / `JetBrains Mono` WOFF2 + live TanStack Query hooks (with automatic standalone mock fallback) + Sandboxes Console, `Why` Inspector, `/new` Create Sandbox, Workspace **Chat (OpenUI)**, **Connect Clients**, `/keys` API Keys, and typed `DeleteSandboxDialog`.

### Already Landed Step 2 Scaffolding (Ready to Keep or Move to Your Step 2 Branch)
If you want to isolate Step 2 into a separate branch/PR, these are the exact backend files already touched and passing `go test ./internal/controlplane/... ./cmd/sandbox-controlplane/...`:
- `proto/agentfarm/v1/controlplane.proto` — Additively extended `ControlPlaneService` with `OnboardUser`, `GetUser`, `ListSandboxes`, `GetSandbox`, `SuspendSandbox`, `DeleteSandbox`, `ListProfiles`, `ListApiKeys`, `CreateApiKey`, `DeleteApiKey`, and expanded `CreateSandbox`/`ResumeSandbox`/`MintToken` fields.
- `internal/controlplane/service.go` — Added `SandboxSummary`, `ConditionSummary`, `ListSandboxes`, `GetSandbox`, `SuspendSandbox`, and `DeleteSandbox`.
- `internal/controlplane/web/web.go`, `web_test.go`, `dist/` — `//go:embed all:dist` SPA handler enforcing strict `'self'` CSP (`default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`), immutable cache headers on `/assets/*`, SPA fallback, and `404` guards on `/v1/*` and missing `/assets/*`.
- `cmd/sandbox-controlplane/main.go` & `main_test.go` — Wired `GET /v1/sandboxes`, `GET /v1/sandboxes/{name}`, `POST /v1/sandboxes/suspend`, `DELETE /v1/sandboxes/{name}`, and `GET /` (embedded Web UI).
- `Makefile` — Added `make ui` target (`npm --prefix ui run build` → copies `ui/apps/web/dist` into `internal/controlplane/web/dist`).

---

## 2. Remaining Step 2 Work Items

### 2.1 Install `buf` & Generate Protobuf / ConnectRPC Stubs
`buf` is not currently installed on this host. Once installed:
1. Add `proto/buf.gen.yaml` with:
   - Go / Connect-Go output into `api/proto/v1` (matching `option go_package = "github.com/agent-farm/agent-farm/api/proto/v1;agentfarmv1"`).
   - TypeScript (`@bufbuild/protoc-gen-es` → `@bufbuild/protobuf` + `@connectrpc/connect` + `@connectrpc/connect-web`) into `ui/packages/core/src/gen`.
   - Swift (`connect-swift`, when `ui/apps/ios` begins) into `ui/apps/ios/Sources/Gen`.
2. Run `make proto` and swap `ui/packages/core/src/client.ts`'s `fetch` calls to the generated ConnectRPC client (or keep HTTP/JSON routes as an alias for `curl`/CLI compatibility).

### 2.2 Implement Remaining Control-Plane RPCs / HTTP Routes
| Route / RPC | Backend Source | Required Work |
|---|---|---|
| `GET /v1/profiles` (`ListProfiles`) | `templates` namespace `SandboxTemplate`s | List `SandboxTemplate` objects passing the webhook contract (`.impeccable/design-full.md` §3.2) and return `{ name, description, defaultCpu, defaultMemory, defaultPort }`. |
| `POST /v1/sandboxes` (`CreateSandbox`) | `internal/controlplane/service.go` | Wire additive fields: `displayName`, `requestID`, `failedPodPolicy`, `deletionPolicy`, `shutdownTime`, `overrides`, and `browserURL` / `apiURL` / `phase` in response. |
| `POST /v1/tokens/mint` (`MintToken`) | `internal/controlplane/service.go` | Return `browserURL` alongside `token` and `expiresAtUnix` for sandbox-scoped (`port=0, method="", path=""`) requests. Keep route-scoped validation (`service.go:353-370`) strict. |
| `GET / POST / DELETE /v1/keys` (`ApiKeyService`) | ConfigMaps (`.impeccable/design-full.md:499`) | Mint prefixed bearer keys (`af_k_...`), store only hash + metadata, return plaintext secret **once** on create, revoke immediately on delete. |
| `POST /v1/sandboxes/{name}/chat` (`SendAgentMessage` / `ConversationService`) | Postgres + `llm/agentgateway` | Stream assistant replies over SSE / ConnectRPC server-streaming. Inject `ui/packages/openui-lib/dist/openui-system-prompt.txt` as the system prompt (or via an Agent Farm Preset) so agents stream OpenUI Lang directly into `OpenUIReply.tsx`. Persist only completed turns; never persist cancelled/failed turns. |
| `UserCredentialsService` (`SetUserCredentials`, `WriteMCPCredentials`) | Secret Manager / per-user `user-credentials` Secret | Required before unlocking Mode 3 ("Write new credentials") in `CreateSandboxView.tsx` and `/settings` re-auth for `BackendAuthExpired`. |
| `DELETE /v1/sandboxes/{name}?dryRun=true` | `internal/controlplane/service.go` | Support `dryRun=true` returning the exact `impacted_resources` list rendered by `DeleteSandboxDialog.tsx`, and document/execute shared backend MCP secret cleanup vs direct-K8s orphan sweeper behavior. |

### 2.3 Web Okta Authentication Transport (BFF Session Cookie)
Currently `RequireAuth` in `cmd/sandbox-controlplane/main.go` validates `Authorization: Bearer <token>` headers (ideal for CLI and API clients). For browser sessions on `/`:
1. Add OIDC Authorization Code + PKCE BFF routes (`/auth/login`, `/auth/callback`, `/auth/logout`, `/auth/me`) in `cmd/sandbox-controlplane`.
2. Store the browser session in an `HttpOnly; Secure; SameSite=Lax` cookie (`apps/web` never reads raw Okta tokens in JS).
3. Enforce a double-submit CSRF header (e.g., `X-AgentFarm-CSRF` / `Origin` check) on all mutating `/v1/*` requests authenticated via cookie.
4. Return `401 Unauthorized` on expired sessions so `useControlPlane.ts` surfaces the persistent **Session Expired** banner without clearing unsaved form state.

### 2.4 Wire `CreateSandbox`, `ApiKeys`, and `Chat` Views to Live Endpoints
- `ui/apps/web/src/hooks/useControlPlane.ts` already queries `GET /v1/sandboxes` and mutates via `ControlPlaneClient` with automatic fallback to offline demo fixtures when `sandbox-controlplane` is not running (e.g., standalone `vite dev`).
- Add a Vite dev proxy in `ui/apps/web/vite.config.ts` (`server: { proxy: { "/v1": "http://127.0.0.1:8080", "/auth": "http://127.0.0.1:8080" } }`) for local hot-reload development against a local `sandbox-controlplane`.
- Swap `SandboxChat.tsx`'s simulated line streamer to read SSE chunks from `POST /v1/sandboxes/{name}/chat` with `AbortController` wired to the existing **Stop** button.

### 2.5 Container Build & CI Integration
1. Add a Node 22 multi-stage builder step in `Dockerfile` (or `Dockerfile.controlplane`) running `npm --prefix ui ci && make ui` before `go build ./cmd/sandbox-controlplane`.
2. Add a CI check verifying:
   - `npm --prefix ui run typecheck && npm --prefix ui run test && make ui`
   - `git diff --exit-code internal/controlplane/web/dist` (or build-only during image packaging)
   - `go test ./...`
   - Strict CSP header verification on `/` and `404` on `/v1/unknown` & `/assets/missing.js`.

---

## 3. Reference Files & Design System Authorities
- Design system source of truth: `design-system/agent-farm/MASTER.md`
- W3C DTCG tokens: `design-system/agent-farm/tokens.json`
- OpenUI spec & prompt: `ui/packages/openui-lib/dist/openui.spec.json`, `ui/packages/openui-lib/dist/openui-system-prompt.txt`
- Operator architecture spec: `.impeccable/design-full.md`
- Review trail: `design-system/agent-farm/goldfish_review_report.md`
