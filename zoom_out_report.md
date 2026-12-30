# Stage 5: Initial Zoom Out Review (Re-review)

**Target:** `docs/designs/kennel-operator.md` (full file, 946 lines)
**Context:** `ANALYSIS.md`, `DESIGN.md`, `concepts_brief.md`, `docs/host-namespaces.md`

## Reviewer Status

| Reviewer | Status |
| --- | --- |
| `egm-zoom-out` | completed |
| `egm-inventive-catalyst` | completed |

## Blockers

### 1. `llm` ConfigMap is described as owned across namespaces

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Controllers; Secrets flow; CRDs; Topology
- **Discrepancy Description:** The `Kennel` is said to "own" the `llm` hash `ConfigMap`, but `llm` is a different namespace. Kubernetes forbids cross-namespace owner references. The design also says the `Kennel` finalizer deletes the ConfigMap, which is the only workable mechanism.
- **Rationale & Recommendation:** State explicitly that the `llm` ConfigMap is finalizer-managed, not owned. Remove "owns" from the controller and CRD text.

## Majors

### 2. `failedPodPolicy: Delete` has no upstream mapping

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** CRD Schemas; CRDs
- **Discrepancy Description:** The enum accepts `Retain`, `Recreate`, and `Delete`, but the upstream `agents.x-k8s.io/v1beta1 Sandbox` only defines `Retain` and `Recreate`.
- **Rationale & Recommendation:** Drop `Delete` or define the mapping.

### 3. `egressProfile` is not an upstream `SandboxTemplate` field

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** SandboxTemplate Contract
- **Discrepancy Description:** The contract says the operator reads `egressProfile` from the `SandboxTemplate`. The upstream spec has `networkPolicy` and `networkPolicyManagement`, not `egressProfile`.
- **Rationale & Recommendation:** Use the upstream fields or define an annotation.

### 4. Two `NetworkPolicy` owners for the same pod

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Config and Object Schemas; SandboxTemplate Contract; Security
- **Discrepancy Description:** The `User` controller creates a per-user `NetworkPolicy` with egress rules, while the upstream `SandboxTemplate` also creates a per-template `NetworkPolicy`. The design does not say which owns egress or how they compose.
- **Rationale & Recommendation:** Pick one owner (preferably the template's `networkPolicy`) and make the per-user policy ingress-only, or remove the duplicate.

### 5. Two writers for the backend credential path

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Secrets flow; Secrets Broker; Control plane changes
- **Discrepancy Description:** Secrets flow says the operator deletes the backend path in the finalizer; Secrets Broker says the control plane removes the backend path and the `ExternalSecret`.
- **Rationale & Recommendation:** Pick one owner and delete the other statement.

### 6. `credentials.backend` advertises unimplemented backends

- **Reviewer Lens:** `egm-zoom-out`; also `egm-inventive-catalyst` (finding 8)
- **Affected Scope:** CRD Schemas; Secrets flow; Target Files
- **Discrepancy Description:** The enum accepts `secret-manager`, `openbao`, and `vault`, but the implementation plan defers OpenBao and Vault. A `Kennel` with `backend: vault` passes the webhook and fails at runtime.
- **Rationale & Recommendation:** Narrow the `v1alpha1` enum to `secret-manager`, or add webhook validation that rejects unimplemented backends.

### 7. CLI `create` calls the control plane, contradicting the goal

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Goals; CUJ 1; CLI
- **Discrepancy Description:** The goal says the CLI can create and manage `Kennel`s through the Kubernetes API "without the control plane in the CRUD path," but CUJ 1 and the CLI section say `agent-farm create` calls `CreateSandbox` (the control plane).
- **Rationale & Recommendation:** Either make the CLI's `create` a direct Kubernetes write or narrow the goal.

### 8. Duplicate `externalsecret.go` port

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Target Files; Ports
- **Discrepancy Description:** `internal/controller/secrets.go` (operator) and `internal/secrets/externalsecret.go` (control plane) are both ported from the same fubotic file. The operator owns the `ExternalSecret`; the control plane does not need a second copy.
- **Rationale & Recommendation:** Port once into a shared package or drop the control-plane copy.

### 9. The implementation plan is code-level detail

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Detailed Implementation Plan
- **Discrepancy Description:** The plan lists 81 files with exact paths, function names, and a proto message with field numbers. This is code-level detail, not architecture.
- **Rationale & Recommendation:** Keep the phase gates and the port/reuse table; move the file-by-file listing and proto field numbers to a separate implementation checklist.

### 10. TTL deletion vs. workspace durability

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** CUJ 4; Alternative O; `KennelReconciler` TTL path
- **Discrepancy Description:** The design treats "bound namespace quota" and "no irreversible workspace loss" as mutually exclusive. Alternative O is rejected because suspended sandboxes consume quota, so the design deletes the `Kennel` and the workspace at `shutdownTime`, accepting irreversible data loss with only a warning window and an extend API.
- **Rationale & Recommendation:** At `shutdownTime`, snapshot the workspace PVC (CSI `VolumeSnapshot`), delete the pod and PVC to release quota, and retain the `Kennel` in `phase: Expired` with a `snapshotRef` for a grace period before final deletion. Secondary liabilities: CSI snapshot support, snapshot storage cost, restore latency, a snapshot reaper.

### 11. `llm` gateway-key ConfigMap name collision

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** Config and Object Schemas; Topology; `Kennel.status.gatewayKeyConfigMapRef`
- **Discrepancy Description:** Per-sandbox hash ConfigMaps in the shared `llm` namespace are named `<kennel>-gateway-key`. `Kennel` names are only unique within a `u-<hash>` namespace, so two users with a `Kennel` named `dev` both produce `dev-gateway-key` in `llm`; the second write overwrites the first.
- **Rationale & Recommendation:** Namespace-qualify the ConfigMap key (for example `<namespace-hash>-<kennel>-gateway-key` or the `Kennel` UID) and carry the namespace in the watch label and metadata.

### 12. Owner binding vs. control-plane `Kennel` creation

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** CUJ 1; Control plane changes; Authorization; Data flow
- **Discrepancy Description:** `CreateSandbox` creates the `Kennel`, but the webhook rejects a `Kennel` whose `spec.owner` does not match the authenticated subject. The control plane's Kubernetes identity is its service account, not the user, so the create is rejected unless the design specifies impersonation or token passthrough.
- **Rationale & Recommendation:** Use a user-scoped Kubernetes client (forwarding the caller's Okta token) for `Kennel` writes, and the admin-scoped client only for `User`/`UserCredentials` writes; or use explicit impersonation with a narrow RBAC grant. State the chosen path in `CreateSandbox` and the data flow.

### 13. `SecretStore` ownership conflict

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** Controllers; CUJ 6; Secrets flow
- **Discrepancy Description:** `UserReconciler` owns and creates the per-user `SecretStore`, but CUJ 6 has the `Kennel` controller rewrite the `SecretStore`/`ExternalSecret` backend path on a team change. Two controllers write the same object.
- **Rationale & Recommendation:** `UserReconciler` remains the sole writer of the `SecretStore` (updating it on team change); `KennelReconciler` owns only the `<kennel>-mcp` `ExternalSecret`, reads the team from the namespace label, and requeues until the `SecretStore` is ready.

### 14. Operator coupled to Postgres for presets

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** Controllers; Config and Object Schemas; Risks and Mitigations; `internal/controller/presets.go`
- **Discrepancy Description:** The operator reads preset definitions from Postgres during reconcile, so a Kubernetes controller's level-triggered loop depends on an external stateful database. Teams (similar read-only reference data) already live in ConfigMaps.
- **Rationale & Recommendation:** The control plane writes a presets catalog ConfigMap (or per-team ConfigMap) into `agent-sandbox-system`; the operator reads cluster state only and renders the per-`Kennel` presets ConfigMap from it. Secondary liabilities: 1 MiB ConfigMap limit, sync staleness, catalog versioning.

### 15. `Kennel` count is not quota-enforced

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** Config and Object Schemas; Performance; Error Handling
- **Discrepancy Description:** The design claims the `ResourceQuota` cap is enforced by the API server, but the quota table only counts `pods`, `cpu`, and `memory`; it does not count `kennels`. A user can create unbounded `Kennel` CRs, and the 4th/9th sandbox fails late at pod admission. The table's "3 sandboxes"/"8 sandboxes" labels also do not match `pods: 10`/`pods: 30`.
- **Rationale & Recommendation:** Add `count/kennels.control-plane.agentfarm.dev` to the `ResourceQuota` (3 default, 8 max) so the API server rejects the over-limit `Kennel` at creation, and align the `pods` values with the intended sandbox counts plus suspend/resume headroom.

## Nits

### 16. `identity.go` should be a port

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Target Files; Ports
- **Discrepancy Description:** `fubotic/ctrl-plane/internal/identity/identity.go` already provides `OwnerKey`, `GatewayKeyID`, `SandboxKeyID`, `SandboxKeySecretName`, and `RequestIDHash`. The design lists it as Create and omits it from the Ports table.
- **Rationale & Recommendation:** Mark it as a port with the IAP-to-Okta subject adaptation.

### 17. Webhook `failurePolicy` scoping is not implementable as written

- **Reviewer Lens:** `egm-zoom-out`; also `egm-inventive-catalyst` (finding 7)
- **Affected Scope:** Config and Object Schemas; Security; Risks
- **Discrepancy Description:** The webhook manifest sets `failurePolicy: Fail` globally, while the NFR and risk table say "scoped to security-relevant rules." A single `ValidatingWebhookConfiguration` entry cannot scope per rule.
- **Rationale & Recommendation:** Split into two entries: security rules with `Fail`; UX rules with `Ignore`.

### 18. "Cache the last-known bundle" is premature

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Risks
- **Discrepancy Description:** Caching the last-known preset bundle for a Postgres outage has no proven bottleneck.
- **Rationale & Recommendation:** A condition plus requeue is sufficient; add caching only if the outage path proves too slow.

### 19. Key-set mechanism is ambiguous

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Router and tokens; Open Questions
- **Discrepancy Description:** The mechanism is left as "JWKS or a mounted key-ring ConfigMap," yet Open Questions says "None at this time."
- **Rationale & Recommendation:** Pick one mechanism or list it as an open question.

### 20. Risk table omits control-plane failure

- **Reviewer Lens:** `egm-zoom-out`; also `egm-inventive-catalyst` (finding 10)
- **Affected Scope:** Risks and Mitigations
- **Discrepancy Description:** The risk table omits "control plane down," although onboarding and `MintToken` depend on it.
- **Rationale & Recommendation:** Add the failure mode and mitigation (multiple replicas, client-side token cache until expiry).

### 21. Namespace sweeper is unimplemented

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Namespace Lifecycle; Target Files
- **Discrepancy Description:** "The orphan sweeper deletes namespaces without a `User`" is stated, but no component or file implements it. The plan only lists `internal/keysweep/*` for backend secrets.
- **Rationale & Recommendation:** Specify the namespace sweeper's owner and location, or remove the claim.

### 22. Port table omissions

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Ports
- **Discrepancy Description:** The port table omits `RefreshSandboxTeam`/`RefreshUserSandboxTeams`, `DeleteSandboxKey`, `Reuse`, `SandboxKeyLabels`, `Rotate`, `Backfill`, `proxy.go`, `writer.go`, and `keyfile.go`.
- **Rationale & Recommendation:** Port them or state they are intentionally dropped.

### 23. Operator imports a control-plane package

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Ports; Target Files
- **Discrepancy Description:** The operator's `secrets.go` keeps `SweepSandboxKeys`, but `internal/keysweep/*` is listed only under the control plane.
- **Rationale & Recommendation:** Clarify the module boundary or move the sweeper to a shared package.

### 24. Cache-bounding statement conflicts with `docs/host-namespaces.md`

- **Reviewer Lens:** `egm-zoom-out`
- **Affected Scope:** Performance
- **Discrepancy Description:** The design says the cache is bounded "not by label selectors," while `docs/host-namespaces.md` says to use label selectors and `cache.Options.ByObject`.
- **Rationale & Recommendation:** Reconcile the two; a cluster-wide operator can use label selectors to limit the cache.

### 25. `CreateSandbox` idempotency conflates retry with divergence

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** Handler Contracts; Control plane changes; Secrets Broker
- **Discrepancy Description:** The idempotency column says "existing name returns the existing `Kennel`," while the error column lists `AlreadyExists`. A retry with the same name but a different profile/repo/resources silently returns the old `Kennel`.
- **Rationale & Recommendation:** Store a hash of the create request and compare on retry: match returns the existing `Kennel`; mismatch returns `AlreadyExists` naming the differing fields.

### 26. `User.spec.team` singular vs. multi-team prose

- **Reviewer Lens:** `egm-inventive-catalyst`
- **Affected Scope:** CRD Schemas; Topology; CUJ 6; `UserReconciler`
- **Discrepancy Description:** `User.spec.team` is a single optional string, but the topology labels the namespace with "its team(s)" and the `User` controller creates a RoleBinding "for each team's lead group."
- **Rationale & Recommendation:** Either make `User.spec.teams` a list or state explicitly that a user has exactly one team and remove the plural prose.
