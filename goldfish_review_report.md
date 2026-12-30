# Goldfish Annotated Review Report

**Status:** resolved

**Target:** `docs/designs/kennel-operator.md` (`DetailedRange 745-1016`)
**Findings source:** `implementation_readiness_report.md`

## Prioritized Findings & AI Suggestions

### 1. The router is in scope but absent from the plan [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L765-L964](docs/designs/kennel-operator.md#L765-L964) (Target Files); [L1004-L1016](docs/designs/kennel-operator.md#L1004-L1016) (Verification Plan); design Router and Rollout
*   **Discrepancy Description:** The design says the router is in scope and must accept the key set and `kid`, and rollback includes it. The plan contains no router file, task, repository, or phase, and the Verification Plan never exercises it.
*   **Rationale:** An implementer working to this allowlist cannot deliver the `kid`/key-set change.
*   ***AI Suggestion:*** ESCALATE
*   ***Justification:*** The router source is not in this repository (only `fubotic/charts/agent-sandbox-router`, an image-based chart). Whether to vendor the router source here or point to an external repository is the author's decision.
*   ***Proposed Edit:*** None until the author chooses. After that: add a `#### Router` target section, the exact files to modify (token verification, key-ring loading, `kid` rejection), a phase, and a two-key-ring/unknown-`kid` gate.

### 2. `overrides` is an untyped object with no schema [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L773-L774](docs/designs/kennel-operator.md#L773-L774) (item 3); CRD Schemas `overrides`; overrides bounds; [L782-L786](docs/designs/kennel-operator.md#L782-L786) (`sandbox_builder.go`, `policy.go`)
*   **Discrepancy Description:** `overrides` is an untyped `object` bounded "by the webhook," but the plan requires Go types, CEL/OpenAPI schema, webhook validation, and a builder merge.
*   **Rationale:** The implementer must design the field set, Go types, and nesting.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The fields are already named in the design; the schema can be written.
*   ***Proposed Edit:*** See Edit E2.

### 3. Upstream module dependencies and versions are unspecified [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L834](docs/designs/kennel-operator.md#L834) (item 34); items 6, 8, 11-13; design dependency list
*   **Discrepancy Description:** The operator must read/write upstream `agents.x-k8s.io/v1beta1 Sandbox`, `extensions.agents.x-k8s.io/v1beta1 SandboxTemplate`, and `external-secrets.io` resources, but the plan never says whether these come from typed Go modules or unstructured objects.
*   **Rationale:** This is a dependency-selection decision the standard forbids leaving to the implementer.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The module paths and versions can be pinned.
*   ***Proposed Edit:*** See Edit E3.

### 4. The proto target is incomplete and mislabeled [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L890-L915](docs/designs/kennel-operator.md#L890-L915) (items 63-64); [L830-L831](docs/designs/kennel-operator.md#L830-L831) (item 31); Phase 4
*   **Discrepancy Description:** `sandbox.proto` is marked Modify, but this is a greenfield repo and no item creates the proto (nor `buf.yaml`/`buf.gen.yaml`/plugin pinning). `gen/` has no generator task, and the Makefile has no proto target. `conversation.proto`, `preset.proto`, `team.proto`, and `feedback.proto` are missing.
*   **Rationale:** `gen/` cannot be regenerated reproducibly.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The proto files and buf config can be added.
*   ***Proposed Edit:*** See Edit E4.

### 5. The gateway-key ConfigMap contract is undefined [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L794-L796](docs/designs/kennel-operator.md#L794-L796) (item 13); Port Deltas; Config and Object Schemas
*   **Discrepancy Description:** The plan requires rendering the `llm` hash ConfigMap but never defines its `data` keys, the hash algorithm/encoding, the metadata fields, or what agentgateway reads. `<namespace-hash>` is ambiguous. The fubotic ConfigMap was backend-oriented, so the ported function cannot be used as-is.
*   **Rationale:** Key length/entropy, idempotency, and owner/team-change behavior are unstated.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The contract can be specified.
*   ***Proposed Edit:*** See Edit E5.

### 6. The key-ring ConfigMap publisher is missing [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** control-plane target files; [L849](docs/designs/kennel-operator.md#L849) (item 41); [L873-L874](docs/designs/kennel-operator.md#L873-L874) (item 53); design Router and tokens
*   **Discrepancy Description:** The design requires the control plane to publish a key-ring ConfigMap in `agent-sandbox-system` and the router to read it. No plan item creates, publishes, mounts, or rotates it.
*   **Rationale:** This deliverable is orphaned.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** A task and schema can be added.
*   ***Proposed Edit:*** See Edit E6.

### 7. Operator config source contradicts the design and `host-namespaces.md` [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L808-L809](docs/designs/kennel-operator.md#L808-L809) (item 19); items 27-30; design operator config; `docs/host-namespaces.md`
*   **Discrepancy Description:** The design specifies env vars and `AGENTFARM_DB_URL` from a Secret; `host-namespaces.md` says the webhook reads a `kennel-operator-config` ConfigMap. The plan resolves neither.
*   **Rationale:** The config source is undecided.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** One source of truth can be chosen.
*   ***Proposed Edit:*** See Edit E7.

### 8. Phases do not partition the file list [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L750-L763](docs/designs/kennel-operator.md#L750-L763) (Phases); [L765-L964](docs/designs/kennel-operator.md#L765-L964) (Target Files)
*   **Discrepancy Description:** The 81 target items are never assigned to the six phases, and the phase gates are not satisfiable in order.
*   **Rationale:** Each phase must leave the tree buildable/testable, but the plan gives no ordering.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** An item-to-phase mapping can be added.
*   ***Proposed Edit:*** See Edit E8.

### 9. The presets contract is undefined [`egm-implementation-readiness`] - Severity: Blocker

*   **Affected Scope:** [L789-L790](docs/designs/kennel-operator.md#L789-L790) (item 11); items 47/65; design config and Risks
*   **Discrepancy Description:** "Read-only Postgres preset resolution and bundle rendering" leaves the table schema/query, preset-ID selection, ConfigMap name, `data` layout, refresh/drift trigger, cache location, DB pool/secret mount, and migration application undefined.
*   **Rationale:** The implementer must design the contract.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The contract can be specified.
*   ***Proposed Edit:*** See Edit E9.

### 10. A blocking `SecretSynced` poll is ported into the controller [`egm-codebase-details`] - Severity: Blocker

*   **Affected Scope:** [L970](docs/designs/kennel-operator.md#L970) (Ports); design Secrets flow; `ANALYSIS.md` §9.2
*   **Discrepancy Description:** The Ports row says keep "`SecretSynced` waiting." The source polls every 1s for up to 30s. `ANALYSIS.md` §9.2 names this call as one the operator must replace with watches/`RequeueAfter`.
*   **Rationale:** Porting the poll blocks a reconcile worker.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The row can be corrected.
*   ***Proposed Edit:*** See Edit E10.

### 11. Control-plane create/name/onboarding mechanics are missing [`egm-implementation-readiness`] - Severity: Major

*   **Affected Scope:** [L842-L851](docs/designs/kennel-operator.md#L842-L851) (items 37, 41, 42); Handler Contracts; Authorization
*   **Discrepancy Description:** The plan omits `name` validation rules, behavior when the name exists but is owned by another user, ordering and partial-failure compensation, the per-request impersonating client, and the `UserCredentials` data-key contract.
*   **Rationale:** The implementer must invent these decisions.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The rules can be stated.
*   ***Proposed Edit:*** See Edit E11.

### 12. Status/phase mapping and TTL mechanics are missing [`egm-implementation-readiness`] - Severity: Major

*   **Affected Scope:** [L797-L804](docs/designs/kennel-operator.md#L797-L804) (items 16-17); [L811-L813](docs/designs/kennel-operator.md#L811-L813) (item 21); design phase enum
*   **Discrepancy Description:** `PhaseOf` returns fubotic's four phases; the `Kennel` enum adds `Pending` and `Deleting`. TTL warning emission, dedupe, requeue, and the test clock are unspecified.
*   **Rationale:** The mapping is a new design.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The transition table and TTL rules can be added.
*   ***Proposed Edit:*** See Edit E12.

### 13. RBAC rules and finalizer sequence are missing [`egm-implementation-readiness`] - Severity: Major

*   **Affected Scope:** [L821-L829](docs/designs/kennel-operator.md#L821-L829) (items 25-30); [L777-L779](docs/designs/kennel-operator.md#L777-L779) (item 6)
*   **Discrepancy Description:** `config/rbac/role.yaml` is generated, but the plan never enumerates the marker permissions or the finalizer's delete order and timeout.
*   **Rationale:** The implementer must infer the RBAC surface.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The rules can be listed.
*   ***Proposed Edit:*** See Edit E13.

### 14. The test plan lacks assertions and harness prerequisites [`egm-implementation-readiness`] - Severity: Major

*   **Affected Scope:** [L810-L820](docs/designs/kennel-operator.md#L810-L820) (items 20-24); [L961-L964](docs/designs/kennel-operator.md#L961-L964) (items 80-81); Verification Plan
*   **Discrepancy Description:** Tests are named by scenario but no case states what it asserts. envtest assets, webhook cert setup, fixtures, and the e2e stub behavior are missing.
*   **Rationale:** The tests cannot be written from the plan.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The assertions and setup can be added.
*   ***Proposed Edit:*** See Edit E14.

### 15. Deployment is defined twice with no source of truth [`egm-implementation-readiness`] - Severity: Major

*   **Affected Scope:** [L824-L829](docs/designs/kennel-operator.md#L824-L829) (items 28-30); [L944-L948](docs/designs/kennel-operator.md#L944-L948) (items 71-72)
*   **Discrepancy Description:** Deployment is defined in `config/` kustomize and `charts/kennel-operator` with no statement of which is authoritative. The chart's webhook TLS source is never chosen.
*   **Rationale:** The implementer must decide the packaging model.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** Kustomize can be designated authoritative.
*   ***Proposed Edit:*** See Edit E15.

### 16. Identifier rename and module path are incomplete [`egm-implementation-readiness`] - Severity: Major

*   **Affected Scope:** [L993-L1002](docs/designs/kennel-operator.md#L993-L1002) (Identifier Rename); control-plane items; Ports
*   **Discrepancy Description:** The rename table omits the Go module/import path and package renames, and the call sites of removed concepts inside ported files.
*   **Rationale:** Every ported file's imports are an open decision.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The module path and rewrite rule can be stated.
*   ***Proposed Edit:*** See Edit E16.

### 17. Duplicate port assignments [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L791-L793](docs/designs/kennel-operator.md#L791-L793), [L878-L879](docs/designs/kennel-operator.md#L878-L879), [L970](docs/designs/kennel-operator.md#L970), [L973](docs/designs/kennel-operator.md#L973), [L884](docs/designs/kennel-operator.md#L884)
*   **Discrepancy Description:** `internal/controller/secrets.go` and `internal/secrets/externalsecret.go` are both ported from the same file; `internal/auth/okta.go` and `internal/okta/mapper.go` both claim the Okta group mapper.
*   **Rationale:** The implementer must choose.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** One copy can be designated.
*   ***Proposed Edit:*** See Edit E17.

### 18. `internal/server/auth.go` is ported with no IAP-to-Okta delta [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L856-L857](docs/designs/kennel-operator.md#L856-L857) (item 45); design Authorization
*   **Discrepancy Description:** The source is IAP-specific. The design replaces IAP with Okta OIDC and adds `SubjectAccessReview` plus impersonation. The plan ports the file with no delta.
*   **Rationale:** The port cannot be used as-is.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The delta can be stated.
*   ***Proposed Edit:*** See Edit E17.

### 19. The validation boundary is undefined across four files [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L785-L786](docs/designs/kennel-operator.md#L785-L786), [L801-L802](docs/designs/kennel-operator.md#L801-L802), [L805-L807](docs/designs/kennel-operator.md#L805-L807), [L854-L855](docs/designs/kennel-operator.md#L854-L855)
*   **Discrepancy Description:** Image allowlist, resource bounds, runtime class, template contract, and gateway MCP roles appear in the webhook, `policy.go`, `profile.go`, and `validateCreate` with no statement of which is authoritative. The `maxSandboxesPerUser` cap must be removed in favor of `ResourceQuota`.
*   **Rationale:** The implementer must choose the validator.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The authoritative validator can be named.
*   ***Proposed Edit:*** See Edit E17.

### 20. `internal/secrets/writer.go` is missing and `backend.go` is mislabeled [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L875-L876](docs/designs/kennel-operator.md#L875-L876) (item 54); `ANALYSIS.md` §4, §6.3
*   **Discrepancy Description:** `SecretManagerAPI` is defined in `writer.go`; the implementation is the GCP client in `main.go`. The plan calls `backend.go` an implementation and omits `writer.go`.
*   **Rationale:** The credential write path has no file in the boundary.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The file can be added.
*   ***Proposed Edit:*** See Edit E17.

### 21. e2e build seams are missing [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L961-L964](docs/designs/kennel-operator.md#L961-L964) (items 80-81); `ANALYSIS.md` §9.15, §13.7
*   **Discrepancy Description:** The design keeps the `-tags e2e` fakes. The plan omits `internal/secrets/*_e2e.go`, `cmd/sandbox-controlplane/backends_e2e.go`, and `internal/feedback/memstore_e2e.go`.
*   **Rationale:** The kind e2e depends on them.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** They can be added.
*   ***Proposed Edit:*** See Edit E18.

### 22. `rex-connect`, `fubotic-acp`, and `/downloads/` are missing [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** control-plane items; `ANALYSIS.md` §11
*   **Discrepancy Description:** `ANALYSIS.md` lists both CLIs and `/downloads/` as externally observable behavior to preserve. The plan omits them.
*   **Rationale:** The port silently drops a served surface.
*   ***AI Suggestion:*** ESCALATE
*   ***Justification:*** Whether these surfaces are in scope for this release is the author's decision.
*   ***Proposed Edit:*** None until the author decides. Either add them or state they are intentionally dropped.

### 23. The embedded UI `/` behavior change is unstated [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L938-L940](docs/designs/kennel-operator.md#L938-L940) (item 70); `ANALYSIS.md` §6.7, §11
*   **Discrepancy Description:** The source serves the embedded Svelte UI at `/`. The plan moves the UI to a separate repository and lists no replacement for `/`.
*   **Rationale:** The control plane loses a served endpoint without the plan saying so.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The plan can state that `/` is removed or redirects.
*   ***Proposed Edit:*** See Edit E18.

### 24. The namespace orphan sweeper is missing [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L888-L889](docs/designs/kennel-operator.md#L888-L889) (item 62); design Namespace Lifecycle
*   **Discrepancy Description:** The design says the control plane owns a namespace sweeper. The plan only ports the key sweeper.
*   **Rationale:** The design's lifecycle contract has no implementation.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** A task can be added.
*   ***Proposed Edit:*** See Edit E18.

### 25. Metrics ownership is wrong [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L799-L800](docs/designs/kennel-operator.md#L799-L800) (item 15); design Observability
*   **Discrepancy Description:** The metric table includes router and control-plane metrics, but the whole table is assigned to the operator's `metrics.go`.
*   **Rationale:** The router and control-plane metrics are unowned.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** Ownership can be split.
*   ***Proposed Edit:*** See Edit E18.

### 26. Control-plane config has no field list [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L916](docs/designs/kennel-operator.md#L916) (item 65); design control-plane config; `ANALYSIS.md` §3.1
*   **Discrepancy Description:** Item 65 gives no fields, while the source config has about 40 fields.
*   **Rationale:** The implementer must design the config surface.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The fields can be listed.
*   ***Proposed Edit:*** See Edit E18.

### 27. Webhook split and rules are omitted [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L805-L807](docs/designs/kennel-operator.md#L805-L807) (item 18); [L818-L820](docs/designs/kennel-operator.md#L818-L820) (item 24); design Webhook
*   **Discrepancy Description:** The design requires two webhook entries with different `failurePolicy`, a `namespaceSelector`, and advisory rules. The plan lists one manifest and omits the rules and tests.
*   **Rationale:** The webhook cannot be implemented from the plan.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The entries and rules can be added.
*   ***Proposed Edit:*** See Edit E18.

### 28. Ports keep-lists are incomplete [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L970-L980](docs/designs/kennel-operator.md#L970-L980) (Ports)
*   **Discrepancy Description:** `secrets.go` omits `DeleteSandboxKey`; `gatewaykey.go` omits `newKey`/`issue`, `RefreshSandboxTeam`/`RefreshUserSandboxTeams`, and `Rotate`; `displayname.go` omits `GenerateDisplayName`.
*   **Rationale:** The finalizer and team-change paths need them.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The list can be corrected.
*   ***Proposed Edit:*** See Edit E18.

### 29. Port Deltas misdescribe the source [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L984-L991](docs/designs/kennel-operator.md#L984-L991) (Port Deltas)
*   **Discrepancy Description:** `sandbox_builder` "Imperative create" is wrong; `policy` "In-process cap" is in `create.go`; `secrets` "Direct Secret Manager writes" is in `writer.go`.
*   **Rationale:** The delta table misleads the implementer.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The rows can be corrected.
*   ***Proposed Edit:*** See Edit E18.

### 30. `kennel_controller.go` omits design-mandated behavior [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L777-L779](docs/designs/kennel-operator.md#L777-L779) (item 6)
*   **Discrepancy Description:** The one-liner omits T-3/T-2/T-1 warnings, `deletionPolicy: Retain`, `failedPodPolicy`, `shutdownTime` defaulting, `operatingMode`, watches, `requestID`, the finalizer timeout, and the `llm` cleanup.
*   **Rationale:** The implementer would miss required behavior.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The description can be expanded.
*   ***Proposed Edit:*** See Edit E18.

### 31. `user_controller.go` omits design-mandated behavior [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L780-L781](docs/designs/kennel-operator.md#L780-L781) (item 7)
*   **Discrepancy Description:** The one-liner omits `LimitRange`, `status.namespace`, conditions, `force`, finalizer ordering, and the orphan-candidate label.
*   **Rationale:** The implementer would miss required behavior.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The description can be expanded.
*   ***Proposed Edit:*** See Edit E18.

### 32. `sandbox_builder.go` omits behavior [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L782-L784](docs/designs/kennel-operator.md#L782-L784) (item 8); `ANALYSIS.md` §6.1
*   **Discrepancy Description:** `Build` also injects gateway env, mounts the presets ConfigMap, sets labels/annotations/lifecycle, and removes `ANTHROPIC_API_KEY`.
*   **Rationale:** The plan under-describes the builder.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The description can be expanded.
*   ***Proposed Edit:*** See Edit E18.

### 33. `lifecycle.go` omits conversation and backend deletion [`egm-codebase-details`] - Severity: Major

*   **Affected Scope:** [L844-L845](docs/designs/kennel-operator.md#L844-L845) (item 38)
*   **Discrepancy Description:** The design says `DeleteSandbox` deletes the `Kennel` and its conversations, and deletion removes the backend path. The plan says only "Delete on `Kennel` CRs."
*   **Rationale:** The cleanup behavior is missing.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The description can be expanded.
*   ***Proposed Edit:*** See Edit E18.

### 34. The controller inventory is inconsistent [`egm-style`] - Severity: Major

*   **Affected Scope:** [L750-L756](docs/designs/kennel-operator.md#L750-L756) (Phases); items 1, 6-7, 13
*   **Discrepancy Description:** "the two controllers" and the Phase 2 list omit `GatewayKeyReconciler` and omit `UserReconciler` from Phase 2.
*   **Rationale:** The controller inventory is inconsistent.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The list can be corrected.
*   ***Proposed Edit:*** See Edit E18.

### 35. The `SecretSynced` row contradicts the design [`egm-style`] - Severity: Major

*   **Affected Scope:** [L970](docs/designs/kennel-operator.md#L970) (Ports)
*   **Discrepancy Description:** "Keep ... `SecretSynced` waiting" contradicts the watch/`RequeueAfter` model; the row also lists symbols that do not belong in `secrets/externalsecret.go` and omits `DeleteSandboxKey`.
*   **Rationale:** The row misleads the implementer.
*   ***AI Suggestion:*** PROPOSE FIX
*   ***Justification:*** The row can be corrected.
*   ***Proposed Edit:*** See Edit E10.

## Nits

| ID | Finding | Suggestion |
| --- | --- | --- |
| 36 | Phase 2 omits `conditions.go`, `metrics.go`, `profile.go`, and `status.go`. | PROPOSE FIX (E8) |
| 37 | Phase 4 gate includes envtest, which needs `KUBEBUILDER_ASSETS`. | PROPOSE FIX (E8) |
| 38 | Verification envtest list omits TTL expiry. | PROPOSE FIX (E14) |
| 39 | Dependency versions are unpinned. | PROPOSE FIX (E3) |
| 40 | `Makefile` `generate` does not say it runs controller-gen and buf. | PROPOSE FIX (E4) |
| 41 | The intro says only the control plane is ported; the operator files are ported too. | PROPOSE FIX (E18) |
| 42 | CLI descriptions are thin: `login` omits the kubeconfig write; `doctor` is vague. | PROPOSE FIX (E18) |
| 43 | Team ConfigMap namespace is unstated. | PROPOSE FIX (E18) |
| 44 | The e2e uses a stub upstream controller, so the real contract is unverified. | DECLINE (stub is intentional) |
| 45 | The key-sweeper deployment mode is ambiguous. | PROPOSE FIX (E18) |
| 46 | `go.sum` is listed as hand-created; it is generated by `go mod tidy`. | PROPOSE FIX (E18) |
| 47 | The Makefile omits `lint`, envtest-assets, and proto targets. | PROPOSE FIX (E4) |
| 48 | Annotation/label keys are not inventoried. | PROPOSE FIX (E18) |
| 49 | `user_controller.go` omits the `force` annotation and orphan-candidate label. | PROPOSE FIX (E18) |
| 50 | "`make build` (authoritative)" is an unverifiable quality label. | PROPOSE FIX (E18) |
| 51 | One-word descriptions restate the filename. | DECLINE (cosmetic) |
| 52 | The operator chart description says "CRDs" but lists no CRD template. | PROPOSE FIX (E18) |
| 53 | Phase 4 under-describes the control-plane scope. | PROPOSE FIX (E8) |
| 54 | "OpenBao and Vault are deferred" conflicts with the design's supported backends. | PROPOSE FIX (E18) |
| 55 | The Phase 1 gate runs `make manifests` before the Makefile is assigned. | PROPOSE FIX (E8) |

## Proposed Edit Blocks

### Edit E1: Router plan (ESCALATE)

No edit until the author chooses the router source location. After that, add a `#### Router` section with the source path, the files to modify, a phase, and a two-key-ring/unknown-`kid` gate.

### Edit E2: `overrides` schema

Add to the CRD Schemas:

```markdown
**`overrides`:** `image` (string), `command` ([]string), `args` ([]string),
`env` (map[string]string), `ports` ([]int32), `resources` (corev1.ResourceRequirements),
`workspace` (resource.Quantity), `shmSize` (resource.Quantity). All fields are
optional pointers; maps merge, lists replace, scalars replace. CEL enforces
`ports` 1-65535 and `shmSize` <= `MaxShm`; the webhook enforces image, env
prefix, and resource bounds.
```

### Edit E3: Upstream modules

Replace item 34 with:

```markdown
34. `go.mod`, `go.sum` (Create). One module at the repo root,
    `github.com/agent-farm/agent-farm`. Dependencies include
    `sigs.k8s.io/controller-runtime` v0.25.2, `k8s.io/api` v0.37.1,
    `agents.x-k8s.io/api` (the upstream Sandbox module), and
    `external-secrets.io/api` (the ExternalSecret/SecretStore module). Register
    all schemes in `main.go`.
```

### Edit E4: Proto target

Replace item 63 with:

```markdown
63. `proto/sandbox/v1/{sandbox,conversation,preset,team,feedback}.proto` (Create,
    copied from `fubotic/ctrl-plane/proto/sandbox/v1`). Add `MintToken` and the
    `name` field to `sandbox.proto`. Add `buf.yaml` and `buf.gen.yaml` with the
    `go_package_prefix` override for the new module path.
```

Add to the Makefile targets: `proto` (runs `buf generate`), `lint`, and
`envtest-assets`.

### Edit E5: Gateway-key ConfigMap contract

Add to the Config and Object Schemas:

```markdown
The `llm` ConfigMap name is `<namespace-hash>-<kennel>-gateway-key`, where
`<namespace-hash>` is the 32-hex hash from `u-<hash>`. `data` keys: `key`
(the `agw_sk_` value), `keyHash` (SHA-256 hex of the key), `owner`, `team`,
`models`, `profile`, `sandbox`, and `kind`. The key is 32 random bytes,
base64url-encoded after the `agw_sk_` prefix. The operator writes the key once
and does not rotate it on reconcile; it rotates only when the owner or team
changes.
```

### Edit E6: Key-ring publisher

Add item 66a:

```markdown
66a. `internal/token/keyring.go` (Create). Publishes the
`agent-sandbox-system/agentfarm-router-keys` ConfigMap with `active.pub` and
`previous.pub`; rotates on startup when the active key is older than 90 days,
and on an admin endpoint. Mount it in the router and control plane.
```

### Edit E7: Operator config source

Replace item 19 with:

```markdown
19. `internal/operator/config/config.go` (Create). Reads the
    `agent-sandbox-system/kennel-operator-config` ConfigMap; keys:
    `allowedImagePrefixes`, `maxCPU`, `maxMemory`, `maxWorkspace`, `maxShm`,
    `gatewayMCPRoles`. `dbURL` is read from the `agentfarm-db` Secret. The
    webhook reads the same ConfigMap through the manager.
```

### Edit E8: Phase mapping

Replace the Phases section with a mapping table:

```markdown
| Phase | Items | Gate |
| --- | --- | --- |
| 1: Types and manifests | 2-5, 25-34 | `go build ./...`, `make manifests` |
| 2: Operator controllers | 6-17, 20-23 | envtest create/update/delete |
| 3: Webhook and config | 18-19, 24 | webhook envtest |
| 4: Control plane | 35-66 | `go test ./internal/...` |
| 5: CLI | 67-69 | CLI tests |
| 6: Packaging and e2e | 70-81 | `make test-e2e` |
```

### Edit E9: Presets contract

Replace item 11 with:

```markdown
11. `internal/controller/presets.go` (Create). Reads the `presets` table
    (`id`, `kind`, `slug`, `name`, `body`) through `internal/preset`; selects
    rows by `Kennel.spec.presets`; renders the
    `<kennel>-presets` ConfigMap with keys `persona.md`, `skills/<slug>.md`, and
    `guardrails.md`. Requeues every 5 minutes because Postgres is unwatched.
    The read-only DB Secret is `agentfarm-presets`; the pool is 10.
```

### Edit E10: `SecretSynced` watch

Replace the `secrets.go` Ports row with:

```markdown
| `internal/controller/secrets.go` | `fubotic/ctrl-plane/internal/secrets/externalsecret.go` | Keep `Ensure`, `EnsureGatewayKey`, `EnsureSandboxKey`, `DeleteSandboxKey`, and `SweepSandboxKeys`; replace the `SecretSynced` poll with a watch and `RequeueAfter`. |
```

### Edit E11: Control-plane create/name/onboarding

Add to the Handler Contracts:

```markdown
`name` must be a DNS-1123 label, 1-63 characters. If the name exists and is
owned by the caller, return the existing `Kennel`; if it is owned by another
user, return `AlreadyExists`. Order: write credentials, create the `Kennel`,
read status, mint the token; on a partial failure, delete the `Kennel` and
return the error. The impersonating client is created per request and cached by
token hash. `UserCredentials` keys: `backendURL`, `username`, `password`.
```

### Edit E12: Status/phase/TTL

Add to the Controllers:

```markdown
Phase mapping: `Pending` (no `Sandbox`), `Provisioning` (Sandbox not ready),
`Ready` (Sandbox ready), `Suspended` (`operatingMode: Suspended`), `Failed`
(Sandbox failed), `Deleting` (deletion timestamp set). TTL warnings are Events
at T-3/T-2/T-1 days, deduped by the `agentfarm.dev/ttl-warning` annotation;
requeue at the next warning or `shutdownTime`. Inject `clock.Clock` for tests.
```

### Edit E13: RBAC and finalizer

Add to the Target Files:

```markdown
25a. `config/rbac/role.yaml` markers: `kennels`/`users`/`namespaces`
    (get/list/watch/create/update/delete, finalizers), `sandboxes`
    (get/list/watch/create/update/delete), `externalsecrets`/`secretstores`
    (get/list/watch/create/update/delete), `secrets` (get/create/update/delete),
    `configmaps` in `llm` (get/create/update/delete), `events` (create),
    `leases` (get/create/update). Finalizer order: gateway-key Secret, `llm`
    ConfigMap, presets ConfigMap, `ExternalSecret`, `Sandbox`; 5-minute timeout.
```

### Edit E14: Test plan

Add to the Verification Plan:

```markdown
Each controller test asserts the child object set, the `Kennel` phase and
conditions, and the requeue result. envtest requires `KUBEBUILDER_ASSETS`;
webhook tests install a self-signed cert. The e2e stub sets `Sandbox` conditions
`Ready=True` and creates a fake pod. Bootstrap `templates` and `llm` namespaces
and a `SandboxTemplate` fixture before the e2e.
```

### Edit E15: Deployment source

Add to the Target Files:

```markdown
Kustomize (`config/`) is authoritative; `charts/kennel-operator` is rendered
from it. The webhook uses cert-manager; the chart's `templates/webhook.yaml`
references the `agentfarm-webhook-cert` Secret.
```

### Edit E16: Module path and rename

Replace the Identifier Rename intro with:

```markdown
The target module path is `github.com/agent-farm/agent-farm`; rewrite imports
from `github.com/fubotv/fubotic/...` to it. The rename table also covers
`fubotic-purpose`/`fubotic-sandbox`/`fubotic-owner` labels, `x-fubotic-*`
headers, the `fubotic/` model prefix, and the `agw-sbx-`/`agw-key-`/`agw-proxy-`
prefixes.
```

### Edit E17: Duplicate ports, auth, validation, writer

- Designate `internal/controller/secrets.go` as the only `externalsecret.go`
  port; drop the control-plane copy.
- Designate `internal/okta/mapper.go` as the only Okta group mapper.
- Add `internal/server/auth.go` to Port Deltas: replace `RequireIAPUser` with
  Okta OIDC plus `SubjectAccessReview` and impersonation.
- Name the webhook as the authoritative validator; `policy.go` and `profile.go`
  are helpers; remove the `maxSandboxesPerUser` check from `validateCreate`.
- Add `internal/secrets/writer.go` (Create) and relabel `backend.go` as the GCP
  implementation.

### Edit E18: Remaining plan fixes

- Add the `-tags e2e` files to the target list.
- State that `/` is removed; the UI is separate.
- Add the namespace sweeper task.
- Split metric ownership: operator, control plane, router.
- Add the control-plane config field list.
- Add both webhook entries and their rules.
- Correct the Ports keep-lists and Port Deltas.
- Expand the `kennel_controller.go`, `user_controller.go`,
  `sandbox_builder.go`, and `lifecycle.go` descriptions.
- Fix the controller inventory to name `KennelReconciler`, `UserReconciler`, and
  the gateway-key helper.
- Correct `go.sum` to generated; add `lint`, `envtest-assets`, and `proto`
  targets; add the annotation/label inventory.
- Add the `force` annotation and orphan-candidate label to `user_controller.go`.
- Remove the "authoritative" label from `make build`.
- Add the CRD template to the operator chart or remove "CRDs" from its
  description.
- Mark OpenBao/Vault as follow-up in the design.
- Assign the Makefile to Phase 1.
