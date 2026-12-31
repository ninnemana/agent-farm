# Agent Farm — Design System Master File

> **LOGIC:** When building a specific page, first check `design-system/agent-farm/pages/[page-name].md`.
> If that file exists, its rules **override** this Master file.
> Otherwise, follow the rules below.

---

**Project:** Agent Farm Web UI (with Option B shared token & protobuf architecture for native iOS)
**Authoritative Backend Spec:** `.impeccable/design-full.md` (full Kennel operator specification; summary in `DESIGN.md`), `proto/agentfarm/v1/controlplane.proto`, and implemented `v1alpha1` Go contracts (`api/v1alpha1/`, `internal/controlplane/`, `internal/controller/`, `internal/webhook/`) *(greenfield Agent Farm using Okta auth; `fubotic/` is legacy reference only)*
**Web Stack:** React + TypeScript + Vite + Tailwind CSS v4 + shadcn/ui (Radix) + TanStack Table + TanStack Query + ConnectRPC (`@connectrpc/connect` + `@connectrpc/connect-web`)
**Token Source of Truth:** `design-system/agent-farm/tokens.json` (W3C DTCG 2023 draft; compiled via **Terrazzo** with native `$extensions.mode` into Web `dist/tokens.css`; `@terrazzo/plugin-swift` emits iOS `.xcassets` Color Sets while a custom Terrazzo Swift plugin emits `Font`/`CGFloat`/`Capsule` extensions from `$extensions["com.agentfarm.ios"]`)
**Design Dials:** Variance `4/10` (Balanced / Minimal) | Motion `3/10` (Subtle) | Density `8/10` (Dense / Operate Console)

---

## 1. Monorepo Architecture (Option B)

```text
ui/
├── packages/
│   ├── tokens/               # tokens.json + terrazzo.config.ts -> dist/tokens.css (Web) + SwiftUI assets (iOS)
│   │                         # Hand-maintained: shadcn-bridge.css (aliases only), base.css (@layer base)
│   ├── openui-lib/           # Curated Agent Farm OpenUI component library (@openuidev/react-lang + @openuidev/lang-core)
│   │                         # Generates openui.spec.json & Go/Preset system prompt for self-hosted Chat Generative UI
│   └── core/                 # Web TypeScript core: ConnectRPC clients (@bufbuild/protobuf + @connectrpc/connect-web),
│                             # Zod CEL validators, TanStack Query hooks, condition presenters, in-memory token store
└── apps/
    ├── web/                  # React + Vite + Tailwind v4 + shadcn/ui (builds static dist/ for go:embed)
    └── ios/                  # Future native SwiftUI companion app (OpenUI Swift package + Terrazzo tokens)
```

### §1.1 Scaffolding, Auth, Terrazzo & CSP Runtime Contract
- **Workspaces & Codegen:** npm workspaces (`ui/package.json`, Node 22+ LTS), `buf` (`buf.gen.yaml` running `@bufbuild/protoc-gen-es` → `@bufbuild/protobuf` schemas consumed by `@connectrpc/connect` + `@connectrpc/connect-web` in `ui/packages/core/src/gen`, and `connect-swift` for `ui/apps/ios`), Vite static production build embedded via `go:embed` in `internal/controlplane/web/dist`. See `docs/ui-step2-handoff.md` (Step 2 backend/ConnectRPC/BFF/embed handoff) and `docs/ui-v1.5-admin-handoff.md` (v1.5 Presets, Health & Admin Teams handoff).
- **Terrazzo Mapping (`ui/packages/tokens/terrazzo.config.ts`):** Uses `@terrazzo/plugin-css` v2 with `exclude: ["primitive.**", "breakpoint.**", "typography.**"]`, `variableName` stripping `semantic.color.` / `layout.` and prefixing `--af-` (mapping `zIndex.*` → `--af-z-*`), and v2 `permutations` (`input: { tzMode: "light" }` → `:root { ... }`; `input: { tzMode: "dark" }` → `@media (prefers-color-scheme: dark) { :root:not(.light) { ... } }` and `.dark { ... }`). `base.css` owns `color-scheme` declarations.
- **Web Okta Auth Transport:** `sandbox-controlplane` serves an OIDC BFF session using an `HttpOnly; Secure; SameSite=Lax` cookie plus a double-submit CSRF header on mutating ConnectRPC calls (`apps/web` never touches raw Okta refresh tokens in JS). On `401`, display a global persistent **Session Expired** banner with an explicit re-authenticate action that preserves in-progress form state. On native iOS, Okta OIDC session tokens live in iOS Keychain (`kSecAttrAccessibleWhenUnlockedThisDeviceOnly`).
- **Strict Self-Hosted CSP:** Production serves `default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`. Bundle all JS, CSS, `lucide-react` SVGs, and WOFF2 fonts (`@fontsource-variable/ibm-plex-sans`, `@fontsource-variable/jetbrains-mono`, `font-display: swap`) locally. Zero static HTML `style="..."` attributes and zero `<style>` tag injection in production (`style-src 'self'` permits runtime CSSOM `element.style.*` positioning used by Radix Popover/Tooltip/DropdownMenu; Vite dev HMR uses a dev-only CSP header).
- **Zero Secret Persistence:** Minted Scoped-Token v2 tokens live strictly in an in-memory `Map` (cleared on reload/expiry on Web, and on background/expiry on iOS). API key secrets are rendered once in a copy-and-confirm dialog.

### Cross-Platform Sharing Boundary (Web vs Native SwiftUI iOS)
- **Shared between Web and Native SwiftUI iOS:** (1) `packages/tokens` (`tokens.json` compiled via Terrazzo to CSS + SwiftUI) and (2) `proto/agentfarm/v1/*.proto` (`@bufbuild/protoc-gen-es` + `connect-swift`).
- **Web-only (unless iOS adopts Expo/RN):** `packages/core` TypeScript hooks/stores are consumed by `apps/web` (native SwiftUI cannot import TypeScript).

### Identity & Scoped Sandbox References
- Primary UI noun is **Sandbox** (`Kennel CR` technical metadata lives inside Diagnostics / Technical Details disclosures).
- Users choose their own readable DNS-1123 **Sandbox ID** (e.g., `test-project`, unique within their own namespace — never forced to reference a random `sb-abc123def456` hash). `<sandbox-id>` becomes `Kennel.metadata.name` (the client-supplied idempotency key) and the destructive confirmation string. Optional `spec.displayName` (1–64 chars, no double spaces) renders as display title when set, falling back cleanly to `<sandbox-id>`.
- **`<user-id>` is strictly a UI display handle** (e.g., `User.spec.email` or its local-part, falling back to `User.metadata.name` `u-<32-hex>`). Multi-user UI labels qualify sandboxes as **`<user-id>/<sandbox-id>`** (`john/test-project` vs `jim/test-project`), while **all router URLs (`/sandbox/<namespace>/<sandbox-id>/<port>/`), Kubernetes objects, and ConnectRPC requests (`MintTokenRequest`, `ResumeSandboxRequest`) address `u-<32-hex>/<sandbox-id>`** (`.impeccable/design-full.md:85, 183, 373`).
- Web routes provide `/sandboxes/:sandboxId` as a self-namespace shortcut and **`/sandboxes/:namespace/:sandboxId`** for cross-user Team-Lead (**read-only** per `user_rbac.go:148-167`) and Admin views.

### Four-Mode MCP Credentials UX (`.impeccable/design-full.md` §4.1 & `v1alpha1` Mapping)
- `/new` offers four explicit credential choices:
  0. **No MCP credentials** *(omits `spec.credentials` when `mcpServerNames` is empty — lets users without `user-credentials` launch plain sandboxes)*
  1. **Reuse stored credentials** *(default when prior stored credentials exist)*
  2. **Reference existing backend secret path** *(multi-backend `secretmanager | openbao | vault` + custom path; **feature-flagged off in `v1alpha1`**)*
  3. **Write new credentials** *(write-only form; warns clearly that the control plane creates/versions credentials at `teams/<team>/users/<hash>/mcp` and replaces the active stored set; **gated on `WriteMCPCredentials` RPC in §2.1**)*
- **`v1alpha1` `CredentialsSpec` field mapping (`api/v1alpha1/kennel_types.go:37-58`, `internal/controller/secrets.go:48, 82-89, 165-169`):** Implemented `v1alpha1` uses hyphenated `backend: "secret-manager"`, `secretRef: "user-credentials"` (the `UserCredentials` Secret name, NOT the backend path), and empty `backendPath` (controller-derived; user-supplied `backendPath` is rejected with `errInvalidCredentialsSource`). Feature-flag Mode 2 (`multiBackendCredentials`) and Mode 3 (`writeMcpCredentials`) independently based on server capabilities.
- `/settings` hosts per-user `UserCredentials` Secret (`user-credentials`) configuration, re-authentication for `BackendAuthExpired`, and the explicit trust notice that backend URLs are not allowlisted/validated by the operator (`.impeccable/design-full.md:343-345`).
- Direct Kubernetes `Kennel` deletion (outside control-plane `DeleteSandbox`) leaves backend MCP secrets for the orphan sweeper (`.impeccable/design-full.md:339-341`).

---

## 2. Information Architecture, Platform Boundaries & API Readiness

### Platform Capability & Route Matrix (Web vs Mobile Web vs iOS)
| Route | View | Desktop Web | Mobile Web | Native iOS | Primary Jobs |
|---|---|---|---|---|---|
| `/onboarding` | Okta Onboarding Gate | Full | Full | Full | Polls `User.status` (`NamespaceReady`, `NamespaceTerminating`, `Ready`); explains namespace & quota |
| `/` | Sandboxes Console | Full (Table + Collapsible Inspector) | Full (Cards + Sheet) | Full (Native List + Sheet) | Filter/search sandboxes (incl. `requestID`), phase filters, quick actions, diagnostics inspector |
| `/new` | Create Sandbox | Full (Progressive Disclosure) | Simplified | Quick Launch from Profile | Valid `SandboxTemplate` profile, user-chosen `<sandbox-id>`, repo/ref, presets, Gateway MCP, credentials, `failedPodPolicy`, `deletionPolicy`, `shutdownTime`, overrides |
| `/sandboxes/:sandboxId` & `/sandboxes/:namespace/:sandboxId` | Sandbox Workspace | Full (4 Tabs; Team Lead read-only) | Full (4 Tabs) | Companion (Chat / Why / Lifecycle) | **Chat** (`/v1` text-only, gated on `Ready`), **Connect Clients**, **Diagnostics (`Why`)**, **Spec & Overrides** |
| `/chat` | Conversations Inbox | Recent Inbox | Primary Mobile Tab | Primary iOS Tab | Cross-sandbox recent conversations list with sandbox picker |
| `/presets` | Presets | Full | Read + Quick Edit | Deferred (v2) | Personas, Skills, Guardrails (`PresetService`) |
| `/keys` | API Keys | Full | Full | View & Revoke | Manage `/v1` API keys (ConfigMaps); one-time creation secret reveal |
| `/health` | Activity & Health | Full | Summary | Summary / Push Alerts | Reconcile health, quota breakdown, `requestID` lookup / OTel link-out |
| `/admin/teams` | Teams & Users *(Admin)* | Full | Web-Only Notice | Web-Only | Team ConfigMap membership, `User` CRs, `NamespaceTerminating` blockers, audited `force-delete` |
| `/settings` | Namespace & Account | Full | Full | Full (Auth + Theme) | Namespace (`u-<32-hex>`), quota breakdown, `UserCredentials` backend setup, Light/Dark/System theme |

### §2.1 API Readiness & Proto Contract Matrix
| Status | RPC / Service | Notes & Required Additions |
|---|---|---|
| **Implemented (proto v1)** | `MintToken`, minimal `CreateSandbox`, `ResumeSandbox` | In `controlplane.proto:9-51`. Gaps: `CreateSandboxRequest` lacks `display_name`, `request_id`, structured `presets.{persona_id, skill_ids, guardrail_ids}`, `credentials.{backend, secret_ref}`, `gateway_mcp`, `overrides`, `shutdown_time`, `failed_pod_policy`, `deletion_policy`; `CreateSandboxResponse` lacks `phase`, `api_url`, `browser_url`, `expires_at_unix`; `MintTokenResponse` lacks `browser_url`; `ResumeSandboxResponse` lacks `expires_at_unix` (despite `service.go:89` returning it). |
| **Proto Gap (Required for v1 Web UI)** | `OnboardUser` / `GetUser`, `ListSandboxes` / `GetSandbox` / `UpdateSandbox` / `SuspendSandbox` / `DeleteSandbox` (+ `dry_run`), `ListProfiles`, `GetDiagnostics` (`Why`), `ConversationService` / `SendAgentMessage`, `ApiKeyService`, `UserCredentialsService` (`SetUserCredentials`, `WriteMCPCredentials`) | Must be added to `controlplane.proto` before wiring live `apps/web` routes. |
| **Proto Gap (Required for v1.5 / Admin)** | `PresetService`, `TeamService`, `UserAdminService` (`ListUsers`, `ForceDeleteUser`) | Required before enabling `/presets` and `/admin/teams`. |
| **Deferred / Out of Scope for v1** | `FeedbackService`, A2A Gateway UI, `/keys` estimated usage (pending Telemetry readout), embedded OTel trace viewer | v1 links out to external OTel/logs using copyable `requestID`; never fabricate unbacked metrics. |

### §2.2 Generative UI Chat Layer (OpenUI in v1 — Self-Hosted Direct Provider)
- **Scope:** Strictly scoped to the assistant message renderer inside the Sandbox Workspace **Chat** tab and `/chat` inbox. All deterministic Operate screens (Sandboxes table, `/new`, `Why` Inspector, API Keys, Presets, Admin, Settings) remain hand-crafted React + Tailwind v4 + shadcn/ui.
- **Self-Hosted Direct-Provider Mode (`openui/references/direct-provider.md`):** Inference stays inside Agent Farm's own `llm/agentgateway` + per-sandbox `GatewayKey` and Postgres `ConversationService` — **zero** `THESYS_API_KEY`, **zero** external OpenUI Cloud requests, preserving strict `'self'` CSP. *(Tradeoff: no OpenUI Cloud streaming Autofix; `@openuidev/react-lang` gracefully drops only malformed nodes and falls back cleanly to plain text via `parseMessage(text).content` for non-UI replies.)*
- **Curated Component Library (`ui/packages/openui-lib`):** Defines a focused Agent Farm ops/coding vocabulary using `defineComponent` + `createLibrary` + `defineAction` (`Stack`, `TextBlock`, `Callout`, `KeyValueList`, `StatusList`, `DataTable`, `CodeBlock`, `ActionRow`, `CopyToClipboard`), styled exclusively with `--af-*` semantic tokens (zero stock `@openuidev/react-ui` theme drift).
- **Spec & System Prompt Pipeline:** Run `npx @openuidev/cli@latest generate` to emit `openui.spec.json` and build-time `generateSystemPrompt(...)` output (`dist/openui-system-prompt.txt`) that `sandbox-controlplane` or an Agent Farm Preset injects as the system prompt.
- **Native iOS Parity:** Future `ui/apps/ios` links the `OpenUI` Swift package (`>= 1.3.0`, iOS 17+) and registers SwiftUI `@OpenUIComponent` counterparts matching the exact same `openui.spec.json` contract so the same streaming OpenUI Lang replies render natively on both Web and iOS.

### Responsive Breakpoints
- **Wide Desktop (`>= 1280px`):** Permanent 3-pane layout — collapsible left sidebar (`224px` expanded; auto-collapses to `56px` icon rail with hover/focus tooltips & manual expand toggle while the `360px` Inspector is open so all 6 table columns stay visible with `0px` horizontal overflow) + `48px` sticky utility bar (`Cmd+K`, Okta user chip, theme toggle).
- **Compact Desktop (`1024px–1279px`):** `56px` rail + full-width 6-column table (`0px` horizontal overflow); Inspector opens as a `360px` slide-over overlay drawer (`z-index: 40`, `Esc` / backdrop dismiss + focus restoration).
- **Tablet (`768px–1023px`):** Compact nav + slide-over drawer; stacked labeled cards activate at `<= 860px` (guaranteeing `0px` horizontal table overflow at `768px`); `>= 44×44px` touch targets across all buttons, inputs, links, menu items, and row selectors.
- **Mobile / iOS (`< 768px`):** Bottom tab bar with **4 tabs** (`Sandboxes`, `Chat` [`/chat`], `Keys`, `More`), stacked card rows with visible field labels (`Profile`, `Phase`, `Repository`, `Auto-Deletes`), `>= 44×44px` touch targets, `16px` minimum input font size, `scroll-padding-top: 120px`.

---

## 3. Color System (Light & Dark — Verified WCAG 2.1 AA)

Both themes are first-class (`:root`, `@media (prefers-color-scheme: dark) { :root:not(.light) }`, and `.dark`). **Dark-mode fill-only rule:** `--af-primary` (`#2563EB`) and `--af-destructive` (`#DC2626`) stay saturated in Dark mode solely for `#FFFFFF` button contrast (`5.17:1` / `4.83:1`); never use them as foreground text on dark surfaces — use `--af-link` (`#60A5FA`, `6.98:1`) for accent text/links and `--af-status-failed` (`#F87171`, `6.41:1`) for error text.

| Role | Light | Dark | CSS Variable | Contrast / Rule |
|---|---|---|---|---|
| Background (Canvas) | `#F8FAFC` | `#090D16` | `--af-background` | Page canvas |
| Surface (Workspace / Table / Inspector) | `#FFFFFF` | `#111827` | `--af-surface` | Primary content layer |
| Surface Chrome (Sidebar & User Chips) | `#F4F6FA` | `#0D1320` | `--af-surface-chrome` | Secondary neutral chrome layer (`operate.md`; topbar uses `--af-surface`) |
| Surface Subtle (Table Header / Hover) | `#F1F5F9` | `#1A2234` | `--af-surface-subtle` | Distinct from selected row |
| Row Selected | `#EFF6FF` | `#172540` | `--af-row-selected` | Tinted selection fill + `--af-ring` border; keep `--af-foreground` text |
| Foreground (Primary Text) | `#0F172A` | `#F8FAFC` | `--af-foreground` | Light `17.85:1` / Dark `16.96:1` on surface |
| Muted Foreground / Placeholder | `#475569` | `#94A3B8` | `--af-muted-foreground` | Light `7.58:1` / Dark `6.92:1` on surface |
| Border (Decorative Dividers) | `#E2E8F0` | `#263144` | `--af-border` | Decorative structural hairlines only |
| Border Strong (Interactive Controls) | `#78869B` | `#64748B` | `--af-border-strong` (`--input`) | WCAG 1.4.11: Light `3.70:1` / Dark `3.73:1` on surface |
| Primary Fill / Hover | `#2563EB` / `#1D4ED8` | `#2563EB` / `#1D4ED8` | `--af-primary` / `--af-primary-hover` | `5.17:1` / `6.70:1` with `#FFFFFF` (`fill-only` in Dark) |
| Foreground Link / Accent Text | `#2563EB` | `#60A5FA` | `--af-link` | Light `5.17:1` / Dark `6.98:1` on surface |
| Secondary / On Secondary | `#F1F5F9` / `#0F172A` | `#1E293B` / `#F8FAFC` | `--af-secondary` / `--af-on-secondary` | Light `16.30:1` / Dark `13.98:1` |
| Destructive Fill / Hover | `#DC2626` / `#B91C1C` | `#DC2626` / `#B91C1C` | `--af-destructive` / `--af-destructive-hover` | `4.83:1` / `6.47:1` with `#FFFFFF` (`fill-only` in Dark) |
| Focus Ring | `#2563EB` | `#60A5FA` | `--af-ring` | Light `5.17:1` / Dark `6.98:1` (`2px`, `2px` offset) |

### Semantic Status Tokens & `v1alpha1` Phase Normalization
Always pair color with a **distinct `14px` SVG icon (`aria-hidden="true"`) + text label**. `ui/packages/core` normalizes the 6 `v1alpha1` `KennelPhase` values (`api/v1alpha1/kennel_types.go:175-185`) onto these 5 badges: **`Pending` → `Provisioning`** *(preserving `"Pending / WaitingForDependencies"` detail in `Why`)*; **`Deleting` or `metadata.deletionTimestamp != null` → `Terminating`**.

| Visual Badge | `v1alpha1` Phases Mapped | Light (Fg / Bg / Border) | Dark (Fg / Bg / Border) | Contrast (L / D) | Icon (`lucide-react`) |
|---|---|---|---|---|---|
| `Ready` | `Ready` | `#166534` / `#DCFCE7` / `#86EFAC` | `#4ADE80` / `#052E16` / `#166534` | `6.49:1` / `8.55:1` | `CheckCircle2` |
| `Provisioning` | `Pending`, `Provisioning` | `#92400E` / `#FEF3C7` / `#FCD34D` | `#FBBF24` / `#422006` / `#78350F` | `6.37:1` / `8.73:1` | `Loader2` |
| `Suspended` | `Suspended` | `#475569` / `#F1F5F9` / `#CBD5E1` | `#94A3B8` / `#1E293B` / `#334155` | `6.92:1` / `5.71:1` | `PauseCircle` |
| `Failed` | `Failed` | `#B91C1C` / `#FEE2E2` / `#FCA5A5` | `#F87171` / `#450A0A` / `#991B1B` | `5.30:1` / `5.84:1` | `AlertTriangle` |
| `Terminating` | `Deleting` (`deletionTimestamp != null`) | `#5B21B6` / `#EDE9FE` / `#C4B5FD` | `#C4B5FD` / `#2E1065` / `#6D28D9` | `7.57:1` / `8.25:1` | `Clock` |

### Complete Cycle-Free Tailwind CSS v4 + shadcn/ui Entry (`apps/web/src/index.css`)
`ui/packages/tokens` exports `dist/tokens.css` (Terrazzo `--af-*`), `shadcn-bridge.css` (`--background`…`--chart-5` aliases only), and `base.css` (`@layer base` chrome, `[hidden]`, reduced-motion). `apps/web/src/index.css` imports all three before declaring valid `@slot` `@custom-variant dark` and the complete `@theme inline` block:
```css
@import "tailwindcss";
@import "@agent-farm/tokens/dist/tokens.css";
@import "@agent-farm/tokens/shadcn-bridge.css";
@import "@agent-farm/tokens/base.css";

@custom-variant dark {
  &:where(.dark, .dark *) {
    @slot;
  }
  @media (prefers-color-scheme: dark) {
    &:where(:not(.light, .light *)) {
      @slot;
    }
  }
}

@theme inline {
  --color-background: var(--background);
  --color-foreground: var(--foreground);
  --color-card: var(--card);
  --color-card-foreground: var(--card-foreground);
  --color-popover: var(--popover);
  --color-popover-foreground: var(--popover-foreground);
  --color-primary: var(--primary);
  --color-primary-hover: var(--af-primary-hover);
  --color-primary-foreground: var(--primary-foreground);
  --color-secondary: var(--secondary);
  --color-secondary-foreground: var(--secondary-foreground);
  --color-muted: var(--muted);
  --color-muted-foreground: var(--muted-foreground);
  --color-accent: var(--accent);
  --color-accent-foreground: var(--accent-foreground);
  --color-destructive: var(--destructive);
  --color-destructive-hover: var(--af-destructive-hover);
  --color-destructive-foreground: var(--destructive-foreground);
  --color-border: var(--border);
  --color-border-strong: var(--af-border-strong);
  --color-input: var(--input);
  --color-ring: var(--ring);
  --color-link: var(--af-link);
  --color-surface-chrome: var(--af-surface-chrome);
  --color-row-selected: var(--af-row-selected);
  --color-sidebar: var(--sidebar);
  --color-sidebar-foreground: var(--sidebar-foreground);
  --color-sidebar-primary: var(--sidebar-primary);
  --color-sidebar-primary-foreground: var(--sidebar-primary-foreground);
  --color-sidebar-accent: var(--sidebar-accent);
  --color-sidebar-accent-foreground: var(--sidebar-accent-foreground);
  --color-sidebar-border: var(--sidebar-border);
  --color-sidebar-ring: var(--sidebar-ring);
  --color-chart-1: var(--chart-1);
  --color-chart-2: var(--chart-2);
  --color-chart-3: var(--chart-3);
  --color-chart-4: var(--chart-4);
  --color-chart-5: var(--chart-5);
  --color-status-ready: var(--af-status-ready);
  --color-status-ready-bg: var(--af-status-ready-bg);
  --color-status-ready-border: var(--af-status-ready-border);
  --color-status-provisioning: var(--af-status-provisioning);
  --color-status-provisioning-bg: var(--af-status-provisioning-bg);
  --color-status-provisioning-border: var(--af-status-provisioning-border);
  --color-status-suspended: var(--af-status-suspended);
  --color-status-suspended-bg: var(--af-status-suspended-bg);
  --color-status-suspended-border: var(--af-status-suspended-border);
  --color-status-failed: var(--af-status-failed);
  --color-status-failed-bg: var(--af-status-failed-bg);
  --color-status-failed-border: var(--af-status-failed-border);
  --color-status-terminating: var(--af-status-terminating);
  --color-status-terminating-bg: var(--af-status-terminating-bg);
  --color-status-terminating-border: var(--af-status-terminating-border);
  --shadow-popover: var(--af-shadow-popover);
  --shadow-modal: var(--af-shadow-modal);
  --radius-sm: var(--af-radius-sm);
  --radius-md: var(--af-radius-md);
  --radius-lg: var(--af-radius-lg);
  --radius-full: var(--af-radius-full);
  --breakpoint-wide: 90rem;
  --font-sans: var(--af-font-sans);
  --font-mono: var(--af-font-mono);
}
```

---

## 4. Typography & iOS Dynamic Type Mapping

- **Web:** `IBM Plex Sans` (`@fontsource-variable/ibm-plex-sans`) + `JetBrains Mono` (`@fontsource-variable/jetbrains-mono`), self-hosted WOFF2 with `font-display: swap`.
- **iOS:** Native **SF Pro** + **SF Mono** with SwiftUI Dynamic Type (`Font.TextStyle`) and `.monospacedDigit()`.
- **Floors & Tabular Numerals:** UI text `>= 12px` (`0.75rem`); monospace identifiers `>= 13px` (`0.8125rem`, with `.kbd` keycaps explicitly permitted at `12px`). Always use `tabular-nums` on quotas, counts, timestamps, and TTLs.

| Style | Token | Web Size / Ratio | Weight | iOS Dynamic Type | Usage |
|---|---|---|---|---|---|
| Page Title | `text.xl` | `20px` / `1.4` (`-0.3px`) | `600` | `.title3.weight(.semibold)` | View header (`Sandboxes`, `payments-api`) |
| Section Heading | `text.md` | `15px` / `1.467` (`-0.15px`) | `600` | `.headline` | Panel headings, inspector sections |
| Body / Table Cell | `text.sm` | `14px` / `1.429` | `400` | `.subheadline` | Table cells, forms, chat copy, primary condition/swatch labels |
| Meta / Label | `text.xs` | `12px` / `1.333` | `500` | `.caption.weight(.medium)` | Column headers, badges, timestamps |
| Code / Identifier | `text.code` | `13px` / `1.385` | `400` | `.footnote.monospaced()` | `<sandbox-id>`, `u-<32-hex>`, `requestID`, git refs |

---

## 5. Observability, `Why` Cause Taxonomy & Lifecycle Details

### `Why` Dependency Chain & Authoritative Cause Taxonomy (`.impeccable/design-full.md` §6.4)
The Inspector and **Diagnostics (`Why`)** tab render a flat, divider-separated dependency stepper:
`User Namespace` → `SandboxTemplate Contract` → `ExternalSecret / Credentials` → `GatewayKey` → `Presets ConfigMap (PresetsReady)` → `Upstream Sandbox Pod`

Each step surfaces:
- Plain-language primary label (`14px`) + secondary raw `type` · `reason` (`13px` mono) · redacted `message` · relative `lastTransitionTime`
- Reconciliation lag badge whenever `const observedGen = status.observedGeneration ?? readyCondition?.observedGeneration` is `< metadata.generation` (`Reconciling gen N → M`; handles `v1alpha1` condition-level `observedGeneration` per `kennel_controller.go:79-378`)
- `retryCount` and `lastAttemptTime` annotations when retrying
- Copyable full `requestID` with OTel/log link-out (SVG `ExternalLink` icon + request-scoped `aria-label`)
- `GatewayKey` details (`agw-sbx-<32-hex>` IDs; note that implemented `v1alpha1` populates `status.gatewayKeySecretRef` and `status.gatewayKeyConfigMapRef` directly on `Kennel` without a standalone `GatewayKey` CRD — `ui/packages/core` reads those fields directly rather than querying a `GatewayKey` CR)

| Authoritative `reason` | Source Layer | Plain-Language Diagnosis | Inline Remediation CTA |
|---|---|---|---|
| `ESODown` | Operator Condition | Cluster External Secrets Operator is unavailable; credential sync is paused. | Link to cluster status / retry check |
| `BackendAuthExpired` | Operator Condition | Secret-backend credentials (`user-credentials`) have expired. | `Re-authenticate in Settings` (`/settings`) |
| `SecretMissing` | Operator Condition | Referenced MCP secret path was not found in the backend. | `Update Credentials` |
| `PresetsFailed` / `PresetsOwnershipConflict` | Operator Condition | Presets bundle failed to resolve or conflicted with an unmanaged ConfigMap. | `Review Presets` (`/presets`) |
| `QuotaExceeded` (Admission) | Control-Plane / K8s Admission | `count/kennels.control-plane.agentfarm.dev` is full (includes `Terminating` sandboxes holding slots for up to 5 min). Surfaced on `/new` pre-check and `/` quota pill. | `Show Idle & Terminating` |
| `QuotaExceeded` (Reconcile) | Operator Condition | Namespace compute/storage `ResourceQuota` (`pods`, `requests.cpu`, `requests.memory`, or `persistentvolumeclaims`) blocked upstream `Sandbox` creation. | `Show Idle & Terminating` |
| `TokenMintFailed` | Control-Plane RPC / Event | Control plane failed to mint a Scoped-Token v2 *(operator is never in the token path)*. | `Retry Mint Token` + copy `requestID` |
| `TemplateInvalid` | Admission Webhook / Condition | Selected `SandboxTemplate` failed contract validation (names exact failing field). | `Choose Another Profile` |

### Lifecycle, TTL, `MintToken` & Chat Contracts
- **Quota accounting (`.impeccable/design-full.md:92-94`):** Quota pill breaks down `Active + Terminating / Limit` (`count/kennels.control-plane.agentfarm.dev`) and notes when a `Terminating` sandbox's finalizer (`GatewayKey` → presets `ConfigMap` & `<kennel>-mcp` `ExternalSecret` → upstream `Sandbox`, bounded 5-min timeout) holds a slot.
- **`shutdownTime`, `expiresAt` & `deletionPolicy` (`.impeccable/design-full.md:221-223`, `kennel_types.go:19-25`):** Warn clearly that reaching `shutdownTime` **automatically deletes the sandbox and workspace PVC** when `deletionPolicy: Delete` (or retains workspace if `deletionPolicy: Retain`). Highlight TTLs `< 6h` with warning color + clock icon.
- **`failedPodPolicy` (`Recreate` default / `Retain`):** Exposed in `/new` (Advanced) and `Spec & Overrides`, noting `Retain` preserves failed pods for post-mortem debugging.
- **`User` `NamespaceTerminating` (`.impeccable/design-full.md:469-470`):** `/onboarding` and `/admin/teams` render all 3 `User` conditions (`NamespaceReady`, `NamespaceTerminating`, `Ready`), showing blocking finalizers/sandboxes and termination duration before enabling admin `force-delete`.
- **Browser Sandbox-Scoped vs Route-Scoped `MintToken` (`controlplane.proto:15-27`, `service.go:353-370`):**
  - **Browser Session Bootstrap (`?token=`):** MUST invoke `MintToken(namespace, kennel_name, port=0, method="", path="")` (sandbox-scoped; sending `port > 0` with empty `method`/`path` returns `ErrInvalidArgument`). The port selector only formats the launch URL `/sandbox/<namespace>/<sandbox-id>/<port>/?token=...`.
  - **IDE / CLI / `curl` Route-Scoped Token:** Passes explicit `port`, `method`, and `path`. Display live `expires_at_unix` countdown and an explicit `"Expired — click to re-mint"` state at `0:00`.
- **Chat Tab (`.impeccable/design-full.md:505`):** Gated on `phase == Ready` (inline `Resume` CTA when `Suspended`, live progress when `Provisioning`, `Why` link when `Failed`). `/v1` `SendAgentMessage` is text-only.

---

## 6. Operational States, Validation & Destructive Action Matrix

### Operational States & Resilience
- **Empty States:** Every primary list (`/`, `/keys`, `/presets`, `/chat`, and 0 search/filter matches) renders an instructive empty state with a working primary or `Clear Filters` recovery button — never blank space.
- **Loading & Pending States:** Table skeleton rows match exact 2-line desktop row height (`56px`, `--af-table-row-height`, CLS `< 0.1`); `Suspend`/`Resume` show pending reconciliation (`observedGen < generation`) rather than faking completion.
- **Polling & Stream Resilience:** TanStack Query polls every `3s` while any visible sandbox is `Pending`/`Provisioning`/`Deleting` or `User` is onboarding, `30s` steady-state, pausing on hidden tabs. Surface a persistent **Stale data** pill if background refetches fail. Chat streams support **Stop/Abort**, partial-output retention, and retry.
- **4-Tier Error Surface Matrix:** (1) Global Persistent Banner (Okta 401, Control Plane down, `ESODown`, webhook `failurePolicy: Fail`), (2) Inline Resource Alert (Quota full, `BackendAuthExpired`, Failed diagnosis), (3) Form Validation (never pre-disable submit; validate on blur after entry or on submit; preserve all inputs; focusable `<div role="alert" tabindex="-1">` Error Summary linked to invalid fields), (4) Transient Toast (non-critical confirmations only — never auto-dismiss errors).

### Client (Zod) & Admission Validation Contract (`.impeccable/design-full.md` §3.1, §9 & `kennel_webhook.go`)
| Field | Rule | Enforcement |
|---|---|---|
| `metadata.name` (`<sandbox-id>`) | DNS-1123 label (`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`, ≤63 chars; recommend ≤51 chars for child-object label suffix headroom), unique per user | Zod + K8s API |
| `profile` | Required DNS-1123 label referencing a valid `SandboxTemplate` | Zod + Webhook |
| `displayName` | Optional, 1–64 chars, no double spaces | Zod + CRD CEL |
| `repoURL` / `gitRef` | `repoURL` matches `https://github.com/<owner>/<repo>[.git]`; `gitRef` requires `repoURL` | Zod + CRD CEL |
| `requestID` | Optional, ≤128 chars, `^[A-Za-z0-9._:-]+$` | Zod + CRD CEL |
| `shutdownTime` | RFC 3339 `date-time`; strictly in the future on create (past allowed on update to force expiry) | Zod + Webhook |
| `operatingMode` / `failedPodPolicy` / `deletionPolicy` | `Running \| Suspended`; `Recreate \| Retain`; `Delete \| Retain` | Zod + CRD CEL |
| `presets.*` | Valid UUIDs within configured server caps | Zod + Webhook |
| `credentials.mcpServerNames` | ≤16 DNS-1123 labels | Zod + CRD CEL |
| `overrides.ports` / `env` | Ports `1024–65535`, `max 32` items (`kennel_types.go:91`); env keys valid POSIX names (`IsEnvVarName`) and MUST NOT start with `ANTHROPIC_`, `OPENAI_`, `FUBOTIC_`, or **`AGENTFARM_`** (`kennel_webhook.go:163-167`) | Zod + Webhook |
| `overrides.image` | Digest-pinned (`@sha256:[0-9a-f]{64}`) in Zod; prefix checked server-side against `AllowedImagePrefixes` (**fail-closed** in `v1alpha1` `kennel_webhook.go:207-221`: empty list denies all custom images) | Zod (digest) + Webhook (prefix) |
| `overrides.resources` / `workspace` / `shmSize` / `command` / `args` / `gatewayMCP.servers` | `v1alpha1` bounds: `maxCPU=4`, `maxMemory=8Gi`, `maxWorkspace=20Gi`, `maxShm=2Gi`, `cpu`/`memory` keys only, no `claims` (`kennel_webhook.go:168-178, 243-272`); `failurePolicy: Fail` outage triggers Global Banner | Zod (bounds) + Webhook |

### Destructive Action Matrix (`.impeccable/design-full.md` §6.5 & `user_rbac.go`)
| Action | RBAC | Confirmation Input | Dry-Run, Grace Period & Impact Preview | Post-Action Feedback |
|---|---|---|---|---|
| **Delete Sandbox** | **Owner** *(Team Leads are read-only per `user_rbac.go:148-167`; cluster Admins via admin break-glass only)* | Type `<sandbox-id>` | Lists upstream `Sandbox`, workspace PVC (per `deletionPolicy`), `GatewayKey` Secret + `llm` ConfigMap, `<sandbox>-mcp` ExternalSecret, Postgres conversations, and warns that control-plane `DeleteSandbox` also deletes the backend MCP secret at `teams/<team>/users/<hash>/mcp`; notes grace period & 5-min finalizer quota window | Row transitions to `Terminating` with live countdown |
| **Revoke API Key** | Owner | Modal confirm (key name/prefix) | Warns active `/v1` clients immediately receive `401` | Removes row + confirmation toast |
| **Delete Preset** | Owner / Editor | Modal confirm | Notes running sandboxes keep snapshot; new launches affected | Removes row |
| **Delete User** | Admin | Type `User.spec.email` (or `u-<hash>`) | Lists active sandboxes, namespace resources, and grace period before namespace removal | Transitions to `NamespaceTerminating` |
| **Force-Delete User** | Admin Only | Inspect `NamespaceTerminating` blockers + type `User.spec.email` (or `u-<hash>`) + check orphan acknowledgment | Explicit warning that force-delete bypasses finalizers *(implemented `v1alpha1` constant is **`agentfarm.dev/force: "true"`** in `gatewaykey.go:44` / `user_rbac.go:62`; reconcile against `.impeccable/design-full.md`'s `agentfarm.dev/force-delete` before wiring `ForceDeleteUser`)* | Renders emitted **orphan audit event list** for sweeper verification |

---

## 7. Spacing, Radii, Controls & Pre-Delivery Checklist

- **Spacing (`4px` grid):** `--af-space-xs` (`2px`), `sm` (`4px`), `md` (`8px`), `lg` (`12px`), `xl` (`16px`), `2xl` (`24px`), `3xl` (`32px`).
- **Control Heights:** Uniform `--af-control-height-md: 32px` on desktop buttons, inputs, and search triggers (`28px` compact row actions); `>= 44×44px` on `< 1024px` and `(pointer: coarse)` across buttons, inputs, links, row selectors, and radios.
- **Elevation & Motion:** Crisp `1px solid var(--af-border)` structural panels; zero nested cards; `--af-shadow-popover` / `--af-shadow-modal` on overlays only (never border + shadow together on a static card); `150ms` / `200ms` transitions (`[0.2, 0, 0, 1]`) with full `prefers-reduced-motion` suppression.

### Pre-Delivery Checklist
- [ ] All Light (`:root`) and Dark (`prefers-color-scheme: dark` + `.dark`) pairs pass WCAG 2.1 AA (`>= 4.5:1` text & placeholders, `>= 3:1` interactive control borders & focus rings); `--af-primary`/`--af-destructive` never used as dark foreground text
- [ ] `[hidden]:not([hidden="until-found"]) { display: none !important; }` active in base styles so author `display` rules never leak hidden alerts, tokens, or rows
- [ ] Strict `'self'` CSP verified (zero CDN URLs, zero static inline `<style>`, `style="..."`, or `<script>`)
- [ ] Zero secrets/tokens persisted in browser storage (in-memory Scoped-Token v2; BFF `HttpOnly` cookie for Okta; iOS Keychain for Okta OIDC)
- [ ] Native `<button aria-pressed>` selection inside `<th scope="row">`, valid WAI-ARIA toggle semantics, focus restoration on Inspector close, scoped `Escape`, skip link, strict `h1→h2→h3`, `scroll-padding-top`, `aria-live="polite"`, contextual `aria-label`s
- [ ] Distinct `14px` SVG status icons (`aria-hidden="true"`) for all 5 visual lifecycle states; zero raw Unicode glyphs as icons
- [ ] `0px` horizontal table overflow across `>= 1280px` (3-pane rail), `1024px–1279px` (overlay inspector), `768px`, and `375px` (labeled mobile cards), with `>= 44×44px` touch targets on `< 1024px` & coarse pointers
- [ ] Full interactive state matrix verified (`default`, `hover`, `focus`, `active`, `disabled`, `invalid`, `skeleton` matching `56px` row height, `empty`, typed destructive confirmation, honest clipboard error handling)
