# Consolidated Review Report

**Target:** `docs/designs/kennel-operator.md`
**Mode:** Consolidated report, all review rubrics (uninterrupted)
**Semantic boundary:** line 443. FeatureRange 1-442; DetailedRange 443-595.
**Baseline context:** none beyond the target document (no relative links in the document).

## Reviewer Status

| Stage | Reviewer | Status |
| --- | --- | --- |
| 5: Initial Zoom Out | `egm-zoom-out` | completed |
| 5: Initial Zoom Out | `egm-inventive-catalyst` | completed |
| 6: Comprehension | `egm-comprehension` | completed |
| 7: Critic | `egm-design` | completed |
| 7: Critic | `egm-structural` | completed |
| 7: Critic | `egm-style` | completed (retry after first run exceeded token limit) |
| 8: Intermediate Zoom Out | `egm-zoom-out` | completed |
| 9: Implementation Readiness | `egm-implementation-readiness` | completed |
| 9: Implementation Readiness | `egm-codebase-details` | completed |
| 9: Implementation Readiness | `egm-style` | completed |

## Summary

The design's core topology is coherent: a `Kennel` CRD reconciled into the upstream `Sandbox`, per-user namespaces for read isolation, and a thin request-serving control plane. It is not implementation-ready. The Detailed Implementation Plan is a file inventory with no schemas, no phases, and no build/test gates. Several cross-component contracts are unresolved: who creates `UserCredentials`, who cleans up conversations and backend secrets on every delete path, who may mint a token for a sandbox, and how the router signing key rotates. The document also duplicates and regresses against `DESIGN.md` and `design_draft.md`, and it relocates the lifecycle single point of failure into a single operator replica behind a fail-closed webhook.

Counts: **16 Blockers, 32 Majors, 33 Nits.**

Highest-risk themes:

1. Ownership and lifecycle gaps: `UserCredentials`, conversations, orphan sweeper, TTL deletion.
2. Authorization and isolation contradictions: `MintToken`, team-lead RoleBindings, tenant RBAC.
3. The implementation plan is not actionable: no schemas, no phases, no test cases.
4. No single source of truth: the design exists in four places and regresses against `DESIGN.md`.
5. Availability: one active operator plus `failurePolicy: Fail` is a cluster-wide write SPOF.

## Blockers

### B1. No single source of truth; the design regresses against `DESIGN.md`

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" item 65 — "Create `docs/designs/kennel-operator.md`". Verified: `design_draft.md` is byte-identical to the target (`diff` clean), and `DESIGN.md` is 706 lines versus the target's 595.
- **Finding:** The document under review is listed as a file to create. `design_draft.md` is a duplicate, `DESIGN.md` is a superset, and `docs/host-namespaces.md` restates the topology and namespace lifecycle. The target drops the RBAC matrix, webhook spec, and upgrade-path detail that `DESIGN.md` contains.
- **Recommendation:** Pick one authoritative document, mark the others as redirects or delete them, and reconcile the target against `DESIGN.md` before any downstream artifact (`parity.md`, `operator.md`, `cli.md`) forks from a stale copy.
- **Sources:** S5-1, S8-prior.

### B2. No failure-mode analysis or consolidated risk register

- **Citation:** `docs/designs/kennel-operator.md` § "Security" — "Two accepted risks are documented". No Risks/Mitigations section exists in the document.
- **Finding:** The spec names two accepted risks but does not analyze operator, webhook, ESO, backend, Postgres, router, or API-server failure modes, and it does not state blast radius or mitigation. The "two accepted risks" claim reads as exhaustive when it is not.
- **Recommendation:** Add a Risks & Mitigations table (failure mode, blast radius, mitigation, owner), and stop claiming the accepted-risk list is complete.
- **Sources:** S7D-1, S7S-1, S7style-5.

### B3. No authorization model for `MintToken` or tenant-facing RBAC

- **Citation:** `docs/designs/kennel-operator.md` § "Router and tokens" — "A `MintToken` RPC serves direct-to-Kubernetes clients"; § "Security" — "Okta OIDC to Kubernetes RBAC".
- **Finding:** `MintToken` mints a data-plane credential bound to a sandbox's namespace/name/UID, but the document never says the control plane verifies the caller owns that `Kennel`. Any authenticated user could mint a token for another user's sandbox. Separately, nothing states who may create or mutate `User`, `ResourceQuota`, `LimitRange`, `NetworkPolicy`, or `SecretStore` in a user namespace; if a user can edit their own quota, the cap is void.
- **Recommendation:** State the RBAC matrix for tenant-facing identities and the ownership check on `MintToken`.
- **Sources:** S7D-2.

### B4. Single active operator plus fail-closed webhook is a cluster-wide write SPOF

- **Citation:** `docs/designs/kennel-operator.md` § "Components" — "One leader-elected instance, cluster-wide"; § "Security" — "`failurePolicy: Fail`".
- **Finding:** While the operator is down or failing over, no `Kennel` can be created or updated and no reconcile progresses. The document presents `failurePolicy: Fail` as a security property without acknowledging the availability trade-off.
- **Recommendation:** State the replica count, failover behavior, and an availability target; either justify `Fail` against a measured webhook outage budget or scope the webhook rules so non-security updates are not blocked.
- **Sources:** S7D-3, S5I-5.

### B5. The implementation plan fails the Zero-Decision Rule and has no phases

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" — "APIs and schemas are described." The section is a flat list of 71 items.
- **Finding:** The plan provides one-line file summaries and defers every schema, signature, and rule to the implementer. It has no phases, no dependency ordering, and no statement that any intermediate state builds or tests. Mutually dependent items (`zz_generated.deepcopy.go`, CRD manifests, controllers, `proto/` and `gen/`) are left for the implementer to sequence.
- **Recommendation:** Inline the concrete definitions or cite exact section anchors, and partition the work into phases with build/test gates and write allowlists.
- **Sources:** S9IR-1, S9IR-2, S9CD-1, S5-10.

### B6. CRD schemas are named but not defined

- **Citation:** `docs/designs/kennel-operator.md` § "CRDs" and § "Detailed Implementation Plan" item 3 — "`Kennel` spec/status, CEL markers, printer columns, defaults."
- **Finding:** Missing: Go types and JSON tags; required vs optional; enum values (`operatingMode`, `failedPodPolicy`, `credentials.backend`); defaults (`shutdownTime`); the actual CEL expressions; printer column names/JSONPaths/priority; `+kubebuilder` markers and the `status` subresource; shapes for `overrides`, `presets`, `gatewayMCP.servers`, `credentials.secretRef`, and `GatewayKey.models`.
- **Recommendation:** Define each field's type, requiredness, allowed values, default, and validation before implementation.
- **Sources:** S9IR-3, S9CD-7, S7D-15, S6-20.

### B7. The `SandboxTemplate` contract is never defined

- **Citation:** `docs/designs/kennel-operator.md` § "CRDs" — "`Profile` is not a CRD; `SandboxTemplate` is the source of truth"; § "Controllers" — "resolve the `SandboxTemplate`".
- **Finding:** The central input to both `sandbox_builder.go` and the validating webhook is undefined. Missing: which template fields the operator reads, the template-to-upstream `Sandbox` field mapping, override merge semantics, the upstream `Sandbox` apiVersion/kind and Go module path, and the exact contract the webhook enforces.
- **Recommendation:** Add a template-to-`Sandbox` mapping table and define the webhook contract precisely.
- **Sources:** S9IR-4, S6-2, S6-6.

### B8. Conditions and metrics have no content

- **Citation:** `docs/designs/kennel-operator.md` § "Observability" — "the metric table is bounded"; § "Detailed Implementation Plan" items 16-17.
- **Finding:** `conditions.go` and `metrics.go` are named but not specified. Missing: condition type names, reason strings, cause enum values, ordering, redaction rules, `requestID` propagation; metric names, types, label sets, and cardinality bound. The `why` CLI and e2e assertions depend on these exact strings.
- **Recommendation:** Define the condition taxonomy and metric table in the design, or move them into a referenced appendix.
- **Sources:** S9IR-5, S9CD-6, S9CD-24, S7style-7.

### B9. The proto/API change is one sentence

- **Citation:** `docs/designs/kennel-operator.md` § "Rollout and Rollback" — "adds `MintToken` and the required `name` field"; § "Detailed Implementation Plan" item 55.
- **Finding:** Missing: `MintTokenRequest`/`MintTokenResponse` field names, types, and field numbers; the `name` field number in `CreateSandboxRequest`; mint scope inputs; error codes; and the concrete `CreateSandbox` response shape. Verified: the current `CreateSandboxRequest` uses fields 1-12 and has no `MintToken`.
- **Recommendation:** Specify the full proto diff, including field numbers and error codes, before implementation.
- **Sources:** S9IR-6, S9CD-8, S9CD-26, S8-12.

### B10. No component creates the `UserCredentials` Secret

- **Citation:** `docs/designs/kennel-operator.md` § "Secrets flow" — "the operator creates the per-user `SecretStore` from the `UserCredentials` Secret"; § "Topology" lists the Secret in `u-<hash>`.
- **Finding:** No component is stated to create `UserCredentials`, and no task in the plan creates it. `onboarding.go` creates only the `User` CR. The credentials flow cannot be traced end to end.
- **Recommendation:** Name the writer, its contents, and its lifecycle, or state that it is pre-provisioned out-of-band and define the reconciler's behavior when it is absent.
- **Sources:** S5-11, S6-3, S7D-16, S9IR-7, S9CD-7.

### B11. The CLI `create` path conflicts with the control-plane credential write

- **Citation:** `docs/designs/kennel-operator.md` CUJ 1 — "They run `agent-farm create` with a profile, repository, and credentials"; § "Detailed Implementation Plan" item 60 — "`create` writes a `Kennel`"; item 36 — "`CreateSandbox` validates, writes credentials to the backend, creates the `Kennel`".
- **Finding:** If the CLI writes the `Kennel` directly, the control plane never writes the credentials, and the `ExternalSecret` has nothing to sync. CUJ 1's "with ... credentials" step has no writer.
- **Recommendation:** State whether `create` calls `CreateSandbox` or writes credentials itself, and how it obtains a token in the direct path.
- **Sources:** S8-2, S9IR-8, S9CD-21.

### B12. The control plane still owns `Kennel` CRUD, contradicting the Non-Goal

- **Citation:** `docs/designs/kennel-operator.md` § "Non-Goals" — "A control plane that owns `Kennel` CRUD"; § "Control plane changes" — "`CreateSandbox` ... creates the `Kennel`", "`DeleteSandbox` deletes the `Kennel`", "`SuspendSandbox`/`ResumeSandbox` patch `Kennel.spec.operatingMode`".
- **Finding:** The design's central claim is that clients talk directly to Kubernetes, but the control plane remains a CRUD writer. "Direct client access" is true only for clients that bypass the control plane.
- **Recommendation:** Either remove the CRUD methods or restate the non-goal to describe the control plane as a convenience facade.
- **Sources:** S8-1.

### B13. TTL deletion bypasses the only cleanup path

- **Citation:** `docs/designs/kennel-operator.md` CUJ 4 — "the controller deletes the `Kennel`"; § "Control plane changes" — "`DeleteSandbox` deletes the `Kennel` and its conversations"; § "Secrets flow" — the `<kennel>-mcp` `ExternalSecret`.
- **Finding:** A TTL-expired `Kennel` bypasses the sole path that deletes conversations/A2A rows. The `ExternalSecret` deletion policy is never specified, and ESO defaults to `Retain`, so the backend MCP secret survives.
- **Recommendation:** Make `Kennel` deletion the single trigger for all cleanup: the control plane watches `Kennel` deletions (or a reaper keyed on UID) to purge conversations/A2A, and the operator sets `deletionPolicy: Delete` or runs an explicit backend delete in the finalizer.
- **Sources:** S5I-3, S7D-8, S8-3.

### B14. Router signing key forces lockstep deploys and has no rotation

- **Citation:** `docs/designs/kennel-operator.md` § "Rollout and Rollback" — "The router's public key must match the control plane's signing key"; § "Router and tokens" — a single Ed25519 key.
- **Finding:** A single key with no `kid` or key set makes rotation a flag day across control plane and router and forces the three components to "revert together." A key compromise yields the ability to mint a valid token for any sandbox.
- **Recommendation:** Sign with a `kid` and publish a key set (JWKS or mounted key-ring ConfigMap) holding active and previous public keys; the router accepts any key in the set and fails closed on an unknown `kid`. Add a rotation and compromise runbook.
- **Sources:** S5I-4, S7D-9.

### B15. Team-lead RoleBindings break the read-isolation goal

- **Citation:** `docs/designs/kennel-operator.md` § "Topology" — "The `User` controller creates a RoleBinding in each user namespace for each team's lead group"; § "Goals" — "Read isolation."
- **Finding:** Team leads can read every team member's `Kennel`, status, and Secrets. The design documents only the gateway-key exposure as an accepted risk; the broader `Kennel` read exposure is unstated.
- **Recommendation:** Scope the team-lead RoleBinding to exclude `Kennel`s and Secrets, or state the exception in the Goals and Security sections.
- **Sources:** S7D-10, S8-4.

### B16. The router is declared out of scope but is part of the rollback unit

- **Citation:** `docs/designs/kennel-operator.md` § "Non-Goals" — "The router change is a dependency, not this project"; § "Rollout and Rollback" — "operator + control plane + router revert together."
- **Finding:** A project cannot roll back a component it does not own. The version-skew matrix cannot resolve this boundary contradiction.
- **Recommendation:** Either bring the router change into scope or exclude the router from the rollback unit and state the compatibility contract instead.
- **Sources:** S8-5.

## Majors

### M1. `GatewayKey` is a 1:1 child CRD with two writers

- **Citation:** `docs/designs/kennel-operator.md` § "CRDs" (`GatewayKey`); § "Controllers" — "`KennelReconciler` ... owns ... the `GatewayKey`"; "`UserReconciler` ... `GatewayKey.spec.team`".
- **Finding:** The relationship is strictly 1:1, the key is derived from the sandbox name, and two controllers write one object's spec. Team membership is stored three times (`User.spec.team`, the namespace label, `GatewayKey.spec.team`) with no source of truth.
- **Recommendation:** Drop the CRD and keep the Secret/ConfigMap as owned children of `Kennel`; derive team from the `User` or namespace label and use a single writer.
- **Sources:** S5-2, S5-3, S5I-2.

### M2. The operator reads Postgres to render presets

- **Citation:** `docs/designs/kennel-operator.md` § "Controllers" — "resolve the presets bundle from the read-only Postgres store and write the ConfigMap"; § "Data flow" shows `op -->|read presets| backend`.
- **Finding:** This couples reconciliation to an application database schema and adds a DB URL to operator config. The per-Kennel ConfigMap derives from state that is neither in the cluster nor watched, so it cannot be reproduced or diffed from cluster state, and preset edits never trigger reconcile. The data-flow diagram also contradicts the prose by pointing presets at the secrets backend.
- **Recommendation:** Make presets a watched object (a CRD, or a ConfigMap in `agent-sandbox-system` matching the team/API-key pattern), written by the control plane and watched by the operator. Specify failure behavior when the store is unavailable.
- **Sources:** S5-4, S5I-1, S7D-6, S9IR-15, S9CD-37.

### M3. `SecretsBackend` with three implementations is speculative

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" item 51 — "`SecretsBackend` interface and the Secret Manager, OpenBao, and Vault implementations"; § "Secrets flow".
- **Finding:** No OpenBao or Vault code exists in the workspace, and `fubotic/ctrl-plane/internal/secrets/writer.go` already defines a narrow write-only seam. The write-only interface cannot verify idempotency or drift anyway.
- **Recommendation:** Ship one backend behind the existing interface; add a second when a second is required.
- **Sources:** S5-5.

### M4. Existing packages are re-proposed and the port inventory is incomplete

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 14, 15, 42, 54, and the control-plane items 34-58. Verified: `fubotic/ctrl-plane/internal/{okta,gatewaykey,apikey,keysweep,secrets,sandbox}` exist, including `secrets/externalsecret.go`, `sandbox/profile.go`, `sandbox/status.go`, and `server/validate.go`.
- **Finding:** `secrets.go`, `gatewaykey.go`, `apikeys.go`, and `auth/okta.go` duplicate existing packages. The plan also omits load-bearing files wired in `fubotic/ctrl-plane/cmd/sandbox-controlplane/main.go`: `internal/okta/*`, `internal/compat/*`, `internal/apikey/apikey.go`, `internal/gatewaykey/*`, `internal/telemetry/*`, `internal/keysweep/*`, `internal/server/{auth.go,validate.go}`, `internal/a2a/{errors.go,notify.go,sandboxes.go,config/config.go}`, `internal/sandbox/{profile.go,status.go}`, `internal/sandbox/sandboxtest/template.go`, `internal/secrets/{externalsecret.go,writer.go}`, and the e2e backend/config files.
- **Recommendation:** Mark each as a port with its source path and state what changes. Do not re-derive `Describe`, `validateCreate`, or `PhaseOf`.
- **Sources:** S5-6, S8-6, S9CD-3, S9CD-21, S9CD-33.

### M5. The orphan sweeper is promised but never planned

- **Citation:** `docs/designs/kennel-operator.md` § "Goals" — "orphan sweeper"; no task in § "Detailed Implementation Plan" implements it. Verified: `fubotic/ctrl-plane/internal/keysweep/*` and `cmd/key-sweeper` exist.
- **Finding:** The design calls the sweeper required, and `DeleteSandbox` only deletes the `Kennel` and conversations, so backend secrets are orphaned unless the sweeper exists. The plan cannot satisfy its own goal.
- **Recommendation:** Port `internal/keysweep` and `cmd/key-sweeper` explicitly, or drop the claim.
- **Sources:** S5-7, S6-10, S8-6, S9IR-21.

### M6. The `keyedMutex` is never replaced

- **Citation:** `docs/designs/kennel-operator.md` § "The Problem" — "in-process `keyedMutex`"; § "Control plane changes" keeps `CreateSandbox`, `ResumeSandbox`, and `DeleteSandbox` in the control plane.
- **Finding:** The design moves the cap to `ResourceQuota` but never states what replaces the mutex or whether the control plane runs multiple replicas. The three call sites that take the lock remain.
- **Recommendation:** State the replacement (client-supplied name as idempotency key, conditional backend create) and the replica count, or drop the claim that single-replica limits are resolved.
- **Sources:** S5-8, S7D-14.

### M7. `Kennel.spec.overrides` re-implements the upstream pod surface

- **Citation:** `docs/designs/kennel-operator.md` § "CRDs" — `overrides` with `image`, `command`, `args`, `env`, `ports`, `resources`, `workspace`, `shmSize`.
- **Finding:** This is a parallel schema for `SandboxTemplate` fields. Every upstream `agent-sandbox` schema change now needs a matching `Kennel` change plus a webhook rule.
- **Recommendation:** Prefer a small set of named knobs (image, resources) or an embedded upstream spec fragment, and let the template carry the rest.
- **Sources:** S5-9.

### M8. Cache-bounding claim is false and hash ConfigMaps grow unbounded

- **Citation:** `docs/designs/kennel-operator.md` § "Performance" — "The operator cache is bounded with label selectors and `ByObject`"; "Gateway-key hash ConfigMaps are one per sandbox in `llm`".
- **Finding:** The operator must watch every `Kennel` in every user namespace, every upstream `Sandbox`, every gateway-key Secret, and every hash ConfigMap; label selectors cannot bound a watch whose purpose is to see all objects. One hash ConfigMap per sandbox is unbounded growth in a namespace agentgateway must load, with no threshold or reload-cost analysis.
- **Recommendation:** State the actual memory model and per-object cost, and quantify the ConfigMap count at target scale with a trigger for batching.
- **Sources:** S7D-4, S7D-5.

### M9. TTL expiry destroys the workspace with no grace period

- **Citation:** `docs/designs/kennel-operator.md` CUJ 4 — "the controller deletes the `Kennel`; the owner reference deletes the upstream `Sandbox` and the workspace."
- **Finding:** This is silent, irreversible destruction of a developer's working tree with no grace period, notification, extension path, or archive.
- **Recommendation:** Make expiry suspend rather than delete, or specify a warning window, an extend API, and a retention/export step before the volume is reclaimed.
- **Sources:** S7D-7.

### M10. The pod can start before ESO syncs credentials

- **Citation:** `docs/designs/kennel-operator.md` § "Secrets flow" — "which ESO syncs into a Kubernetes Secret the pod mounts."
- **Finding:** The document never states that the upstream `Sandbox` is withheld until `ExternalSecret` reports synced. A pod can start with missing MCP credentials and fail opaquely.
- **Recommendation:** Make the sync gate explicit in the reconcile ordering and in the `Kennel` conditions.
- **Sources:** S7D-11.

### M11. Alternatives appeal to authority and the premise is untested

- **Citation:** `docs/designs/kennel-operator.md` § "Alternatives Considered" — every rejection is prefixed "Rejected by author"; no alternative evaluates "fix the control plane in place."
- **Finding:** The standard requires concrete technical or scope trade-offs, not person-attribution. Several rationales are circular or restate the decision. The three stated problems could plausibly be addressed by making the existing control plane HA and persisting desired state, without a CRD and a second binary.
- **Recommendation:** Rewrite each rejection as a falsifiable technical claim, and add alternatives for "fix the control plane in place," TTL-delete versus suspend-on-expiry, and one cluster-wide operator versus sharded operators.
- **Sources:** S7D-12, S7D-13, S7S-4, S7style-1.

### M12. Sandbox pod security is unspecified

- **Citation:** `docs/designs/kennel-operator.md` § "Security" — "per-user namespaces for read isolation"; § "Topology" lists a `NetworkPolicy` with no content.
- **Finding:** Sandboxes execute untrusted developer code. No Pod Security Standard, seccomp/AppArmor profile, runtime class (gVisor/Kata), or egress allowlist is stated.
- **Recommendation:** Specify the pod security context, the egress policy (LLM gateway, backend, internet), and the escape/containment assumptions.
- **Sources:** S7D-17.

### M13. `Open Questions` is empty despite unresolved items

- **Citation:** `docs/designs/kennel-operator.md` § "Open Questions" — "None at this time."
- **Finding:** Quota values, signing-key rotation, `MintToken` authorization, conversation cleanup on direct delete, `UserCredentials` provenance, and override bounds are all unresolved. An empty section signals the opposite of readiness.
- **Recommendation:** Move these into Open Questions or resolve them in place.
- **Sources:** S7D-18.

### M14. Five operational contracts are promised, two are documented

- **Citation:** `docs/designs/kennel-operator.md` § "Goals" — "Operational contracts" lists observability, compatibility, UX, secrets broker, and namespace lifecycle. Only observability and compatibility/rollback have sections.
- **Finding:** There is no section for the `agent-farm` CLI, the secrets broker (idempotency, drift, deletion), or namespace lifecycle (eager creation, orphan sweeper, admin-only `force`). A fresh reader is promised five contracts and can navigate to two.
- **Recommendation:** Add H3 sections or demote the bullet to a forward pointer.
- **Sources:** S7S-2.

### M15. Zero hyperlinks; bare references do not resolve

- **Citation:** `docs/designs/kennel-operator.md` § "Additional Resources" lists `ANALYSIS.md`, `DESIGN.md`, `concepts_brief.md`, and `fubotic/ctrl-plane` as bare code spans. The document contains no Markdown links.
- **Finding:** The three root files do not resolve from `docs/designs/`, and the fubotic path is unlinked.
- **Recommendation:** Use relative links (`../../ANALYSIS.md`, `../../DESIGN.md`, `../../concepts_brief.md`, `../host-namespaces.md`) and link the fubotic reference.
- **Sources:** S7S-3, S7D-20, S7style-9.

### M16. Team change strands the backend MCP secret path

- **Citation:** `docs/designs/kennel-operator.md` CUJ 6; § "Secrets flow" — "backend path `teams/<team>/users/<hash>/mcp`".
- **Finding:** CUJ 6 updates namespace labels, team-lead RoleBindings, and `GatewayKey.spec.team`, but not the `SecretStore`/`ExternalSecret` path. After a team change the `ExternalSecret` still points at the old team path, so credentials are stranded or the sync fails.
- **Recommendation:** Add a migration step or make the path team-independent.
- **Sources:** S8-3.

### M17. `charts/sandbox-controlplane` duplicates the existing `charts/ctrl-plane`

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" item 63. Verified: `fubotic/charts/ctrl-plane` exists.
- **Finding:** The existing chart already deploys the control plane with Deployment, Service, ConfigMap, RBAC, NetworkPolicy, and the ExternalSecrets for feedback/presets/conversations/telemetry/Okta. The design proposes a new chart from scratch and omits those ExternalSecrets, so it is both a duplicate and a regression.
- **Recommendation:** Port/adapt the existing chart.
- **Sources:** S8-7.

### M18. Config, webhook, secrets, and `User`-controller schemas are undefined

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 9, 13-15, 18-19, 57.
- **Finding:** No schemas or rules are specified for: operator/control-plane config fields, env var names, defaults, and validation; webhook rules for template contract, owner binding, image allowlist, resource bounds, gateway MCP roles, `sideEffects`, `admissionReviewVersions`, `timeoutSeconds`, and `namespaceSelector`; `SecretStore`/`ExternalSecret` and gateway-key Secret/ConfigMap names, labels, keys, and metadata; preset bundle ConfigMap name/keys/mount path; and `User` controller RBAC subjects, `ResourceQuota`/`LimitRange` values, `NetworkPolicy` rules, namespace finalizer, and `force` handling.
- **Recommendation:** Define each schema and rule before implementation.
- **Sources:** S9IR-10, S9IR-11, S9IR-13, S9IR-14, S9CD-7, S9CD-25.

### M19. No error-handling strategy

- **Citation:** `docs/designs/kennel-operator.md` § "Controllers" — "requeue for TTL and pending dependencies."
- **Finding:** No requeue intervals, transient-vs-terminal classification, backoff, Event-versus-condition policy, or behavior when the presets DB or `SandboxTemplate` is unavailable.
- **Recommendation:** Specify per-controller behavior and exact `RequeueAfter` values.
- **Sources:** S9IR-12, S9CD-38.

### M20. Control-plane handlers are one-liners with unresolved behavior

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 36-42.
- **Finding:** Missing: `CreateSandbox` validation list, URL construction source, idempotency and the gRPC code for an existing name, rollback if the credential write succeeds but the `Kennel` create fails; `Suspend`/`Resume` patch semantics and not-found handling; `agentchat.go` endpoint list and streaming behavior; `onboarding.go` claim-to-`User` mapping and conflict handling; `apikeys.go` ConfigMap name/key format.
- **Recommendation:** Specify each handler's contract and error mapping.
- **Sources:** S9IR-16, S9CD-39.

### M21. The test plan lists categories, not cases

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 21-25, 58, 61, 70.
- **Finding:** Missing named test cases with inputs and assertions, negative webhook cases per validation rule, and any content for the `GatewayKey`/`User` controller tests. The standard requires specific happy-path and edge-case cases.
- **Recommendation:** Enumerate test cases with inputs and expected assertions.
- **Sources:** S9IR-17, S9CD-16, S9CD-34.

### M22. "Ported from" does not state what changes

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 10-12, 43-58.
- **Finding:** For each port, the removed behavior (in-process `keyedMutex`, single-replica sandbox cap, imperative Secret Manager writes), changed signatures, and new error mapping are unstated. The implementer must diff and make design calls.
- **Recommendation:** Add a port delta per file.
- **Sources:** S9IR-18, S9CD-33.

### M23. Verification commands contradict the Makefile and kustomize scaffolding is missing

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" item 31 lists `manifests`, `generate`, `test`, `docker-build`, `deploy`; § "Verification Plan" invokes "`make build`" and "`make test-e2e`".
- **Finding:** The verification commands do not exist in the task list. `golangci-lint run` is required but no `.golangci.yml` is listed. Operator-sdk kustomize deploy also needs `config/crd/kustomization.yaml`, `config/rbac/{kustomization.yaml,service_account.yaml}`, `config/webhook/{kustomization.yaml,service.yaml}`, `config/manager/kustomization.yaml`, and webhook patches under `config/default/`.
- **Recommendation:** Reconcile the Makefile targets with the verification commands, add the lint config, and add the missing kustomize files.
- **Sources:** S9IR-19, S9CD-9, S9CD-27, S6-17, S9CD-10, S9CD-28.

### M24. No artifact produces or enforces the version-skew matrix

- **Citation:** `docs/designs/kennel-operator.md` § "Rollout and Rollback" — "The version-skew matrix covers control plane, operator, and CRDs."
- **Finding:** No task produces or enforces the matrix (no file, no check, no doc).
- **Recommendation:** Add the artifact (for example `docs/version-skew.md` or a startup compatibility check) with exact rules.
- **Sources:** S9IR-20.

### M25. Non-generated globs make the write allowlist unenforceable

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 43, 44, 58, 61, 62, 63, 70, 71.
- **Finding:** The standard permits globs only for generated output. Non-generated globs include `internal/*/*_test.go`, `migrations/*.sql`, `charts/*/templates/*`, `test/e2e/`, and `test/e2e/kind/`.
- **Recommendation:** Enumerate filenames or mark each as generated with the producing command.
- **Sources:** S9IR-9, S9CD-2.

### M26. Identity/Okta adaptation and identifier migration are unstated

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 10-12, 42, 53-55. Verified: `fubotic/ctrl-plane/internal/identity/identity.go` is IAP-specific (`accounts.google.com:`), and `internal/sandbox/build.go` hardcodes `FUBOTIC_` env vars and `fubotic.fubo.tv` annotations.
- **Finding:** The plan does not specify Okta subject canonicalization, the hash input for `u-<hash>`, owner-key format, replacements for `SecretID`/`GatewayKeyID`, or whether to rename the fubotic identifiers to `agentfarm.dev`/`AGENTFARM_`. Mismatches break the template contract, webhook, and identity mapping.
- **Recommendation:** Specify the identity mapping and the identifier rename policy.
- **Sources:** S9CD-4, S9CD-5, S9CD-22, S9CD-23.

### M27. A2A gateway binary and wiring are missing

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" items 34, 49. Verified: `fubotic/ctrl-plane/cmd/a2a-gateway` and `internal/a2a/config` exist.
- **Finding:** The design says A2A stays in the control plane, but item 34's wiring list omits A2A and no `cmd/a2a-gateway` target is listed. `cmd/key-sweeper` retirement is also unstated.
- **Recommendation:** State whether the A2A gateway remains a separate binary and add it to the target list.
- **Sources:** S9CD-12, S9CD-30.

### M28. UI changes are absent from the target scope

- **Citation:** `docs/designs/kennel-operator.md` § "Overview" — "Clients (UI, CLI, AI skill) talk directly to the Kubernetes API"; the target list includes only CLI files.
- **Finding:** No UI files or changes are listed, and there is no explicit out-of-scope statement.
- **Recommendation:** Add the UI work or state that it is out of scope.
- **Sources:** S9CD-13, S9CD-31.

### M29. Module layout is ambiguous and `internal/config/config.go` is duplicated

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" item 33 lists one `go.mod`; items 19 and 57 both list `internal/config/config.go`.
- **Finding:** A single module cannot have two files at the same path. The plan does not state whether this is one monorepo module or separate modules (fubotic has its own `fubotic/ctrl-plane/go.mod`).
- **Recommendation:** Choose one module layout and give each config file a distinct path.
- **Sources:** S9CD-11, S9CD-29, S8-8.

### M30. Team budgets are implied to be handled

- **Citation:** `docs/designs/kennel-operator.md` § "Non-Goals" — "team budgets are a control-plane concern"; § "Future Improvements" defers team-level budgets.
- **Finding:** The control plane does not enforce team budgets, and its listed duties contain no budget enforcement. Nothing enforces them.
- **Recommendation:** State plainly that team budgets are unenforced in this release, or have the operator reconcile `ResourceQuota.hard` from team membership.
- **Sources:** S5I-6, S7D-26.

### M31. "Keep it consistent with the design" is not verifiable

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" item 66.
- **Finding:** The task specifies no concrete edit or acceptance criterion.
- **Recommendation:** Name the sections that change.
- **Sources:** S9style-1.

### M32. "The metric table" has no referent

- **Citation:** `docs/designs/kennel-operator.md` § "Detailed Implementation Plan" item 17.
- **Finding:** The phrase names no deliverable content and has no referent in the plan.
- **Recommendation:** State the metric names or cite the section that defines them.
- **Sources:** S9style-2.

## Nits

| ID | Nit | Source findings |
| --- | --- | --- |
| N1 | Redundant fields: `Kennel.spec.credentials.backend` duplicates control-plane config; `User.status.namespace` is derivable from the hash. | S5-15 |
| N2 | Speculative deliverables: `docs/parity.md` and `agent-farm doctor` have no stated failure mode. | S5-16 |
| N3 | "Kubernetes v0.37.1" is not a Kubernetes release; it is a module version. | S5-17, S7D-19 |
| N4 | Alternative L's heading lists five CRDs while the text says "four controllers." | S7S-5 |
| N5 | Non-CRD content (`Profile`, `Team`, `Preset`, `ApiKey`) sits under the `CRDs` heading. | S7S-6 |
| N6 | Section names deviate from the standard (`The Problem` vs `Problem Statement`, `Technical Plan` vs `Proposed Architecture`). | S7S-7 |
| N7 | Bold-colon style is inconsistent between metadata and body. | S7S-8 |
| N8 | `Rollout and Rollback` is misfiled under `Non-Functional Requirements`. | S7S-9 |
| N9 | No Dependencies or Assumptions section, despite the router, ESO, agentgateway, Postgres, Okta, and `llm` being external prerequisites. | S7S-10 |
| N10 | Style redundancy: "auditable and visible," "separate/separately," process sentence in Open Questions, unmeasurable future triggers, vague "modeled on," undefined "operational contracts." | S7style-2, S7style-3, S7style-4, S7style-7, S7style-8, S7style-9, S7style-10 |
| N11 | `Future Improvements` re-proposes Alternative C (read-scoping admission policy) without saying what changed. | S8-9 |
| N12 | `SandboxTemplate` has no stated author or owner. | S8-10 |
| N13 | The e2e uses a stub upstream `Sandbox` controller, so it does not verify the real integration. | S8-11 |
| N14 | Generated files (`zz_generated.deepcopy.go`, CRD/RBAC/webhook manifests, `gen/`) are listed as Create without naming the producing target. | S9IR-22 |
| N15 | Two deployment paths (kustomize and Helm) exist with no canonical source of truth. | S9IR-23 |
| N16 | Item 65 lists the document under review as Create; it should be Modify. | S9IR-24 |
| N17 | Ambiguous relative port paths: `internal/sandbox/policy.go` and `displayname.go` lack the `fubotic/ctrl-plane/` prefix. | S9CD-14 |
| N18 | Port summaries understate source behavior (`policy.go`, `displayname.go`, `sandbox_builder.go`, `gatewaykey.go`, `secrets.go`, `presets.go`). | S9CD-15 |
| N19 | Vague manifest/doc items: charts have no values schema; `manager.yaml` has no image/args/env; webhook manifests have no `failurePolicy`/`namespaceSelector`; RBAC has no rules. | S9CD-17 |
| N20 | Ownership ambiguity: `SecretStore` appears in both `secrets.go` and `user_controller.go`; `GatewayKey` creation is split between two controllers. | S9CD-18 |
| N21 | Operator Postgres preset schema/migration ownership is unspecified. | S9CD-19 |
| N22 | Controller watch/requeue/finalizer details are omitted (`SandboxTemplate` watch, ownerReferences, finalizer name, default `shutdownTime`, `llm` ConfigMap label). | S9CD-20 |
| N23 | Server/CLI/team/conversation adaptation details are omitted (flags, exit codes, ConfigMap schema, `SandboxRef` to `Kennel`). | S9CD-21 |
| N24 | Plan style nits: document-scope disclaimers, "finalized design," filename-restating descriptions, duplicated verification lists, two build commands, absolute parity claim. | S9style-3, S9style-4, S9style-5, S9style-6, S9style-7, S9style-8, S9style-9, S9style-10 |
| N25 | Subject-stability assumption is unstated: if the Okta `sub` changes, the user silently gets a new namespace. | S7D-25 |
| N26 | `requestID` propagation medium is unspecified (label vs annotation). | S7D-21 |
| N27 | "required `name`" is ambiguous; `metadata.name` is always required. | S7D-22 |
| N28 | `profile` field name conflicts with the stated `SandboxTemplate` model. | S7D-23 |
| N29 | The brainstorm assertion in Open Questions has no link to the artifact. | S7D-24 |

## Traceability Matrix

| Consolidated item | Source findings |
| --- | --- |
| B1 | S5-1, S8-prior |
| B2 | S7D-1, S7S-1, S7style-5 |
| B3 | S7D-2 |
| B4 | S7D-3, S5I-5 |
| B5 | S9IR-1, S9IR-2, S9CD-1, S5-10 |
| B6 | S9IR-3, S9CD-7, S7D-15, S6-20 |
| B7 | S9IR-4, S6-2, S6-6 |
| B8 | S9IR-5, S9CD-6, S9CD-24, S7style-7 |
| B9 | S9IR-6, S9CD-8, S9CD-26, S8-12 |
| B10 | S5-11, S6-3, S7D-16, S9IR-7, S9CD-7 |
| B11 | S8-2, S9IR-8, S9CD-21 |
| B12 | S8-1 |
| B13 | S5I-3, S7D-8, S8-3 |
| B14 | S5I-4, S7D-9 |
| B15 | S7D-10, S8-4 |
| B16 | S8-5 |
| M1 | S5-2, S5-3, S5I-2 |
| M2 | S5-4, S5I-1, S7D-6, S9IR-15, S9CD-37 |
| M3 | S5-5 |
| M4 | S5-6, S8-6, S9CD-3, S9CD-21, S9CD-33 |
| M5 | S5-7, S6-10, S8-6, S9IR-21 |
| M6 | S5-8, S7D-14 |
| M7 | S5-9 |
| M8 | S7D-4, S7D-5 |
| M9 | S7D-7 |
| M10 | S7D-11 |
| M11 | S7D-12, S7D-13, S7S-4, S7style-1 |
| M12 | S7D-17 |
| M13 | S7D-18 |
| M14 | S7S-2 |
| M15 | S7S-3, S7D-20, S7style-9 |
| M16 | S8-3 |
| M17 | S8-7 |
| M18 | S9IR-10, S9IR-11, S9IR-13, S9IR-14, S9CD-7, S9CD-25 |
| M19 | S9IR-12, S9CD-38 |
| M20 | S9IR-16, S9CD-39 |
| M21 | S9IR-17, S9CD-16, S9CD-34 |
| M22 | S9IR-18, S9CD-33 |
| M23 | S9IR-19, S9CD-9, S9CD-27, S6-17, S9CD-10, S9CD-28 |
| M24 | S9IR-20 |
| M25 | S9IR-9, S9CD-2 |
| M26 | S9CD-4, S9CD-5, S9CD-22, S9CD-23 |
| M27 | S9CD-12, S9CD-30 |
| M28 | S9CD-13, S9CD-31 |
| M29 | S9CD-11, S9CD-29, S8-8 |
| M30 | S5I-6, S7D-26 |
| M31 | S9style-1 |
| M32 | S9style-2 |
| N1-N29 | See the Nits table |

## Verification Notes

Verified against the workspace:

- `design_draft.md` is byte-identical to `docs/designs/kennel-operator.md` (`diff` clean).
- `DESIGN.md` is 706 lines; the target is 595 lines.
- `fubotic/ctrl-plane/internal/{okta,gatewaykey,apikey,keysweep,secrets,sandbox}` exist, including `secrets/externalsecret.go`, `sandbox/profile.go`, `sandbox/status.go`, and `server/validate.go`.
- `fubotic/charts/ctrl-plane` exists.
- `CreateSandboxRequest` uses fields 1-12 and has no `MintToken` in `proto/sandbox/v1/sandbox.proto`.
- `internal/identity/identity.go` is IAP-specific (`accounts.google.com:`).
- `internal/sandbox/build.go` hardcodes `FUBOTIC_` env vars and `fubotic.fubo.tv` annotations.
- `internal/server/validate.go` defines `validateCreate`; `internal/sandbox/profile.go` defines `Describe`; `internal/sandbox/status.go` defines `PhaseOf`.
- `internal/gatewaykey/gatewaykey.go` defines `Ensure`, `EnsureSandbox`, `EnsureSandboxWithTeam`, `Revoke`, `RevokeSandbox`, and `metadata`.
- `internal/secrets/externalsecret.go` defines `Ensure`, `EnsureGatewayKey`, `EnsureSandboxKey`, `SweepSandboxKeys`, and `SecretSynced` waiting.
- `cmd/a2a-gateway` and `cmd/key-sweeper` exist.

Not independently verified:

- Exact line numbers cited by the reviewers may be off by one; section headings and quoted phrases were checked against the target.
- Behavioral claims about the fubotic control plane (for example, which call sites take `keyedMutex`) were not executed; they are reported as reviewer findings.
- The claim that `DESIGN.md` contains an RBAC matrix, webhook spec, and upgrade-path detail was not re-read line by line; the line-count and superset claim were verified.
