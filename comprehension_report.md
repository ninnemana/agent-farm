# Stage 6: Comprehension Test (Re-review)

**Target:** `docs/designs/kennel-operator.md` (FeatureRange 1-674, DetailedRange 675-946)
**Reviewer:** `egm-comprehension` (completed)

## What this proposes

Replace fubotic's imperative, single-binary control plane with a Kubernetes operator (`kennel-operator`) that reconciles two new CRDs — `Kennel` (namespaced, one per sandbox) and `User` (cluster-scoped) — into the upstream `agents.x-k8s.io/Sandbox`, a credentials `ExternalSecret`, a gateway-key Secret, a presets ConfigMap, a per-user namespace `u-<hash>`, and status. Clients (UI, CLI, "AI skill") create and manage `Kennel`s directly against the Kubernetes API using Okta OIDC identity; read isolation comes from one namespace per user rather than label RBAC, and teams are namespace labels only. A thin `sandbox-controlplane` binary remains for non-declarative work (onboarding, Ed25519 router-token minting, conversations, A2A, feedback, memory/skills proxies, telemetry), with the `sandbox-router` verifying tokens locally. Suspend/resume, a 14-day TTL with warnings and extend-by-patch, per-user credentials via a `SecretStore`/ESO, and an admin-only `force` escape hatch round out the lifecycle.

## How the existing system works, per this document

fubotic's control plane is a single Go binary that creates and manages sandboxes imperatively; it is the only writer, its sandbox lifecycle logic sits in request handlers, and it assumes one replica because an in-process `keyedMutex` serializes the sandbox cap and Secret Manager writes. Authentication is Google-IAP based, and every client operation (UI, CLI, anything else) must pass through it. The upstream `Sandbox` controller and `sandbox-router` already exist and will be kept; the operator is meant to wrap them, and the router must be changed to accept a multi-key set plus `kid`.

## Findings

### 1. Tenant authorization mechanism is missing

- **Severity:** Blocker
- **Affected Scope:** Authorization; Topology; `UserReconciler`; Overview; Goals
- **Discrepancy Description & Rationale:** The document's central claim is that tenants act directly on the Kubernetes API, but the mechanism that authorizes a tenant's own access is never described. `UserReconciler` creates a `RoleBinding` only "for each team's lead group," and Authorization states tenants "receive get/list/watch/create/... on `kennels` in their own namespace only" without saying which subject, group, or binding grants that. Equally missing: how the API server's authenticated username relates to the Okta `sub` that the webhook compares against `spec.owner` and that `MintToken` compares against. Without the OIDC username-claim mapping and the per-user binding, a naive reader cannot tell whether direct access works at all.

### 2. "Workspace" is never defined

- **Severity:** Blocker
- **Affected Scope:** CUJ 3; CUJ 4; `MaxWorkspace`; `SandboxTemplate` volumes mapping
- **Discrepancy Description & Rationale:** "Workspace" is used as a load-bearing object (survives suspend/resume; deleted with the Sandbox on TTL; size-bounded by `MaxWorkspace` 20Gi) but is never defined: is it a PVC, an `emptyDir`, a hostPath, or a `SandboxTemplate` volume? Volumes are said to be copied from a shared read-only template, which would imply every sandbox in a namespace shares one volume, contradicting "recreated on the same workspace volume" as a per-user guarantee. The persistence model cannot be reconstructed.

### 3. ESO and `SecretStore` ownership is undecidable

- **Severity:** Blocker
- **Affected Scope:** Config and Object Schemas (Secrets); Secrets flow; Detailed plan items 12/54/56/62; Ports table
- **Discrepancy Description & Rationale:** "ESO" appears with no expansion; `SecretStore`/`ExternalSecret` are used as though known (they are External Secrets Operator CRDs — the doc never says so, never links the project, and never explains what the custom `user-credentials` provider is or who installs it). Ownership is undecidable: the operator creates the `ExternalSecret`, but the control plane also ships `internal/secrets/externalsecret.go` described as "ExternalSecret sync," and the port source is identical to the operator's — one file seemingly ported twice into two binaries. Also unstated: ordering between onboarding writing `UserCredentials` and `UserReconciler` reading it to build the `SecretStore`.

### 4. External components are undefined and unlinked

- **Severity:** Major
- **Affected Scope:** Overview/Goals references to `agents.x-k8s.io/Sandbox`, `SandboxTemplate`, "agent-sandbox controller", `sandbox-router`, `agentgateway`
- **Discrepancy Description & Rationale:** Five external components carry the design, and none is defined or linked. `SandboxTemplate` in particular is asserted to be "the source of truth" and lives in a `templates/` namespace, but the document never says it is an upstream CRD, who authors templates, or that it is distinct from a CRD this design creates. No links are given to the upstream project(s); Additional Resources links only internal docs and the fubotic source.

### 5. Acronyms are never expanded

- **Severity:** Major
- **Affected Scope:** A2A; MCP; ESO; IAP; "AI skill"; JWKS
- **Discrepancy Description & Rationale:** A fresh reader cannot resolve A2A, MCP, ESO, IAP, or "AI skill" from the text; none is expanded on first use and no glossary exists. These are not generic terms in this document's context (A2A and the "AI skill" in particular are project vocabulary).

### 6. Gateway-key hash ConfigMap is unexplained and ownership conflicts

- **Severity:** Major
- **Affected Scope:** Topology; Secrets; Secrets flow; `GatewayKey is not a CRD`; Performance
- **Discrepancy Description & Rationale:** A "gateway-key hash ConfigMap" in `llm` is created, watched, per-sandbox, and described as acceptable "up to 5,000 sandboxes," yet the document never says what a "hash" ConfigMap contains, who reads it (`agentgateway`?), or why a hash is needed rather than the key itself. `agentgateway` is named once in a code comment with no definition or link. The document calls the `llm` ConfigMap an "owned ... child of `Kennel`" while `Kennel` lives in `u-<hash>` — cross-namespace ownership is not a thing in Kubernetes, and the doc only obliquely reveals label-based watching (`agentfarm.dev/gateway-key=true`). The stated ownership model and the actual mechanism conflict.

### 7. Presets are never defined

- **Severity:** Major
- **Affected Scope:** `presets` spec table; `KennelReconciler`; status `presetsConfigMapRef`; Risks; Detailed items 11/47
- **Discrepancy Description & Rationale:** "Presets" are never defined: what a preset is, what a "bundle" contains, how a user discovers valid preset IDs (there is `ListProfiles` but no `ListPresets`), and how the rendered ConfigMap is consumed by the pod are all unstated. `PresetsReady` and "cache the last-known bundle" appear as behavior with no described input format.

### 8. `overrides` structure is missing

- **Severity:** Major
- **Affected Scope:** `overrides` spec table; contract paragraph
- **Discrepancy Description & Rationale:** The table says only "Bounded by the webhook," and the bounds paragraph enumerates `image`, `command`, `args`, `env`, `ports`, `resources`, `workspace size`, `shmSize` — but the `overrides` object's structure is never given, nor which `SandboxTemplate` fields are overridable versus immutable. Merge semantics are stated ("scalar replace, maps merge, lists replace") without saying what is merged into what, so a reader cannot write a valid override.

### 9. `credentials.backend` and `UserCredentials` behavior is undefined

- **Severity:** Major
- **Affected Scope:** `credentials.backend`; `credentials.secretRef`; `UserCredentials`
- **Discrepancy Description & Rationale:** The CRD enum accepts `openbao` and `vault`, but the implementation section says "OpenBao and Vault are deferred," leaving undefined behavior for a user who selects them (admission reject? reconcile failure? silent fallback?). Separately, `UserCredentials` is referenced as if it were a typed object, but it is never stated to be a Secret, given a default name, or said to be created identically for direct-to-Kubernetes users — yet CUJ 2 assumes a user can create a `Kennel` with `secretRef` naming it.

### 10. CLI path is ambiguous

- **Severity:** Major
- **Affected Scope:** CUJ 1; CUJ 2; CLI; Goals; Non-Goals
- **Discrepancy Description & Rationale:** Goals say clients CRUD `Kennel`s "without the control plane in the CRUD path," CUJ 1 says `agent-farm create` goes through `CreateSandbox` on the control plane, and the CLI section says `list` "reads `Kennel`s" without saying whether that is a direct API read or a `ListSandboxes` RPC. The doc never states which path is canonical or why the CLI does not use its own kubeconfig when it holds one. CUJ 1 also mentions a "token" return without explaining that the same client that created the `Kennel` could instead call `MintToken`.

### 11. Quota default-to-maximum workflow is missing

- **Severity:** Major
- **Affected Scope:** `ResourceQuota` table; Authorization; Goals
- **Discrepancy Description & Rationale:** The table introduces "default (3 sandboxes)" and "maximum (8 sandboxes)" with no workflow for moving from one to the other, and no statement of who sets defaults vs. maxima. `ResourceQuota` is admin-only, so the reader is left assuming an admin manually patches it, which is never written. The `pods` row (1 per sandbox; 10 default; 30 maximum) also does not follow the sandbox-count arithmetic used by every other row, and the discrepancy is unexplained.

### 12. `failedPodPolicy` is never expanded

- **Severity:** Major
- **Affected Scope:** `failedPodPolicy`
- **Discrepancy Description & Rationale:** The enum `Retain`, `Recreate`, `Delete` is never expanded anywhere in the document (no controller step, error table row, or CUJ mentions it). A reader cannot tell whether `Delete` deletes the pod, the `Kennel`, or the workspace — the most destructive behavior in the spec is undefined.

### 13. Webhook `failurePolicy` scoping is internally inconsistent

- **Severity:** Major
- **Affected Scope:** Security; Webhook config; Risks
- **Discrepancy Description & Rationale:** The document asserts `failurePolicy: Fail` "scoped to security-relevant rules," but a single `ValidatingWebhookConfiguration` entry's `failurePolicy` applies to the whole entry; scoping requires splitting into multiple webhook entries. The config block gives one webhook and no split, so the stated scoping mechanism is unexplained and internally inconsistent.

### 14. Open Questions contradicts live either/or text

- **Severity:** Major
- **Affected Scope:** Open Questions; Router; Rollout; Alternative O
- **Discrepancy Description & Rationale:** "None at this time. ... are resolved" is contradicted by live either/or text: the key set is "JWKS or a mounted key-ring ConfigMap," and Alternative O references an "extend API" mitigation that exists nowhere else (CUJ 4 describes patching `shutdownTime`). A reader cannot distinguish decided design from open choice.

### 15. `force` annotation and effects are undefined

- **Severity:** Major
- **Affected Scope:** `force`; CUJ 5; Namespace Lifecycle; `UserReconciler`
- **Discrepancy Description & Rationale:** `force` is "an admin-only annotation" whose key is never given (unlike the explicit `agentfarm.dev/...` keys elsewhere), and "bypasses cleanup and logs what it skipped" never states what is skipped — backend credential paths? gateway keys? workspace data? This is the destructive offboarding path and its effects are undefined.

### 16. No-team credential path is unaddressed

- **Severity:** Major
- **Affected Scope:** Secrets flow; `User.spec`
- **Discrepancy Description & Rationale:** The backend path is `teams/<team>/users/<hash>/mcp`, but `User.spec.team` is optional. The no-team case (path layout, team label absence, CUJ 6 symmetry) is never addressed, so the credential addressing scheme is incomplete for a supported state.

### 17. Condition lists disagree

- **Severity:** Nit
- **Affected Scope:** Error Handling; Observability
- **Discrepancy Description & Rationale:** The condition column lists only `Ready`, `CredentialsSynced`, `PresetsReady`, while Observability defines `GatewayKeyReady` and `SandboxReady` as condition types. Nothing says which reconciler sets the latter two, so the condition set reads as two disagreeing lists.

### 18. `doctor` scope differs between sections

- **Severity:** Nit
- **Affected Scope:** CLI; Detailed item 68
- **Discrepancy Description & Rationale:** `doctor` "checks the kubeconfig, OIDC, and namespace" in one place and "checks the environment" in the other. Minor, but a reader looking for the CLI contract gets two different scopes.

### 19. `requestID` key and display-name generator are unspecified

- **Severity:** Nit
- **Affected Scope:** `requestID`; `displayName`
- **Discrepancy Description & Rationale:** `requestID` is "propagated as an annotation" without the annotation key (all other prefixes are spelled out), and the display-name generator is unspecified beyond a ported function name, so neither default nor propagation is verifiable from the doc.

### 20. Data-flow diagram leaves the request path undefined

- **Severity:** Nit
- **Affected Scope:** Data flow mermaid
- **Discrepancy Description & Rationale:** The edge `router -->|verify locally| agent` attributes local verification to a path ending at an undefined "agent adapter," and `client -->|token| router` / `sb --> agent` leave the router-to-sandbox hop undefined. The diagram cannot be read as a request path without guessing.
