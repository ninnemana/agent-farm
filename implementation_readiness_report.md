# Stage 9: Implementation Readiness Test (Re-review)

**Target:** `docs/designs/kennel-operator.md` (DetailedRange 745-1016)
**Standards:** `implementation-readiness-standard.md` for `egm-implementation-readiness` and `egm-codebase-details`; none for `egm-style`

## Reviewer Status

| Reviewer | Status |
| --- | --- |
| `egm-implementation-readiness` | completed |
| `egm-codebase-details` | completed |
| `egm-style` | completed |

## Blockers

### 1. The router is in scope but absent from the plan

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** Target Files; Verification Plan; design Router and Rollout
- **Discrepancy Description:** The design says the router is in scope and must accept the key set and `kid`, and rollback includes it. The plan contains no router file, task, repository, or phase, and the Verification Plan never exercises it. There is no vendored router source in this repo (only `fubotic/charts/agent-sandbox-router`, an image-based chart).
- **Rationale & Recommendation:** Name the router source location, list the exact files to modify (token verification entry point, key-ring loading, `kid` rejection), add a phase and a gate (two-key ring plus unknown-`kid` test), and add it to the Verification Plan.

### 2. `overrides` is an untyped object with no schema

- **Reviewer Lens:** `egm-implementation-readiness`
- **Affected Scope:** item 3 (`kennel_types.go`); CRD Schemas `overrides`; overrides bounds; `sandbox_builder.go`; `policy.go`
- **Discrepancy Description:** `overrides` is specified as an untyped `object` bounded "by the webhook," but the plan requires Go types, CEL/OpenAPI schema, webhook validation, and a builder merge. The implementer must design the field set, Go types, and nesting.
- **Rationale & Recommendation:** Publish the full `overrides` schema (field names, types, optionality, nesting, merge-vs-replace per field) and state which bounds are CEL markers vs webhook checks.

### 3. Upstream module dependencies and versions are unspecified

- **Reviewer Lens:** `egm-implementation-readiness`
- **Affected Scope:** item 34 (`go.mod`); items 6, 8, 11-13; design dependency list
- **Discrepancy Description:** The operator must read/write upstream `agents.x-k8s.io/v1beta1 Sandbox`, `extensions.agents.x-k8s.io/v1beta1 SandboxTemplate`, and `external-secrets.io` `ExternalSecret`/`SecretStore`, but the plan never says whether these come from typed Go modules (and which paths/versions) or unstructured objects.
- **Rationale & Recommendation:** Pin the exact modules and versions in `go.mod` (or mandate `unstructured.Unstructured` plus accessor helpers), and note the scheme registration consequence in `main.go`.

### 4. The proto target is incomplete and mislabeled

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** item 63 (`sandbox.proto`); item 64 (`gen/`); item 31 (`Makefile`); Phase 4
- **Discrepancy Description:** `sandbox.proto` is marked Modify, but this is a greenfield repo and no item creates the proto (nor `buf.yaml`/`buf.gen.yaml`/plugin pinning). `gen/` is "Create, generated" with no generator task, command, or plugin versions, and the Makefile has no proto target. `CreateSandboxRequest` is shown with "existing fields 1-12" unspecified. `conversation.proto`, `preset.proto`, `team.proto`, and `feedback.proto` are also missing.
- **Rationale & Recommendation:** Add `proto/sandbox/v1/sandbox.proto` as Create (copied from fubotic), add `buf.yaml`/`buf.gen.yaml` with the `go_package_prefix` override, add a Makefile `proto` target, and enumerate the existing request/response fields or point to the exact source lines.

### 5. The gateway-key ConfigMap contract is undefined

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** item 13 (`gatewaykey.go`); Port Deltas; Config and Object Schemas
- **Discrepancy Description:** The plan requires rendering the `llm` hash ConfigMap (`<namespace-hash>-<kennel>-gateway-key`) but never defines its `data` keys, the hash algorithm/encoding, the metadata fields, or what agentgateway reads. `<namespace-hash>` is ambiguous. The fubotic ConfigMap was backend-oriented (`agw-sbx-<hash>`), so the ported function cannot be used as-is. Key length/entropy, idempotency, and owner/team-change behavior are unstated.
- **Rationale & Recommendation:** Specify the exact ConfigMap name derivation, `data` key names and value formats, hash algorithm, key length/charset, and the retain-vs-rotate rule.

### 6. The key-ring ConfigMap publisher is missing

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** control-plane target files; item 41 (`token.go`); item 53 (`mint.go`); design Router and tokens
- **Discrepancy Description:** The design requires the control plane to publish a key-ring ConfigMap in `agent-sandbox-system` (active plus previous public keys, rotated every 90 days, emergency rotation) and the router to read it. No plan item creates, publishes, mounts, or rotates that ConfigMap; `token/mint.go` only mints.
- **Rationale & Recommendation:** Add the file/task (for example `internal/token/keyring.go`) plus owner, ConfigMap name/keys/schema, publish/rotate triggers, mount path in both router and control plane, and the rotation runbook step.

### 7. Operator config source contradicts the design and `host-namespaces.md`

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** item 19 (`internal/operator/config/config.go`); items 27-30 (manifests); design operator config env vars; `docs/host-namespaces.md`
- **Discrepancy Description:** The design specifies env vars (`AGENTFARM_ALLOWED_IMAGE_PREFIXES`, `AGENTFARM_MAX_*`, `AGENTFARM_GATEWAY_MCP_ROLES`) and `AGENTFARM_DB_URL` from a Secret; `host-namespaces.md` says the webhook reads a `kennel-operator-config` ConfigMap. The plan (single config file, no ConfigMap in the manifest list, no Secret name) resolves neither.
- **Rationale & Recommendation:** Pick one source of truth, specify the ConfigMap/Secret names, keys, and mount paths, state how the webhook obtains config, and reconcile `host-namespaces.md`.

### 8. Phases do not partition the file list

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** Phases; Target Files; standard "Phasing & Checkpoints"
- **Discrepancy Description:** The 81 target items are never assigned to the six phases, and the phase gates are not satisfiable in order: Phase 1 includes `go build ./...` while `cmd/kennel-operator/main.go` and `internal/operator/config` belong to Phase 2/3; Phase 1's `make manifests` needs controller-gen and RBAC markers whose files are Phase 2.
- **Rationale & Recommendation:** Add an explicit item-to-phase mapping (or per-item "Phase N" tags) and define what `cmd/kennel-operator/main.go` contains at each checkpoint.

### 9. The presets contract is undefined

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** item 11 (`presets.go`); items 47/65; design config and Risks
- **Discrepancy Description:** "Read-only Postgres preset resolution and bundle rendering" leaves the implementable contract undefined: the presets table schema/query, preset-ID to row selection, bundle ConfigMap name, `data` key layout and file paths, refresh/drift trigger (Postgres is unwatched), the "cache the last-known bundle" storage location, DB connection pool/secret mount, and who applies `0001_presets.sql`.
- **Rationale & Recommendation:** Specify the SQL (or reference exact table/columns), the ConfigMap name and data schema, the reconcile trigger for changes, and the migration application step.

### 10. A blocking `SecretSynced` poll is ported into the controller

- **Reviewer Lens:** `egm-codebase-details`; also `egm-style`
- **Affected Scope:** Ports table; design Secrets flow; `ANALYSIS.md` §9.2; source `internal/secrets/externalsecret.go`
- **Discrepancy Description:** The Ports row says keep "`SecretSynced` waiting." The source `Syncer.wait` polls every 1s for up to 30s. `ANALYSIS.md` §9.2 names this exact call as one the operator must replace with watches/`RequeueAfter`, and the design says "requeue until `SecretSynced`." Porting the poll blocks a reconcile worker and contradicts the design's error-handling model.
- **Rationale & Recommendation:** Replace the wait with a watch/`RequeueAfter` and update the Ports row.

## Majors

### 11. Control-plane create/name/onboarding mechanics are missing

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** items 37, 41, 42; Handler Contracts; Authorization
- **Discrepancy Description:** The plan omits `name` validation rules (DNS-1123, length, normalization), behavior when the name exists but is owned by another user, ordering (write credentials, create `Kennel`, read status, mint token) and partial-failure compensation, and the per-request impersonating client construction. `UserCredentials` key names and how `SecretStore.auth.secretRef` maps them are unstated.
- **Rationale & Recommendation:** Document these decisions and add the `UserCredentials` data-key contract.

### 12. Status/phase mapping and TTL mechanics are missing

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** items 16, 17, 21; design phase enum
- **Discrepancy Description:** `PhaseOf` returns fubotic's four phases; the `Kennel` phase enum adds `Pending` and `Deleting`, so the mapping table is a new design. TTL mechanics are unspecified: warning emission (Events vs conditions), reasons, dedupe across reconciles, requeue computation, and a clock abstraction so the TTL test does not wait 14 days.
- **Rationale & Recommendation:** Publish the phase/condition transition table and the TTL warning dedupe/requeue rules, and mandate a `clock.Clock` injection point.

### 13. RBAC rules and finalizer sequence are missing

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** items 25-30; item 6 (`kennel_controller.go`)
- **Discrepancy Description:** `config/rbac/role.yaml` is "generated," but the plan never enumerates the marker permissions the operator needs: cluster-wide `kennels`/`users`/`namespaces` (+finalizers), `sandboxes`, `external-secrets.io` resources, Secrets, cross-namespace ConfigMaps in `llm`, Events, Leases, and Node/Pod reads. The finalizer's delete order and 5-minute timeout/`force` handling are absent.
- **Rationale & Recommendation:** List the RBAC rules (or exact `+kubebuilder:rbac` markers) per controller, and state the finalizer sequence and timeout behavior.

### 14. The test plan lacks assertions and harness prerequisites

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** items 20-24; items 80-81; Verification Plan
- **Discrepancy Description:** Tests are named by scenario but no case states what it asserts (object set, status/conditions, requeue behavior, error type). Harness prerequisites are missing: envtest asset installation/`KUBEBUILDER_ASSETS`, webhook cert setup, config/template fixtures, and image-prefix values. The e2e stub controller's behavior is unspecified.
- **Rationale & Recommendation:** Add per-case assertions, envtest/webhook setup steps, the stub controller's behavior, and the namespace/template bootstrap objects for e2e.

### 15. Deployment is defined twice with no source of truth

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** items 28-30; items 71-72
- **Discrepancy Description:** Deployment is defined in `config/` kustomize and `charts/kennel-operator` with no statement of which is authoritative or how they stay in sync. The chart's webhook needs a TLS certificate source (cert-manager vs self-signed vs externally provided) that is never chosen.
- **Rationale & Recommendation:** Designate the source of truth and specify the webhook cert provisioning method for both paths.

### 16. Identifier rename and module path are incomplete

- **Reviewer Lens:** `egm-implementation-readiness`; also `egm-codebase-details`
- **Affected Scope:** Identifier Rename; control-plane items; Ports table
- **Discrepancy Description:** The rename table covers env prefix, annotation/label prefix, API-key prefix, and IAP subject, but not the Go module/import path (`github.com/fubotv/fubotic` to the new root module, which is never named) nor package renames. It also omits call sites of removed concepts (`GatewayKey` CR references, `Profile`, `keyedMutex`, `TokenReview`, `internal/iap`) inside the ported files.
- **Rationale & Recommendation:** State the target module path and import-rewrite rule, and list per-ported-package the call sites that must change or be deleted.

### 17. Duplicate port assignments

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** items 12, 45, 56, 59; Ports table
- **Discrepancy Description:** `internal/controller/secrets.go` and `internal/secrets/externalsecret.go` are both ported from the same fubotic file; `internal/auth/okta.go` and `internal/okta/mapper.go` both claim the Okta group mapper.
- **Rationale & Recommendation:** State which copy is authoritative or whether one is shared.

### 18. `internal/server/auth.go` is ported with no IAP-to-Okta delta

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 45; design Authorization; source `internal/server/auth.go`
- **Discrepancy Description:** The source is IAP-specific (`RequireIAPUser`). The design replaces IAP with Okta OIDC and adds `SubjectAccessReview` plus an `Impersonate-User` client. The plan ports the file with no delta, and the Port Deltas table has no `server/auth` row.
- **Rationale & Recommendation:** Add the delta.

### 19. The validation boundary is undefined across four files

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** items 9, 16, 18, 44; design config; `docs/host-namespaces.md`
- **Discrepancy Description:** Image allowlist, resource bounds, runtime class, template contract, and gateway MCP roles appear in the webhook, `policy.go`, `profile.go`, and `validateCreate` with no statement of which is authoritative. The `maxSandboxesPerUser` cap in `validateCreate` must be removed in favor of `ResourceQuota`, but no delta says so.
- **Rationale & Recommendation:** Name the authoritative validator and the removed cap check.

### 20. `internal/secrets/writer.go` is missing and `backend.go` is mislabeled

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 54; `ANALYSIS.md` §4, §6.3; source `internal/secrets/writer.go`
- **Discrepancy Description:** `SecretManagerAPI` is an interface defined in `writer.go`; the implementation is the GCP client in `cmd/sandbox-controlplane/main.go`. The plan calls `backend.go` a "`SecretManagerAPI` implementation" and omits `writer.go`.
- **Rationale & Recommendation:** Add `writer.go` and correct the label.

### 21. e2e build seams are missing

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** items 80-81; `ANALYSIS.md` §9.15, §13.7
- **Discrepancy Description:** The design keeps the `-tags e2e` fakes. The plan omits `internal/secrets/*_e2e.go`, `cmd/sandbox-controlplane/backends_e2e.go`, and `internal/feedback/memstore_e2e.go`, which the kind e2e depends on.
- **Rationale & Recommendation:** Add them.

### 22. `rex-connect`, `fubotic-acp`, and `/downloads/` are missing

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** control-plane items; `ANALYSIS.md` §11
- **Discrepancy Description:** `ANALYSIS.md` lists both CLIs and `/downloads/` as externally observable behavior to preserve. The control-plane file list and `main.go` wiring omit them.
- **Rationale & Recommendation:** Add them or state they are intentionally dropped.

### 23. The embedded UI `/` behavior change is unstated

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 70; `ANALYSIS.md` §6.7, §11
- **Discrepancy Description:** The source serves the embedded Svelte UI at `/`. The plan moves the UI to a separate repository and lists no replacement for `/`.
- **Rationale & Recommendation:** State whether `/` is removed or redirects.

### 24. The namespace orphan sweeper is missing

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 62; design Namespace Lifecycle
- **Discrepancy Description:** The design says the control plane owns a sweeper that deletes namespaces with no `User`, older than 24h, labeled `agentfarm.dev/orphan-candidate=true`, and emits an event. The plan only ports the key sweeper.
- **Rationale & Recommendation:** Add the namespace sweeper task.

### 25. Metrics ownership is wrong

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 15 (`metrics.go`); design Observability
- **Discrepancy Description:** The metric table includes `agentfarm_router_denials_total` and `agentfarm_token_mint_total`, emitted by the router and control plane. Assigning the whole table to the operator's `metrics.go` leaves the router and control-plane metrics unowned.
- **Rationale & Recommendation:** Split the metric ownership by component.

### 26. Control-plane config has no field list

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 65; design control-plane config; `ANALYSIS.md` §3.1
- **Discrepancy Description:** Item 65 gives no fields, while the source config has about 40 fields loaded from `CONFIG_FILE` with env overrides.
- **Rationale & Recommendation:** Publish the field list.

### 27. Webhook split and rules are omitted

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** items 18, 27; design Webhook
- **Discrepancy Description:** The design requires two `ValidatingWebhookConfiguration` entries with different `failurePolicy`, a `namespaceSelector`, and advisory `displayName`/`gitRef` rules. The plan lists one generated manifest and omits those rules and their test cases.
- **Rationale & Recommendation:** Add both entries and the rules.

### 28. Ports keep-lists are incomplete

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** Ports table
- **Discrepancy Description:** `secrets.go` omits `DeleteSandboxKey`; `gatewaykey.go` omits `newKey`/`issue`, `RefreshSandboxTeam`/`RefreshUserSandboxTeams`, and `Rotate`; `displayname.go` omits `GenerateDisplayName`.
- **Rationale & Recommendation:** Add them or state they are dropped.

### 29. Port Deltas misdescribe the source

- **Reviewer Lens:** `egm-codebase-details`; also `egm-style`
- **Affected Scope:** Port Deltas
- **Discrepancy Description:** `sandbox_builder` "Imperative create" — `Build` returns an object and does not create. `policy` "In-process cap" — the cap is in `create.go`, not `policy.go`. `secrets` "Direct Secret Manager writes" — `externalsecret.go` creates ExternalSecrets; the direct writes are in `writer.go`/`directsync_e2e.go`.
- **Rationale & Recommendation:** Correct the removed-behavior column.

### 30. `kennel_controller.go` omits design-mandated behavior

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 6; design Controllers, Secrets flow, Control plane changes
- **Discrepancy Description:** The one-liner omits T-3/T-2/T-1 warnings, `deletionPolicy: Retain`, `failedPodPolicy`, `shutdownTime` defaulting, `operatingMode` suspend/resume, watches on `SandboxTemplate` and the namespace label, `requestID` propagation, the 5-minute finalizer timeout, and the finalizer's `llm` ConfigMap cleanup.
- **Rationale & Recommendation:** Add them.

### 31. `user_controller.go` omits design-mandated behavior

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 7; design Controllers, Namespace Lifecycle
- **Discrepancy Description:** The one-liner omits `LimitRange`, `status.namespace`, conditions, `force` handling, namespace-finalizer ordering, and the orphan-candidate label.
- **Rationale & Recommendation:** Add them.

### 32. `sandbox_builder.go` omits behavior

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 8; `ANALYSIS.md` §6.1
- **Discrepancy Description:** `Build` also injects gateway env, mounts the presets ConfigMap, sets labels/annotations/lifecycle, and removes `ANTHROPIC_API_KEY`. The plan says only "builds the `Sandbox` from a template plus overrides."
- **Rationale & Recommendation:** Add the behavior.

### 33. `lifecycle.go` omits conversation and backend deletion

- **Reviewer Lens:** `egm-codebase-details`
- **Affected Scope:** item 38; design Control plane changes, Secrets flow
- **Discrepancy Description:** The design says `DeleteSandbox` deletes the `Kennel` and its conversations, and deletion removes the backend path. The plan says only "Delete on `Kennel` CRs."
- **Rationale & Recommendation:** Add the cleanup behavior.

### 34. The controller inventory is inconsistent

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Phases; items 1, 6-7, 13
- **Discrepancy Description:** "the two controllers" and the Phase 2 list omit `GatewayKeyReconciler` and omit `UserReconciler` from Phase 2, while no `gatewaykey_controller.go` appears in Target Files.
- **Rationale & Recommendation:** Name all reconcilers and their files consistently.

### 35. The `SecretSynced` row contradicts the design

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Ports table
- **Discrepancy Description:** "Keep ... `SecretSynced` waiting" contradicts `ANALYSIS.md` §9.2 and the design's watch/`RequeueAfter` model; the row also lists `EnsureGatewayKey` and `SweepSandboxKeys`, which do not belong in `secrets/externalsecret.go`, and omits `DeleteSandboxKey`.
- **Rationale & Recommendation:** Calibrate the retained-symbol list and state the watch-based replacement.

## Nits

| ID | Finding | Reviewer |
| --- | --- | --- |
| 36 | Phase 2 omits `conditions.go`, `metrics.go`, `profile.go`, and `status.go`. | `egm-codebase-details` |
| 37 | Phase 4 gate includes envtest, which needs `KUBEBUILDER_ASSETS`. | `egm-codebase-details` |
| 38 | Verification envtest list omits TTL expiry. | `egm-codebase-details` |
| 39 | Dependency versions are unpinned. | `egm-codebase-details` |
| 40 | `Makefile` `generate` does not say it runs controller-gen and buf. | `egm-codebase-details` |
| 41 | The intro says only the control plane is ported; the operator files are ported too. | `egm-codebase-details` |
| 42 | CLI descriptions are thin: `login` omits the kubeconfig write; `doctor` is vague. | `egm-codebase-details` |
| 43 | Team ConfigMap namespace is unstated. | `egm-codebase-details` |
| 44 | The e2e uses a stub upstream controller, so the real contract is unverified. | `egm-codebase-details` |
| 45 | The key-sweeper deployment mode is ambiguous. | `egm-codebase-details` |
| 46 | `go.sum` is listed as hand-created; it is generated by `go mod tidy`. | `egm-implementation-readiness` |
| 47 | The Makefile omits `lint`, envtest-assets, and proto targets. | `egm-implementation-readiness` |
| 48 | Annotation/label keys are not inventoried. | `egm-implementation-readiness` |
| 49 | `user_controller.go` omits the `force` annotation and orphan-candidate label. | `egm-implementation-readiness` |
| 50 | "`make build` (authoritative)" is an unverifiable quality label. | `egm-style` |
| 51 | One-word descriptions restate the filename. | `egm-style` |
| 52 | The operator chart description says "CRDs" but lists no CRD template. | `egm-style` |
| 53 | Phase 4 under-describes the control-plane scope. | `egm-style` |
| 54 | "OpenBao and Vault are deferred" conflicts with the design's supported backends. | `egm-style` |
| 55 | The Phase 1 gate runs `make manifests` before the Makefile is assigned. | `egm-style` |
