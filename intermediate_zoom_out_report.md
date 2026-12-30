# Stage 8: Intermediate Zoom Out Review (Re-review)

**Target:** `docs/designs/kennel-operator.md` (full file, 1016 lines)
**Reviewer:** `egm-zoom-out` (completed)
**Context:** `zoom_out_report.md`, `comprehension_report.md`, `critic_report.md`, `goldfish_review_report.md`

## Prior-Finding Spot Check

- **Additions that hold:** `Upstream Lifecycle Mapping`, the split webhook entries, impersonation plus the single tenant Role, the quota rows (arithmetic reconciles: 3/8 sandboxes), `llm` name qualification, the single key-ring mechanism, `force`, `User` conditions, and the control-plane-down risk.
- **Additions that do not hold:** the credential-ownership edits, the team-change edit, the TTL/`Retain` edit, and the namespace-sweeper wording (findings 1, 2, 3, 6).
- **Unchanged prior findings (not re-argued):** implementation-plan altitude, operator-to-Postgres coupling, team-lead read scope, required-`name` migration, `Retain` enum coverage.

## Findings

### 1. Credential addressing is exposed as user-settable spec for derived state

- **Severity:** Major
- **Affected Scope:** CRD Schemas (`credentials.backend`, `credentials.backendPath`, `credentials.secretRef`); Secrets flow; Secrets Broker; Secrets config
- **Discrepancy Description:** All three fields are functions of `User` plus namespace, yet each is per-`Kennel` spec. `credentials.backend` is explicitly inert ("Advisory; the per-user `SecretStore` backend wins") while the `SecretStore` is hard-coded to `gcpsm`, so the only legal value has no effect. `credentials.secretRef` is never consumed: the `ExternalSecret` uses `secretStoreRef: user-credentials` and the `SecretStore` uses `auth.secretRef: user-credentials`; the Secret is namespace-scoped, so a per-`Kennel` pointer is dead. `credentials.backendPath` duplicates the derived `teams/<team>/users/<hash>/mcp` identity in user-writable spec; unless the backend policy is path-scoped, a user can point their operator-rendered `ExternalSecret` at another user's path.
- **Rationale & Recommendation:** Derive all three from the `User` and the namespace label; drop the fields. Collapse the remaining "Secret Manager, OpenBao, or Vault" prose to `gcpsm`.

### 2. Two writers still own the `ExternalSecret` path

- **Severity:** Major
- **Affected Scope:** CUJ 6; Secrets Broker; Controllers; Secrets flow
- **Discrepancy Description:** `KennelReconciler` owns and ensures `<kennel>-mcp`, and the operator treats a mismatch between the desired path and `spec.dataFrom` as drift to correct. CUJ 6 nevertheless has the control plane "update the `ExternalSecret` path" on a team change, and Secrets Broker still says deletion "removes the backend path and the `ExternalSecret`." Both writes are reverted by the next reconcile, or force a second writer to patch every `Kennel`.
- **Rationale & Recommendation:** Keep one writer: the control plane moves the backend object only; `UserReconciler` relabels the namespace; `KennelReconciler` re-derives `dataFrom`; the `Kennel` finalizer deletes the `ExternalSecret`.

### 3. `deletionPolicy: Retain` has no lifecycle and defeats the TTL's purpose

- **Severity:** Major
- **Affected Scope:** CRD Schemas; CUJ 4; Upstream Lifecycle Mapping; Alternative O
- **Discrepancy Description:** `Retain` means "leaves it" at `shutdownTime` with no stated owner, reaper, or quota release, so the sandbox runs forever against the namespace quota, the exact cost used to reject Alternative O. If the `Kennel` is ever deleted, the owner reference garbage-collects the `Sandbox` regardless, so `Retain` cannot outlive its owner without special-casing owner references.
- **Rationale & Recommendation:** `shutdownTime` patching already provides retention by extension; drop `Retain` from `v1alpha1`, or define it as "delete pod, keep PVC" with an explicit owner and quota arithmetic.

### 4. Control-plane CRUD RPCs duplicate the Kubernetes API with no remaining purpose

- **Severity:** Major
- **Affected Scope:** Control plane changes; Handler Contracts; CLI; Target Files item 38
- **Discrepancy Description:** `GetSandbox`/`ListSandboxes`, `SuspendSandbox`/`ResumeSandbox`, `DeleteSandbox`, and `ListProfiles` add no non-declarative dependency; every one is a thin passthrough to a `Kennel` read or patch the CLI and UI already perform directly. Keeping them preserves the coupling the design exists to remove, plus a second idempotency/authorization/test surface; `DeleteSandbox`'s conversation purge is already covered by the UID-keyed sweeper. The reworded non-goal now sanctions the duplication instead of removing it.
- **Rationale & Recommendation:** Keep `CreateSandbox` (backend credential write) and `MintToken`; drop the rest, and replace `ListProfiles` with a read-only ClusterRole on `SandboxTemplate`.

### 5. Stated cache mechanism contradicts cluster-wide reconciliation

- **Severity:** Nit
- **Affected Scope:** Performance; Goals
- **Discrepancy Description:** The goal is a `Kennel` "reconciled cluster-wide"; the operator watches every `u-<hash>` namespace and the cluster-scoped templates, and the next sentence admits "the cache grows with users x objects." "Namespace-scoped informers for `Kennel` and `Sandbox`" therefore describes neither the scope nor an implementable cache configuration.
- **Rationale & Recommendation:** State one cache strategy; drop the mechanism sentence and the "bounded Postgres connection pool of 10 per replica," which are implementation details at this altitude.

### 6. "The operator does not delete namespaces" contradicts the offboarding path

- **Severity:** Nit
- **Affected Scope:** Namespace Lifecycle; Controllers; CUJ 5
- **Discrepancy Description:** `UserReconciler` deletes the namespace on `User` deletion, and CUJ 5 depends on it. The intended claim is that the operator does not *sweep* orphan namespaces.
- **Rationale & Recommendation:** Say "the operator does not sweep orphan namespaces"; keep the finalizer step.

### 7. Team-lead read scope differs between Topology and Security

- **Severity:** Nit
- **Affected Scope:** Goals; Topology; Security
- **Discrepancy Description:** Topology grants team leads read on `kennels` and `pods/log`; Security's accepted risk covers only `pods/log`. The Goal still asserts unqualified "Read isolation," which the team-lead binding falsifies.
- **Rationale & Recommendation:** State one scope and qualify the Goal, or restrict the binding to `pods/log`.

### 8. Stale cross-namespace ownership in the CRD inventory

- **Severity:** Nit
- **Affected Scope:** CRDs
- **Discrepancy Description:** The inventory still calls the `llm` ConfigMap an "owned ... child of `Kennel`," which Kubernetes forbids; Controllers correctly says it is finalizer-managed. It also conflates the key with its hash.
- **Rationale & Recommendation:** Replace with "the gateway key is an owned Secret; the `llm` hash ConfigMap is finalizer-managed."

### 9. Operator proposes a second Postgres preset reader

- **Severity:** Nit
- **Affected Scope:** Target Files items 11 and 47; Ports
- **Discrepancy Description:** One module already contains `internal/preset` (types, store, Postgres). `internal/controller/presets.go` adds a second read-only adapter to the same table with no stated shared package.
- **Rationale & Recommendation:** Reuse `internal/preset` for the read path and keep only bundle rendering in the operator; the port table should say so.
