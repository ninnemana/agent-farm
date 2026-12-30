# ANALYSIS — fubotic control plane → Kubernetes operator

This document inventories the existing application (`./fubotic/ctrl-plane`) so the
operator rewrite can preserve its externally observable behavior. It is a
redesign around reconciliation, not a line-by-line port. Infrastructure
(Terraform, Helm charts, GKE, Tailscale, agentgateway deployment, the
`agent-sandbox` controller itself) is out of scope; only the application is
analyzed.

**Scope:** the new project (`agent-farm`) is a separate implementation modeled
on fubotic's behavior. It does not migrate fubotic's data, adopt its existing
objects, or preserve its legacy state; the analysis below describes fubotic so
the new system can reproduce the behavior, not so it can import the data.

All paths below are relative to `fubotic/ctrl-plane/` unless stated otherwise.

---

## 1. What the system does today

`fubotic` gives a developer an isolated, gVisor/Kata-isolated Kubernetes
`Sandbox` (an `agents.x-k8s.io/v1beta1` custom resource) running a coding agent.
The developer can chat with the agent in a browser, connect an editor/CLI, and
run several sandboxes at once. The control plane is a single Go binary
(`cmd/sandbox-controlplane`) that:

1. Serves a ConnectRPC API (`sandbox.v1.SandboxService`, `ConversationService`,
   `PresetService`, `TeamService`, `FeedbackService`) plus an embedded Svelte UI
   on one h2c port (`cmd/sandbox-controlplane/main.go`, `internal/server/`).
2. Authenticates callers with a Google IAP JWT or a Google ID token
   (`internal/iap/`, `internal/server/auth.go`).
3. Builds an upstream `Sandbox` from a `SandboxTemplate` ("profile") plus a
   bounded set of request overrides (`internal/sandbox/build.go`,
   `internal/sandbox/policy.go`).
4. Stores per-developer MCP credentials and a GitHub token in GCP Secret
   Manager (write-only) and syncs them into the sandbox namespace with an
   `ExternalSecret` (`internal/secrets/`).
5. Issues a per-sandbox `agentgateway` API key (raw key in Secret Manager, hash
   in a ConfigMap in the gateway namespace) and syncs the raw key into the
   sandbox namespace (`internal/gatewaykey/`, `internal/secrets/`).
6. Mints `sandbox-router` Scoped-Token v2 tokens (`internal/token/`).
7. Serves OpenAI/Anthropic-compatible `/v1` endpoints that proxy chat to the
   sandbox's agent adapter through the router (`internal/compat/`,
   `internal/server/agentchat.go`).
8. Optionally persists conversations and presets in Postgres
   (`internal/conversation/`, `internal/preset/`), serves an A2A 1.0 gateway
   (`cmd/a2a-gateway`, `internal/a2a/`), proxies memory/skills gateways
   (`internal/memory/`, `internal/skills/`), reads per-sandbox telemetry from
   Loki (`internal/sandboxtelemetry/`), submits feedback to GitHub
   (`internal/feedback/`), and resolves teams from Okta (`internal/okta/`,
   `internal/team/`).
9. Sweeps orphaned per-sandbox gateway keys in-process (`internal/keysweep/`)
   and, in a CronJob, deletes orphaned Secret Manager secrets
   (`cmd/key-sweeper`).

The `Sandbox` objects in the workloads namespace are the **only record** of
what is running (`docs/designs/agent-sandbox-control-plane.md`, "Non-Goals: A
database of sandbox state"). There is no control-plane database of sandboxes.

---

## 2. Entry points (binaries)

| Binary | Path | Deployed? | Role |
| --- | --- | --- | --- |
| `sandbox-controlplane` | `cmd/sandbox-controlplane/main.go` | Yes (Deployment, 1 replica) | ConnectRPC API, UI, compat `/v1`, A2A UI, memory/skills proxies, telemetry readout, key sweep loop, API-key usage flush |
| `a2a-gateway` | `cmd/a2a-gateway/main.go` | Yes (Deployment) | A2A 1.0 public + peer listeners, task engine, Postgres store, reaper |
| `key-sweeper` | `cmd/key-sweeper/main.go` | Yes (CronJob) | Deletes orphaned `agw-sbx-*` Secret Manager secrets |
| `rex-connect` | `cmd/rex-connect/main.go` | No (local CLI) | Forwards a local Rex/SSH client to a sandbox through the router |
| `fubotic-acp` | `cmd/fubotic-acp/main.go` | No (local CLI) | ACP stdio shim that talks to the A2A gateway |

`cmd/sandbox-controlplane/main.go` wiring (`run`, L97–375) constructs every
subsystem: config, token minter, Kubernetes client, Secret Manager backends,
IAP verifier, tracing, gateway-key manager, key reaper, API-key store,
`server.Server`, conversations, feedback, teams/Okta, presets, memory/skills
proxies, telemetry, compat handler, A2A UI, HTTP handler, and graceful
shutdown. It also starts background goroutines: gateway-key metadata backfill
(L164–176), key reaper (L177–183), and API-key usage flush (L184–185).

`newHTTPHandler` (L468–542) mounts: `/healthz` (unauthenticated), the embedded
UI at `/`, the ConnectRPC handlers, `/v1/` compat endpoints (unauthenticated by
IAP; API-key auth), `/api/memory/*`, `/api/skills/*`, `/api/a2a/*`,
`/api/sandboxes/{name}/*`, `/downloads/` (rex-connect binaries), and feedback
attachments.

---

## 3. Configuration surface

### 3.1 `sandbox-controlplane` settings (`internal/config/config.go`)

Loaded from `CONFIG_FILE` (default `/etc/fubotic/config.json`), unknown fields
rejected (`Load`, L457). Environment overrides: `IAP_AUDIENCE`,
`OAUTH_CLIENT_ID`, `GITHUB_TOKEN_FILE`, `CONVERSATIONS_DATABASE_URL_FILE`,
`PRESETS_DATABASE_URL_FILE`, `TELEMETRY_LOKI_TOKEN_FILE`,
`OKTA_API_TOKEN_FILE`. Other env: `SIGNING_KEY_FILE`, `LISTEN_ADDR`,
`OTEL_EXPORTER_OTLP_ENDPOINT`.

| Field | Default | Notes |
| --- | --- | --- |
| `namespace` | required | Workloads namespace (Sandbox, ExternalSecret, per-sandbox Secret) |
| `secretsProject` | required | GCP project for per-developer secrets |
| `secretStoreName` | required | Namespaced `SecretStore` for External Secrets |
| `routerBaseURL` | required, https | sandbox-router tailnet URL |
| `routerPathPrefix` | `/sandbox` | Router path-routing prefix |
| `routerTokenQueryParam` | `token` | Router cookie bootstrap param |
| `templatesNamespace` | `templates` | Holds `SandboxTemplate` profiles |
| `allowedImagePrefixes` | required | Artifact Registry repo prefixes |
| `limits.maxSandboxesPerUser` | required | Cap (running + suspended) |
| `limits.maxLifetime` | required | Sandbox TTL |
| `limits.tokenTTL` | required ≥1s | Scoped-token lifetime |
| `limits.maxCPU/maxMemory/maxWorkspace/maxShm` | required | Override ceilings |
| `limits.maxPorts` | required | Override port cap |
| `sandbox.allowedRuntimeClasses` | `[gvisor]` | Allowed `runtimeClassName` |
| `sandbox.failedPodPolicy` | `Recreate` | `Retain`/`Recreate` |
| `gateway.baseURL` | required | agentgateway in-cluster URL |
| `gateway.keyNamespace` | required | agentgateway namespace for key ConfigMaps |
| `gateway.team/models/profile` | empty | `apiKey.*` metadata |
| `gateway.mcpEnabled` | false | Gateway virtual MCP endpoints |
| `gateway.defaultModel` | empty | Display fallback |
| `gateway.sandboxModelPinned` | false | Display metadata |
| `agentChat.routerURL` | empty | In-cluster router URL for `/v1`; empty disables |
| `feedback.*` | disabled | GitHub repo/API/token file, GCS bucket, public URL |
| `memory.enable/gatewayURL/autoDistill` | disabled | Memory proxy + auto-distill |
| `skills.enable/gatewayURL` | disabled | Skills proxy |
| `telemetryReadout.*` | disabled | Loki URL/token/tenant/namespace |
| `conversations.*` | disabled | Postgres URL file, TTLs, caps, reaper |
| `a2a.publicBaseURL` | empty | A2A UI origin |
| `keySweep.enable/interval/grace` | disabled / 10m / 30m | In-process orphan sweep |
| `okta.*` | disabled | Domain, token file, cache TTLs, team/admin group maps |
| `presets.*` | disabled | Postgres URL file, caps |
| `iapAudience` | required | Expected IAP JWT `aud` |
| `oauthClientId` | required | IAP OAuth client ID / ID-token `aud` |
| `e2e.*` | nil | Only accepted in `-tags e2e` builds |

`Validate` (L610–754) reports every problem at once: required fields, URL
schemes, quantity parsing, regexes for image prefixes, model patterns, team
labels, profiles, Okta group maps, conversation/preset/key-sweep bounds, and
the e2e-build guard.

### 3.2 `a2a-gateway` settings (`internal/a2a/config/config.go`)

Loaded from `A2A_GATEWAY_CONFIG` (default `/etc/a2a-gateway/config.json`).
Fields: `listenAddr` (`:8080`), `peerListenAddr` (`:8081`), `publicBaseURL`
(required), `namespace` (required), `apiKeysNamespace` (required), `routerURL`
(required), `routerPathPrefix` (`/sandbox`), `tokenTTL` (10m), `database.urlFile`,
`turnTimeout` (15m), `wakeTimeout` (5m), `interruptedTaskTTL` (24h),
`maxConcurrentTasksPerSandbox` (4), `maxActiveTasksPerSandbox` (16),
`maxHops` (3), `maxMessageBytes` (200 KiB), `peer.enable`, `conversations.*`
(always enabled; defaults from `config.Conversations`). `Validate` (L~230)
enforces bounds and that `turnLease > turnTimeout`.

### 3.3 Runtime files

| Env | Default path | Purpose |
| --- | --- | --- |
| `SIGNING_KEY_FILE` | `/var/run/fubotic/signing/key` | Ed25519 `{kid, privateKey}` JSON |
| `GITHUB_TOKEN_FILE` | `/var/run/fubotic/github/token` | Feedback PAT |
| `CONVERSATIONS_DATABASE_URL_FILE` | `/var/run/fubotic/conversations/database-url` | Postgres URL |
| `PRESETS_DATABASE_URL_FILE` | `/var/run/fubotic/presets/database-url` | Postgres URL |
| `OKTA_API_TOKEN_FILE` | `/var/run/fubotic/okta/token` | Okta SSWS token |
| `TELEMETRY_LOKI_TOKEN_FILE` | unset | Loki/Grafana bearer token |

---

## 4. External dependencies

| Dependency | Used by | Notes |
| --- | --- | --- |
| Kubernetes API | everything | `Sandbox`, `SandboxTemplate`, `ExternalSecret` (unstructured), `ConfigMap`, `Secret`, `Lease` |
| GCP Secret Manager | `internal/secrets/writer.go`, `internal/gatewaykey/`, `internal/keysweep/secretmanager.go` | Write-only in the control plane; the CronJob deletes |
| External Secrets Operator | `internal/secrets/externalsecret.go` | `ExternalSecret` → `Secret` |
| GCS | `internal/feedback/storage.go` | Feedback attachments |
| GitHub REST API | `internal/feedback/github.go` | Issue creation |
| Postgres (pgx) | `internal/conversation/postgres.go`, `internal/preset/postgres.go`, `internal/a2a/postgres.go` | Conversations, presets, A2A tasks |
| Okta Management API | `internal/okta/client.go` | Group membership |
| Loki / Grafana | `internal/sandboxtelemetry/loki.go` | Telemetry readout |
| agentgateway | sandbox pods (env) + `internal/compat/gateway.go` | Model gateway; proxy keys |
| sandbox-router | `internal/token/`, `internal/server/agentchat.go`, `internal/a2a/upstream.go` | Token verification + path routing |
| IAP / Google JWKS | `internal/iap/` | Auth |
| memory-gateway, skills-gateway | `internal/memory/`, `internal/skills/` | Proxied |
| OTLP collector | `internal/telemetry/telemetry.go` | Tracing (optional) |

---

## 5. Persistent state

| State | Where | Owner | Lifetime |
| --- | --- | --- | --- |
| Sandbox | `agents.x-k8s.io/v1beta1` CR in `namespace` | control plane creates; upstream controller reconciles | TTL (`shutdownTime`) or delete |
| SandboxTemplate (profile) | `extensions.agents.x-k8s.io/v1beta1` in `templatesNamespace` | Terraform | long-lived |
| Per-developer credentials | Secret Manager `mcp-user-accounts-google-com-<id>` + `ExternalSecret`/`Secret` of same name | control plane writes; ESO syncs | long-lived |
| Per-sandbox gateway key | Secret Manager `agw-sbx-<hash>` + ConfigMap `agw-sbx-<hash>` in `gateway.keyNamespace` + `ExternalSecret`/`Secret` `<sandbox>-gateway-key` | control plane | sandbox lifetime |
| Per-user gateway key (legacy) | Secret Manager `agw-key-<hash>` + ConfigMap `agw-key-<hash>` | control plane | long-lived |
| Proxy gateway key | ConfigMap `agw-proxy-<hash>` | control plane | long-lived |
| API keys | ConfigMap `apikey-<hash>` in `namespace` | control plane | until deleted |
| Presets bundle | ConfigMap `<sandbox>-presets` | control plane | sandbox lifetime |
| Teams / memberships | ConfigMaps in `namespace` (`internal/team/store.go`) | control plane | long-lived |
| Conversations / messages | Postgres (`internal/conversation/migrations/`) | control plane | TTL / delete |
| Presets | Postgres (`internal/preset/migrations/`) | control plane | until deleted |
| A2A tasks / events | Postgres (`internal/a2a/`) | a2a-gateway | TTL / reaped |
| Feedback attachments | GCS | control plane | long-lived |
| Key-sweep lease | `coordination.k8s.io/Lease` `sandbox-key-sweep` | control plane | ephemeral |
| API-key usage counters | in-memory, flushed every minute | control plane | lost on crash |
| Feedback dedup / rate limits | in-memory | control plane | lost on restart |
| Okta group cache | in-memory | control plane | TTL |
| A2A active tasks / notifier | in-memory | a2a-gateway | lost on restart (persisted in Postgres) |
| Memory distiller queue | in-memory | control plane | lost on restart |

---

## 6. Core behaviors

### 6.1 Sandbox lifecycle (`internal/server/create.go`, `lifecycle.go`)

**CreateSandbox** (create.go L30–253) runs seven steps; everything that can
reject runs before the first write:

1. Authenticate (`requireUser`), validate request (`validateCreate`).
2. Derive owner key and request-id hash; take the per-owner in-process lock.
3. Idempotency: `findByRequestID` returns an existing sandbox for the same
   `(owner, requestID)`.
4. Enforce `maxSandboxesPerUser` (counts running + suspended).
5. Load the profile `SandboxTemplate`; unknown → `INVALID_ARGUMENT`.
6. Resolve credentials: reuse stored set, or store an empty set on first use;
   validate MCP servers (npx/uvx or public https:443).
7. Generate name (`sb-<12 base32>`), gateway key id/secret name, presets
   bundle, display name, shutdown time; `sandbox.Build` the upstream object.
8. Write credentials to Secret Manager + `Ensure` ExternalSecret.
9. Issue the per-sandbox gateway key (raw → Secret Manager, hash → ConfigMap),
   then `EnsureSandboxKey` (ExternalSecret → Secret).
10. Create the presets ConfigMap, then the `Sandbox`; on failure, discard the
    key (unless the create may have succeeded — ambiguous create keeps it).
11. Attach an owner reference to the presets ConfigMap.
12. Return name, display name, phase, sandbox-scoped token, expiry, browser
    URL, API URL.

**Get/List** (lifecycle.go L27–54) read `Sandbox` objects filtered by owner
label; `toInfo` maps conditions to phase (`internal/sandbox/status.go`).

**Suspend** (L57–63) sets `spec.operatingMode = Suspended`.

**Resume** (L71–136) optionally replaces stored credentials (write + force-sync
+ update `FUBOTIC_MCP_SERVERS`), refreshes presets from the store, refreshes the
gateway key team, sets `operatingMode = Running`, and returns a new token. The
lifetime is unchanged.

**Delete** (L142–169) deletes the `Sandbox` (background propagation), deletes
the presets ConfigMap, revokes the gateway key (ConfigMap + ExternalSecret),
and deletes the sandbox's conversations.

**Profile contract** (`internal/sandbox/profile.go` `Describe`, `build.go`
`Build`): `runtimeClassName` in the allowed set; `credentials-volume`
annotation naming a secret volume; `clone-container` annotation naming an init
container; an `agent` container with ≥1 port that does not mount the
credentials volume; a `workspace` volume claim template. `Build` copies the
template, substitutes the credentials secret name, `REPO_URL`/`GIT_REF`,
injects gateway env (`ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL`,
`ANTHROPIC_CUSTOM_HEADERS`, `FUBOTIC_SANDBOX_NAME`, `FUBOTIC_MCP_SERVERS`,
`ANTHROPIC_AUTH_TOKEN`/`OPENAI_API_KEY` via `secretKeyRef`,
`FUBOTIC_GATEWAY_MCP_SERVERS`/`FUBOTIC_GATEWAY_MCP_TOKEN`), applies overrides,
mounts the presets ConfigMap, and sets labels/annotations/lifecycle.

**Overrides** (`internal/sandbox/policy.go`): image (digest-pinned Artifact
Registry), command/args (≤64 items, ≤4096 bytes), env (≤64 entries, reserved
prefixes `ANTHROPIC_`/`OPENAI_`/`FUBOTIC_`), ports (1024–65535, ≤maxPorts),
CPU/memory/workspace/shm (positive, ≤ configured max), shm < memory limit.

### 6.2 Profiles (`internal/server/profiles.go`)

`ListProfiles` lists `SandboxTemplate`s in `templatesNamespace`, keeps those
that pass `Describe`, returns defaults + override limits + gateway MCP options.
A broken template is logged and omitted.

### 6.3 Credentials (`internal/secrets/`)

`Credentials.Payload` renders a flat JSON object (`github-token`,
`gateway-config.json`) that `ExternalSecret` `dataFrom.extract` turns into
files. `Syncer.Ensure` creates/refreshes the `ExternalSecret`, records
`fubotic.fubo.tv/mcp-servers`, and waits up to 30s for `SecretSynced`
(polling). `Reuse` returns stored server names. `EnsureSandboxKey` /
`DeleteSandboxKey` manage the per-sandbox key `ExternalSecret`.

### 6.4 Gateway keys (`internal/gatewaykey/`)

`Manager.EnsureSandboxWithTeam` issues `agw_sk_<random>` (raw → Secret Manager
`agw-sbx-<hash>`, hash + metadata → ConfigMap `agw-sbx-<hash>` in
`gateway.keyNamespace`), keeping an existing key and refreshing metadata.
`RevokeSandbox` deletes the ConfigMap. `SweepSandboxKeys` deletes orphaned
ConfigMaps older than grace. `Backfill`/`BackfillSandboxes` refresh metadata.
`NewProxyKeys` (proxy.go) computes per-user proxy keys as an HMAC of the
subject under the signing key and writes `agw-proxy-<hash>`.

### 6.5 Tokens (`internal/token/mint.go`)

`Mint` mints a Scoped-Token v2 for one router target (namespace, name, UID,
port, method, path). `MintSandbox` mints a sandbox-scoped token (any port,
method, path) for browser sessions. Uses the pinned
`sigs.k8s.io/agent-sandbox/sandbox-router/authz` minter.

### 6.6 API keys (`internal/apikey/`)

`Create` issues `fbk_<random>`, stores only the SHA-256 in ConfigMap
`apikey-<hash>` (name, sub, prefix, created, usage). `List`/`Delete`/`Authenticate`
by owner. Usage counters are in-memory and flushed every minute (`Run`).
Max 10 keys/user; unique names; empty name → `default`.

### 6.7 Agent chat & compatible endpoints (`internal/server/agentchat.go`, `internal/compat/`)

`Models` lists ready sandboxes (and conversation targets `<sandbox>/new`,
`<sandbox>/<id>`). `Chat` sends messages to the adapter through the router with
a per-request token; `chatViaConversationModel` persists turns. `SendAgentMessage`
streams deltas/steps; with a conversation it stores the user message, streams,
and finishes the reply (even on disconnect). `compat` serves
`/v1/models`, `/v1/models/{id}`, `/v1/chat/completions`, `/v1/messages`,
`/v1/messages/count_tokens`, and proxies `fubotic/*` models to agentgateway.

### 6.8 Conversations (`internal/conversation/`)

Postgres (or memory) store; `ConversationService` CRUD; `BeginTurn` stores the
user message, takes a lease, returns replayable history; `FinishTurn` stores
the assistant message. A reaper deletes expired and orphaned conversations
under a Postgres advisory lock. `DeleteForSandbox` removes a sandbox's
conversations. Schema created at startup from embedded migrations.

### 6.9 Presets (`internal/preset/`)

Postgres (or memory) store of persona/skill/guardrail presets with
personal/team/org scopes. `ResolveBundle` produces the per-sandbox bundle
ConfigMap; `ResolveBundleForResume` refreshes it. `PresetService` CRUD.

### 6.10 Feedback (`internal/feedback/`)

`SubmitFeedback` validates, sanitizes screenshots (strips metadata, bounds
size/dimensions/pixels), uploads to GCS, creates a GitHub issue, with dedup and
rate limiting. `AttachmentHandler` serves attachments with security headers.

### 6.11 Teams & Okta (`internal/team/`, `internal/okta/`)

`TeamService` (GetMyTeam, ListTeams, CreateTeam, SetMyTeam). Store is
ConfigMaps; Okta mode resolves teams from group mappings, rejects CreateTeam,
and fails closed on lookup errors. Team changes propagate to gateway-key
metadata.

### 6.12 Memory & skills proxies (`internal/memory/`, `internal/skills/`)

HTTP proxies under `/api/memory/*` and `/api/skills/*` to in-cluster gateways,
injecting caller/team headers. `memory.NewDistiller` asynchronously distills
completed turns.

### 6.13 Telemetry readout (`internal/sandboxtelemetry/`)

`GET /api/sandboxes/{name}/telemetry` and `/activity` read per-sandbox spend,
tokens, models, and LLM/MCP activity from Loki (or a Grafana Loki datasource
proxy), scoped to the caller's owned sandbox.

### 6.14 A2A gateway (`cmd/a2a-gateway`, `internal/a2a/`)

A2A 1.0 HTTP+JSON gateway. Public listener authenticates `fbk_` keys; peer
listener trusts `x-fubotic-*` headers from agentgateway. Task engine persists
tasks/events in Postgres, streams turns to the sandbox adapter through the
router, wakes suspended sandboxes, enforces concurrency/hop/message limits, and
reaps stale tasks. `internal/a2a/ui.go` serves `/api/a2a/*` for the UI.

### 6.15 Key sweeps (`internal/keysweep/`, `cmd/key-sweeper`)

In-process `Reaper` (Lease-locked) deletes orphaned `agw-sbx-*` ConfigMaps and
`*-gateway-key` ExternalSecrets older than grace, skipping when the Sandbox
list fails. The `key-sweeper` CronJob deletes orphaned `agw-sbx-*` Secret
Manager secrets (grace ≥1h, `--max-delete` guard, dry-run).

### 6.16 Auth (`internal/iap/`, `internal/server/auth.go`)

`RequireIAPUser` verifies `X-Goog-IAP-JWT-Assertion` or `Authorization: Bearer`
(Google ID token) against JWKS, stores the user in context. `/healthz` and
`/v1/` skip IAP (the latter uses API keys). Unsigned headers are ignored.

---

## 7. Control-plane vs data-plane / request-serving split

The operator must **never** put request traffic through a reconcile loop. The
split below drives the design.

### 7.1 Control-plane logic (belongs in a controller)

These are declarative, level-triggered, and idempotent:

- **Sandbox lifecycle**: create/suspend/resume/delete the upstream `Sandbox`,
  derive its spec from a profile + overrides, set labels/annotations/lifecycle,
  enforce TTL, correct drift, report phase/conditions.
- **Profile validation**: validate `SandboxTemplate`s against the contract and
  publish defaults/status.
- **Credential provisioning**: render the Secret Manager payload and manage the
  per-developer `ExternalSecret` (and wait for sync via watch, not polling).
- **Gateway key lifecycle**: issue/refresh/revoke the per-sandbox key
  (Secret Manager + ConfigMap + ExternalSecret), with owner references.
- **Presets bundle**: render/refresh the per-sandbox bundle ConfigMap.
- **Orphan cleanup**: delete keys/secrets/conversations whose sandbox is gone
  (owner references + GC where possible; a controller for the rest).
- **TTL expiry**: delete sandboxes past `shutdownTime` (the upstream controller
  already does this via `shutdownPolicy: Delete`, but the operator should
  observe and report it).

### 7.2 Data-plane / request-serving (stays a workload the operator deploys)

These handle live request traffic and must not be reconciled per request:

- The ConnectRPC API server (`SandboxService`, `ConversationService`,
  `PresetService`, `TeamService`, `FeedbackService`).
- The OpenAI/Anthropic-compatible `/v1` endpoints and agent chat streaming.
- The embedded UI.
- The A2A gateway (public + peer listeners, task engine, streaming).
- The memory/skills proxies and the memory distiller.
- The telemetry readout.
- The feedback submission/attachment serving.
- The sandbox pod itself (agent adapter), sandbox-router, agentgateway.
- The `key-sweeper` CronJob (or a controller; see §9).

The operator **deploys and manages** these workloads (Deployment, Service,
ConfigMap, ServiceAccount, RBAC, NetworkPolicy, PDB) but does not route their
traffic through reconciliation.

---

## 8. Failure-handling paths

| Path | Behavior | File |
| --- | --- | --- |
| Create validation | All rejections before first write; `INVALID_ARGUMENT` with field violations | `internal/server/create.go` L30–170, `validate.go` |
| Idempotent create | Same `(owner, requestID)` returns existing sandbox | `create.go` L48–52, L255–267 |
| Sandbox cap | `RESOURCE_EXHAUSTED` when at limit | `create.go` L54–60 |
| Unknown profile | `INVALID_ARGUMENT` | `create.go` L62–68 |
| Misconfigured template | `FAILED_PRECONDITION` | `create.go` L165–167 |
| Credential write/sync failure | `UNAVAILABLE`; nothing created | `create.go` L172–183 |
| Gateway key failure | Discard key; `UNAVAILABLE` | `create.go` L189–204 |
| Ambiguous sandbox create | Keep key if the object may exist | `create.go` L226–236 |
| ExternalSecret sync timeout | `ErrSyncTimeout` → `UNAVAILABLE` | `secrets/externalsecret.go` L254–278 |
| Delete key cleanup failure | Logged; sweep cleans up later | `lifecycle.go` L171–190 |
| Resume preset refresh failure | Logged; resume proceeds | `lifecycle.go` L231–306 |
| Team lookup failure | Fail closed (no default team) | `server.go` L158–171 |
| Okta lookup failure | Fail closed | `team/service.go`, `okta/` |
| Key sweep list failure | Skip sweep (never delete on empty set) | `keysweep/reaper.go` L96–100, `live.go` |
| Key sweep grace | Don't delete keys younger than grace | `keysweep/` |
| Conversation reaper | Advisory lock; orphan grace | `conversation/reaper.go` |
| A2A task failure | State machine; heartbeat; reaper | `a2a/engine.go`, `a2a/reaper.go` |
| Feedback upload failure | Roll back uploaded attachments | `feedback/service.go` L169–238 |
| Feedback GitHub ambiguous | Keep attachments | `feedback/service.go` L217–220 |
| API-key usage flush failure | Keep pending for next flush | `apikey/apikey.go` L277–304 |
| Auth failure | `UNAUTHENTICATED`; unsigned headers ignored | `server/auth.go`, `iap/verify.go` |

---

## 9. Implicit, untested, ambiguous, or apparently buggy behavior

1. **Single-replica assumption.** `internal/server/server.go` L108–110: "It
   assumes a single replica: the per-developer lock below is the only thing
   serializing Secret Manager writes and the sandbox cap check." The Helm chart
   pins `replicaCount: 1`. The cap check and key issuance are racy across
   replicas. An operator should use optimistic concurrency / status, not an
   in-process mutex.
2. **Blocking waits in request paths.** `secrets.Syncer.wait` polls every 1s for
   up to 30s (`externalsecret.go` L254–278); `a2a.ensureReady` polls with
   `time.After` (`engine.go` L899–936). These are exactly the long blocking
   calls the operator must replace with watches/`RequeueAfter`.
3. **In-memory state lost on restart.** API-key usage counters
   (`apikey/apikey.go`), feedback dedup/rate limits (`feedback/service.go`),
   Okta cache (`okta/client.go`), A2A active tasks/notifier (`a2a/engine.go`),
   memory distiller queue (`memory/distill.go`). Documented but worth noting.
4. **Legacy per-user gateway keys.** `gatewaykey.Manager.Ensure` (per-user) is
   still present; sandboxes created before per-sandbox keys read the owner's
   `agw-key-*` Secret. `Backfill` refreshes metadata. The operator must preserve
   this compatibility or migrate it.
5. **`findByRequestID` returns the first match** (`create.go` L255–267); if
   duplicates exist, the choice is non-deterministic.
6. **Display-name collisions.** `pickDisplayName` retries 8 times then returns
   the last candidate (`create.go` L289–306); a collision is possible.
7. **`Sandbox` name is random and never reused** (`server.go` L205–215); a
   deleted sandbox cannot be recreated under the same name.
8. **Resume does not extend the lifetime** (`lifecycle.go` L65–70); documented.
9. **`a2a` forces conversations on** (`a2a/config/config.go`
   `applyConversationDefaults` sets `v.Enable = true`).
10. **`Sandbox` is the only record of running sandboxes**; there is no
    control-plane database. The operator's CRD becomes the record.
11. **`Sandbox` `failedPodPolicy` default** is `Recreate` in config but the
    upstream default is `Retain`; `Build` only sets it when non-empty.
12. **`Build` removes `ANTHROPIC_API_KEY`** from the template to avoid a second
    credential (`build.go` L252–255).
13. **`SetMCPServersEnv`** updates `FUBOTIC_MCP_SERVERS` on resume
    (`build.go` L466–484); the pod spec is otherwise immutable.
14. **`Sandbox` `shutdownPolicy` is always `Delete`** (`build.go` L355).
15. **`e2e` build seams** replace Secret Manager, External Secrets, GCS, and
    IAP/JWKS with in-process fakes (`internal/secrets/*_e2e.go`,
    `cmd/sandbox-controlplane/backends_e2e.go`); the production build rejects an
    `e2e` config (`config.go` L747–752).
16. **`key-sweeper` cannot read secret versions** and deletes by id/age
    (`cmd/key-sweeper/main.go`); it fails if it cannot list sandboxes.
17. **`compat` only forwards text turns**; images and tool-role messages are
    rejected (`internal/compat/`).
18. **`/v1/` skips IAP** and authenticates with API keys; whatever fronts the
    service must let `/v1/` through (`README.md`).
19. **`Sandbox` `operatingMode` is the only suspend/resume mechanism**; the
    upstream controller keeps the workspace volume.
20. **`Sandbox` `credentials` volume is mounted into the pod but not the agent
    container** (`build.go` L211–213); the agent reaches MCP through the in-pod
    proxy.

---

## 10. What fits the operator pattern poorly

Stated plainly:

1. **Conversations, presets, A2A tasks, API keys, teams, feedback** are
   user-created, high-write, request-serving data. Modeling them as CRDs would
   put request traffic through etcd and reconcile loops. They should stay in
   Postgres/ConfigMaps/GCS behind the request-serving workload. The operator
   may expose *declarative* subsets (e.g., a `Preset` CRD for org-managed
   presets) but must not move per-turn writes into reconciliation.
2. **Agent chat streaming** is a long-lived, per-request data path. It must
   stay a normal HTTP handler, never a reconcile.
3. **The per-developer `keyedMutex` and single-replica assumption** are
   anti-patterns for an operator. Replace with optimistic concurrency, status
   conditions, and idempotent external calls.
4. **Secret Manager is write-only** in the control plane; the operator cannot
   read a key back. Key issuance must be idempotent by name and tolerate
   "already exists" without reading. Deletion is out of band (CronJob or a
   controller with delete permission).
5. **The upstream `Sandbox` CRD already exists** (`agents.x-k8s.io`). The
   operator should wrap it (a new CRD that reconciles into it) rather than
   replace it, to preserve the upstream controller's pod/volume/TTL behavior.
6. **`ExternalSecret` sync is asynchronous**; the operator must watch it and
   requeue, not block. The `Sandbox` must not be created before the key Secret
   exists (the pod reads it via `secretKeyRef`).
7. **TTL expiry** is already handled by the upstream controller
   (`shutdownPolicy: Delete`); the operator should observe, not duplicate.
8. **In-memory caches and counters** (Okta, API-key usage, feedback dedup) do
   not belong in a controller; keep them in the workload.
9. **The `key-sweeper` CronJob** is a batch job, not a controller; it can stay a
   CronJob or become a controller with owner references + GC.
10. **The A2A gateway's in-memory task engine** is a request-serving component;
    it stays a Deployment, not a CRD.

---

## 11. Externally observable behavior to preserve

- **ConnectRPC API**: `SandboxService` (Create/Get/List/Suspend/Resume/Delete/
  ListProfiles/CreateApiKey/ListApiKeys/DeleteApiKey/SendAgentMessage),
  `ConversationService`, `PresetService`, `TeamService`, `FeedbackService`
  (`proto/sandbox/v1/*.proto`).
- **Compat endpoints**: `/v1/models`, `/v1/models/{id}`,
  `/v1/chat/completions`, `/v1/messages`, `/v1/messages/count_tokens`.
- **A2A 1.0 gateway**: public + peer listeners, agent cards, tasks, streaming.
- **UI**: embedded Svelte app at `/`.
- **Memory/skills proxies**: `/api/memory/*`, `/api/skills/*`.
- **Telemetry readout**: `/api/sandboxes/{name}/telemetry`, `/activity`.
- **Feedback**: `SubmitFeedback`, attachment serving.
- **Key sweeps**: in-process reaper + `key-sweeper` CronJob.
- **CLIs**: `rex-connect`, `fubotic-acp` (served from `/downloads/`).
- **Auth**: IAP JWT / Google ID token; `/healthz` unauthenticated; `/v1/`
  API-key auth.
- **Sandbox semantics**: profile contract, overrides, credentials, gateway
  keys, tokens, suspend/resume, TTL, phase mapping.

---

## 12. Test inventory (to port where applicable)

400 test functions across 66 files. The most relevant to the operator:

- `internal/sandbox/build_test.go` — template contract, env injection,
  overrides, lifecycle, labels/annotations.
- `internal/sandbox/displayname_test.go` — display-name rules.
- `internal/server/server_test.go` — create/lifecycle, idempotency, cap,
  credentials reuse, gateway MCP, key failure/discard, display names, resume.
- `internal/server/agentchat_test.go` — chat through router, token scoping,
  refusals, models, compat end-to-end, distillation.
- `internal/server/conversations_test.go` — turn storage, replay, dedup,
  disconnect, cancel, isolation, limits.
- `internal/server/presets_test.go` — preset attach/resume/delete.
- `internal/server/team_key_test.go` — team stamping on gateway keys.
- `internal/gatewaykey/*_test.go` — issue/refresh/revoke/sweep/backfill.
- `internal/secrets/*_test.go` — payload, ExternalSecret, sandbox key.
- `internal/token/mint_test.go` — token minting/verification.
- `internal/apikey/apikey_test.go` — create/list/delete/authenticate/usage.
- `internal/conversation/*_test.go` — store contract, service, reaper.
- `internal/preset/*_test.go` — store contract, service.
- `internal/keysweep/keysweep_test.go` — reaper, live set, Secret Manager.
- `internal/a2a/*_test.go` — engine, server, store, peer, upstream, UI.
- `internal/feedback/*_test.go` — service, storage, GitHub, image.
- `internal/okta/*_test.go`, `internal/team/*_test.go` — Okta, teams.
- `internal/sandboxtelemetry/*_test.go` — handler, Loki parsing.
- `internal/compat/*_test.go` — compat endpoints, gateway.
- `internal/iap/verify_test.go`, `internal/identity/identity_test.go` — auth,
  identity derivation.
- `cmd/*/main_test.go` — CLI flag parsing, key-sweeper, rex-connect, ACP.

---

## 13. Questions carried into the design phase (resolved in DESIGN.md)

1. **CRD granularity.** Resolved: `Kennel` (wrapping the upstream `Sandbox`),
   `Profile`, `GatewayKey`, `ApiKey`, `Team`, `TeamMembership`, `Preset`.
2. **Conversation/preset/A2A storage.** Resolved: conversations and A2A tasks
   stay in Postgres; presets and teams are CRDs.
3. **Per-user gateway keys.** Resolved: modeled as `GatewayKey` `kind: user` /
   `proxy`; this is a greenfield project, so there is no legacy data to migrate.
4. **Key sweep.** Resolved: `GatewayKey` finalizers are primary; the CronJob is
   optional defense-in-depth.
5. **Secret deletion.** Resolved: the operator is granted delete through a
   pluggable `SecretsBackend` (Secret Manager, OpenBao, Vault).
6. **Single-replica assumption.** Resolved: removed; optimistic concurrency and
   status replace the in-process mutex.
7. **e2e seams.** Resolved: keep the `-tags e2e` fakes for envtest/kind.

**Scope note:** this is a separate project modeled on fubotic's externally
observable behavior. It does not migrate fubotic's data or adopt its existing
objects.
