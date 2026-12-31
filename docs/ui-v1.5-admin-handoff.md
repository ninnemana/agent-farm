# v1.5 / Admin Screens Handoff — Presets, Activity & Health, and Teams & Users

This handoff specifies the deferred **v1.5 and Admin** Web UI screens for **Agent Farm**, aligned with `design-system/agent-farm/MASTER.md`, `.impeccable/design-full.md`, and the Option B monorepo (`ui/`). All three screens are currently gated behind backend proto/RPC additions (Step 2+) and show placeholder toast notices in `ui/apps/web/src/App.tsx`.

---

## 1. Platform & RBAC Boundaries

| Route | View | Desktop Web | Mobile Web | Native iOS | Required RBAC |
|---|---|---|---|---|---|
| `/presets` | Presets (Personas, Skills, Guardrails) | Full | Read + Quick Edit | Deferred (v2) | Owner / Team Editor |
| `/health` | Activity & Health | Full | Summary | Summary / Push Alerts | Authenticated User (scoped to own namespace; Team Lead read-only for team; Admin cluster-wide) |
| `/admin/teams` | Teams & Users | Full | Web-Only Notice | **Web-Only** | Platform Admin only (never rendered for standard developers or read-only Team Leads) |

---

## 2. Screen Specifications & UX Rules

### 2.1 Presets (`/presets`)
- **Backend source:** Postgres-backed `PresetService` (`.impeccable/design-full.md:502`; operator reads bundles read-only when reconciling `PresetsReady` ConfigMaps).
- **Information Architecture:**
  - Segmented tab bar (3 tabs, within Miller's Law ≤4): **Personas**, **Skills**, **Guardrails**.
  - Filterable semantic `<Table>` (`56px` rows on desktop, labeled cards below `1024px`) listing: Name, UUID (`mono`, copyable), Scope (`Personal` / `Team`), Updated, and Actions (`Edit`, `Delete`).
  - **Create / Edit Drawer (`<Sheet>`, `420px`):** Progressive form with name, description, content/prompt editor (including a read-only badge when viewing the built-in **Agent Farm OpenUI Chat** preset backed by `ui/packages/openui-lib/dist/openui-system-prompt.txt`), and configured server-cap validation (`presets.*` UUID caps).
  - **Delete Preset Confirmation (`<Dialog>`):** Modal confirm explicitly noting that existing running sandboxes retain their mounted ConfigMap snapshot (`PresetsReady`) while newly created sandboxes will no longer resolve the deleted UUID (`MASTER.md` §6 Destructive Action Matrix).
  - **Integration with `/new`:** Once `ListPresets` is live, replace the optional presets placeholder in `CreateSandboxView.tsx` with multi-select pickers grouped by Persona (single-select), Skills (multi-select), and Guardrails (multi-select).

### 2.2 Activity & Health (`/health`)
- **Backend source:** Observability contract (`.impeccable/design-full.md` §6.4) + Kubernetes Events + bounded Prometheus telemetry readout (`kennel_reconcile_total{result,reason}`, `kennel_dependency_stuck_seconds{dependency}`, `kennel_phase{phase}`, `namespace_terminating_seconds`, `router_auth_decisions_total{outcome}`).
- **Information Architecture:**
  - **Summary Strip (compact, semantic — not static filler):** Active vs. Stuck dependencies (`CredentialsSynced`, `GatewayKeyReady`, `PresetsReady`), Namespace Quota (`Active + Terminating / Limit`), and Stale-Data / Polling status indicator.
  - **`requestID` Lookup Bar:** Monospace input matching `^[A-Za-z0-9._:-]+$` (≤128 chars) that correlates recent Kubernetes Events, condition transitions, and an external **OpenTelemetry trace link-out** (using `lucide-react` `ExternalLink` SVG, never raw Unicode `↗`).
  - **Recent Reconcile & Router Events Table:** Timestamp (`tabular-nums`), Sandbox (`<user>/<sandbox>`), Event/Cause (`ESODown`, `BackendAuthExpired`, `SecretMissing`, `PresetsFailed`, `QuotaExceeded`, `TokenMintFailed`, `TemplateInvalid`), Redacted Message, and Copyable `requestID`.
  - **Rule:** Never fabricate metrics or embed a full OTel trace viewer in v1.5 — surface only real control-plane telemetry readout and link out by `requestID`.

### 2.3 Teams & Users (`/admin/teams` — Admin Only)
- **Backend source:** Team ConfigMaps in `agent-sandbox-system` (`TeamService`, `.impeccable/design-full.md:88-90, 503`) + cluster-scoped `User` CRs (`.impeccable/design-full.md` §3.4, §6.3) + `internal/controller/user_rbac.go`.
- **Information Architecture (2 Tabs):**
  1. **Teams Tab:**
     - Table of Teams (Name, Lead Group [read-only `agentfarm-team-lead` RBAC on member namespaces], Member Count, Budget/Quota notes).
     - Slide-over drawer to add/remove team members and update lead groups (updates Team ConfigMaps; operator reconciles per-namespace RoleBindings).
     - Explicitly note that Team Leads have **read-only** (`get`, `list`, `watch`) access on member Kennels and `pods/log` (`user_rbac.go:148-167`), never Secrets and never `Delete Sandbox`.
  2. **Users & Namespaces Tab:**
     - Table of `User` CRs: Email (`User.spec.email`), Display Name, Team, Namespace (`u-<32-hex>`, copyable), Conditions (`NamespaceReady`, `NamespaceTerminating`, `Ready`), Active/Terminating Sandboxes, and Actions (`View Team Sandboxes` → `/sandboxes/:namespace/:sandboxId`, `Delete User`, `Force-Delete User`).
     - **`NamespaceTerminating` Triage Drawer:** Whenever `NamespaceTerminating=True`, render the exact blocking finalizers/Kennels list and `namespace_terminating_seconds` duration.
     - **Delete User Confirmation (`<Dialog>`):** Type `User.spec.email` (or `u-<hash>`), dry-run listing active sandboxes & namespace resources, and grace-period explanation.
     - **Audited Force-Delete User Confirmation (`<Dialog>` — Admin Only):**
       1. Require inspecting the live `NamespaceTerminating` blocking finalizers/Kennels list first.
       2. Require typing `User.spec.email` (or `u-<hash>`) AND checking an explicit orphan-resource acknowledgment checkbox.
       3. Warn that force-delete bypasses finalizers using **`agentfarm.dev/force: "true"`** *(implemented `v1alpha1` constant in `internal/controller/gatewaykey.go:44` and `user_rbac.go:62`; reconcile against `.impeccable/design-full.md`'s `agentfarm.dev/force-delete` before shipping `ForceDeleteUser`)*.
       4. After execution, render the emitted **orphan audit event list** directly in the UI so the admin can verify orphan-sweeper cleanup.

---

## 3. Required Protobuf & Backend Contracts (`proto/agentfarm/v1/controlplane.proto`)

Before wiring live data into these 3 routes, add the following services/RPCs (all fail-closed behind `RequireAuth` + SAR/Admin RBAC checks):

1. **`PresetService`:**
   - `ListPresets(scope, kind)` → `repeated PresetSummary` (`id`, `kind`: `persona|skill|guardrail`, `name`, `description`, `scope`, `updated_at`)
   - `GetPreset(id)` → `PresetDetail` (`content`)
   - `CreatePreset` / `UpdatePreset` / `DeletePreset`
2. **`HealthService` (or `TelemetryService`):**
   - `GetActivitySummary()` → quota counts, stuck dependency counts, recent `ReconcileEvent` list (with `request_id`, `sandbox_name`, `namespace`, `reason`, `redacted_message`, `timestamp`)
   - `LookupRequestID(request_id)` → matching events + configured OTel trace URL template
3. **`TeamService` & `UserAdminService` (Admin-gated):**
   - `ListTeams`, `UpdateTeamMembership`, `UpdateTeamLeads`
   - `ListUsers` → `repeated UserSummary` (`name` [`u-<32-hex>`], `email`, `display_name`, `team`, `conditions`, `terminating_seconds`, `blocking_kennels`, `blocking_finalizers`)
   - `DeleteUser(namespace, dry_run)`
   - `ForceDeleteUser(namespace, acknowledge_orphans)` → `repeated string orphaned_resources` + audit event ref

---

## 4. Implementation Checklist (Design System & Routing)

When implementing these screens inside `ui/apps/web`:
1. Add `/presets`, `/health`, and `/admin/teams` cases to `ui/apps/web/src/router.ts` and `ui/apps/web/src/router.test.ts`.
2. Lazy-load each view via `React.lazy` + `<Suspense>` in `ui/apps/web/src/App.tsx` so the initial bundle stays under `420 kB`.
3. Follow `design-system/agent-farm/MASTER.md` strictly:
   - Use semantic `--af-*` / Tailwind `@theme inline` tokens (dark `--af-primary`/`--af-destructive` fill-only; `--af-link` and `--af-status-failed` for dark foreground text).
   - Pair all status badges with distinct `14px` `lucide-react` SVGs (`aria-hidden="true"`).
   - Never pre-disable form submit buttons; render focusable `role="alert"` Error Summaries preserving user inputs.
   - Keep `/admin/teams` gated to Admin RBAC and render a clean "Desktop Web Only" notice on narrow mobile screens (`< 768px`).
   - Maintain strict `'self'` CSP (zero inline scripts/styles, zero CDN links).
