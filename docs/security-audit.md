# Kennel Operator Security & Correctness Audit

**Date:** 2026-12-30  
**Branch:** `feat/presets-controlplane-audit`  
**Base Audited Commit:** `b6d27d2`  
**Go / Module:** `github.com/agent-farm/agent-farm` (Go `1.27.0`, zero new `go.mod` dependencies)

## Audit Scope

The following operator files and deployment manifests were audited line-by-line:

1. `internal/controller/`: `user_controller.go`, `user_rbac.go`, `kennel_controller.go`, `secrets.go`, `gatewaykey.go`, `sandbox.go`, `presets.go`, `cilium_policy.go`
2. `internal/operator/manager.go` and `cmd/kennel-operator/main.go`
3. `internal/webhook/v1alpha1/kennel_webhook.go`
4. `config/rbac/role.yaml` (and supporting manifests in `config/rbac/`)
5. `config/webhook-overlay/` (`kustomization.yaml`, `namespace-selector-patch.yaml`), `config/webhook/`, `config/default/`, `config/manager/manager.yaml`
6. `Dockerfile`
7. Upstream CRD & envtest integration tests (`internal/operator/manager_envtest_test.go`, `internal/operator/eso_envtest_test.go`, `internal/controller/crd_envtest_test.go`, `test/e2e/e2e_test.go`, `.cilium-envtest-assets/ciliumnetworkpolicies.yaml`)

---

## Executive Summary

| ID | Severity | Category | Location | Finding | Status |
|---|---|---|---|---|---|
| F-01 | Critical | RBAC / Escalation | `config/rbac/role.yaml`, `internal/controller/user_rbac.go:46` | `manager-role` lacked `pods` and `pods/log` (`get;list;watch`), causing 403 Forbidden RBAC anti-escalation rejections when creating `agentfarm-tenant` and `agentfarm-team-lead` Roles | **Remediated** |
| F-02 | Critical | RBAC / Finalizers | `config/rbac/role.yaml`, `internal/controller/user_controller.go:46`, `internal/controller/sandbox.go:45` | `manager-role` lacked `patch` on `users` (blocking `UserFinalizer` add/remove) and `update` on `kennels/finalizers` (blocking `Sandbox` `blockOwnerDeletion: true` under `OwnerReferencesPermissionEnforcement`) | **Remediated** |
| F-03 | High | Webhook / Secret Revocation | `internal/webhook/v1alpha1/kennel_webhook.go:69-83` | Tenants could set `agentfarm.dev/force=true` on their own `Kennel` to bypass `KennelFinalizer` cleanup and leave gateway key hashes active indefinitely in `llm` | **Remediated** |
| F-04 | High | Secret Handling / Defense-in-Depth | `internal/controller/secrets.go:81-91,165-169` | `KennelReconciler.ensureExternalSecret` blindly trusted tenant-supplied `spec.credentials.backendPath` and non-default `secretRef` when webhook was absent/bypassed | **Remediated** |
| F-05 | High | Webhook / Resource Bounds | `internal/webhook/v1alpha1/kennel_webhook.go:168-175,207-221,254-273` | `resourceBounds` had no `default:` branch, allowing tenants to request unbounded extended resources (e.g., `nvidia.com/gpu`, `ephemeral-storage`) via `overrides.Resources`; `imageAllowed` permitted whitespace/`..` segments | **Remediated** |
| F-06 | High | Webhook / Finalizer Deadlock & Overlay | `internal/webhook/v1alpha1/kennel_webhook.go:48-56`, `config/webhook-overlay/kustomization.yaml:3` | (a) Fail-closed security webhook blocked `KennelReconciler`'s own finalizer patches (`system:` username & finalizer lock); (b) `config/webhook-overlay` left `webhook-service` and `clientConfig.service.namespace` in `system` instead of `agent-sandbox-system` | **Remediated** |
| F-07 | High | Finalizer Safety / Cross-Namespace | `internal/controller/user_rbac.go:65-105` | `reconcileUserDelete` deleted all `Kennel`s in namespace `user.Name` before verifying `controlledBy(ns, user, "User")`, risking deletion of Kennels in a colliding foreign namespace; also lacked 5-minute `FinalizerTimeout` status condition | **Remediated** |
| F-08 | Medium | RBAC Least Privilege | `internal/controller/secrets.go:58`, `internal/controller/gatewaykey.go:58`, `config/rbac/role.yaml:7-16` | `manager-role` granted cluster-wide `list;watch` on `secrets` and `configmaps` despite `DisableFor` caching and zero `List`/`Watch` callers | **Remediated** |
| F-09 | Medium | Cross-Namespace Ownership & Logging | `internal/controller/gatewaykey.go:149,301`, `cmd/kennel-operator/main.go:34-46`, `internal/controller/kennel_controller.go:244-248` | `llm` ConfigMap ownership check did not guard against empty `kennel.UID`; `cmd/kennel-operator/main.go` logged JSON parse errors before `ctrl.SetLogger`; force-delete log omitted `skippedPresetsConfigMap` | **Remediated** |
| I-01 | Low / Info | NetworkPolicy | `internal/controller/user_rbac.go:181-233`, `internal/controller/cilium_policy.go:94-108` | Additive K8s `NetworkPolicy` DNS rule (`kube-dns:53`) permits non-allowlisted DNS queries alongside Cilium L7 FQDN rules; ingress peer lacks router `podSelector`; disabling `EnableInternalNetworkPolicy` does not delete existing policy | **Documented** |
| I-02 | Low / Info | Supply Chain / Images | `Dockerfile:1,16`, `config/manager/manager.yaml:25` | Base images (`golang:1.27-alpine`, `gcr.io/distroless/static:nonroot`) and manager image (`:latest`) use mutable tags rather than `@sha256:` digests | **Documented** |

---

## Detailed Audit Results by Category

### 1. RBAC Least Privilege & Escalation/Bind Semantics

- **Files audited:** `config/rbac/role.yaml`, `internal/controller/user_controller.go`, `internal/controller/user_rbac.go`, `internal/controller/kennel_controller.go`, `internal/controller/secrets.go`, `internal/controller/gatewaykey.go`, `internal/controller/sandbox.go`, `internal/controller/cilium_policy.go`.
- **Findings:**
  - **F-01 (Critical — Remediated):** `UserReconciler.ensureTenantRBAC` (`internal/controller/user_rbac.go:117-179`) creates `Role/agentfarm-tenant` (granting `kennels` CRUD + `pods`, `pods/log` `get;list;watch`) and `Role/agentfarm-team-lead` (granting `kennels` `get;list;watch` + `pods/log` `get;list;watch`). Previously `config/rbac/role.yaml` had no rule for `pods` or `pods/log` (and no `escalate`/`bind`). Under Kubernetes RBAC privilege-escalation rules, creating or updating either `Role` (or binding it via `RoleBinding`) fails with `403 Forbidden`.
    - *Remediation:* Added `// +kubebuilder:rbac:groups="",resources=pods;pods/log,verbs=get;list;watch` in `internal/controller/user_rbac.go:46` and regenerated `config/rbac/role.yaml` via `make manifests-rbac`.
  - **F-02 (Critical — Remediated):** `UserReconciler` patches `User` objects to add/remove `UserFinalizer` (`internal/controller/user_rbac.go:54,110`), but `user_controller.go:46` only declared `get;list;watch` on `users`. Additionally, `sandbox.go:66` sets `controllerutil.WithBlockOwnerDeletion(true)` on `Sandbox` referencing `Kennel`, which requires `update` on `kennels/finalizers` under Kubernetes' default `OwnerReferencesPermissionEnforcement` admission plugin.
    - *Remediation:* Added `patch` to `users` (`internal/controller/user_controller.go:46`), added `// +kubebuilder:rbac:groups=control-plane.agentfarm.dev,resources=kennels/finalizers,verbs=update` (`internal/controller/sandbox.go:45`), and regenerated `config/rbac/role.yaml`.
  - **F-08 (Medium — Remediated):** `secrets.go:58` and `gatewaykey.go:58` previously requested `list;watch` on `secrets` and `configmaps` cluster-wide, despite `manager.go:80` disabling caching for both types and zero `.List()`/`.Watch()` calls in the operator.
    - *Remediation:* Tightened both markers to `verbs=get;create;patch;delete` and regenerated `config/rbac/role.yaml`.
- **Verified clean:**
  - `config/rbac/role.yaml` contains **no wildcards (`*`)** in `apiGroups`, `resources`, or `verbs`, and **no `escalate`, `bind`, or `impersonate`** verbs.
  - Both `Role/agentfarm-tenant` (`user_rbac.go:118-136`) and `Role/agentfarm-team-lead` (`user_rbac.go:154-168`) **never grant `secrets` access**.
  - Covered by regression test `TestManagerRoleManifestRBACCompliance` (`internal/controller/user_rbac_test.go`).

---

### 2. Secret Handling & Credential Leakage

- **Files audited:** `internal/controller/gatewaykey.go`, `internal/controller/secrets.go`, `internal/controller/sandbox.go`, `internal/controller/kennel_controller.go`, `internal/controller/presets.go`, `internal/presets/postgres.go`.
- **Findings:**
  - **F-04 (High — Remediated):** `internal/controller/secrets.go:81-91` (`credentialsBackendPath`) previously returned `kennel.Spec.Credentials.BackendPath` verbatim if non-empty, and `ensureExternalSecret` used `kennel.Spec.Credentials.SecretRef` verbatim if non-empty. Because `config/default` does not deploy the admission webhook, a tenant could supply another user's/team's `backendPath` or alternate `secretRef` when the webhook is disabled or bypassed.
    - *Remediation:* Updated `credentialsBackendPath` to always derive the path solely from `kennel.Namespace` and `user.Spec.Team`, and added explicit validation in `ensureExternalSecret` (`secrets.go:165-169`) returning `errInvalidCredentialsSource` (surfaced as `CredentialsSynced=False, Reason=InvalidCredentialsSource` and `Phase=Failed` in `kennel_controller.go:137-153`, blocking `Sandbox` creation). Covered by `TestKennelRejectsTenantCredentialsSourceOverrides` (`internal/controller/secrets_test.go`).
- **Verified clean:**
  - Gateway keys (`agw_sk_<base64url(32 random bytes)>`) are generated from `crypto/rand.Reader` (`gatewaykey.go:76-86`), stored only in a Kennel-owned `Secret` in `kennel.Namespace` (`gatewaykey.go:250-289`), mounted read-only with mode `0400` (`sandbox.go:236-250`), and **never logged or embedded in error messages**.
  - The cross-namespace `llm` `ConfigMap` (`gatewaykey.go:190-198`) writes only `keyHash` (`sha256:<hex>`), `owner`, `team`, `models`, `profile`, `sandbox`, and `kind` — **never plaintext `key`**.
  - Ownership checks (`controlledBy(..., kennel, "Kennel")` and `cm.Labels[kennelUIDLabel] == string(kennel.UID)`) prevent cross-tenant adoption/hijacking of Secrets, ConfigMaps, and ExternalSecrets.
  - `ensureSecretStore` (`secrets.go:93-150`) reads `UserCredentials` without logging `projectID` or `secret-access-credentials`, and only references the Secret by name/key in the `SecretStore`.
  - `internal/presets/postgres.go` scrubs DB URLs and passwords from all returned errors.

---

### 3. Webhook Security

- **Files audited:** `internal/webhook/v1alpha1/kennel_webhook.go`, `config/webhook/manifests.yaml`, `config/webhook/service.yaml`, `config/webhook-overlay/kustomization.yaml`, `config/webhook-overlay/namespace-selector-patch.yaml`.
- **Findings:**
  - **F-03 (High — Remediated):** `Security.Handle` checked `OwnerReferences` and `Finalizers`, but did not prevent tenants from setting `agentfarm.dev/force=true` on `Create` or `Update` (including `expiryOnly` updates). A tenant could annotate their own `Kennel` with `agentfarm.dev/force=true` and delete it, skipping `deleteGatewayKey` and leaving their gateway key hash permanently active in `llm`.
    - *Remediation:* Added checks in `Security.Handle` (`kennel_webhook.go:69-71,81-83`) denying any tenant `Create` with `agentfarm.dev/force` set or any tenant `Update` changing `agentfarm.dev/force`. Covered by `TestSecurity` cases (`force annotation on create/update/expiry-only update`).
  - **F-05 (High — Remediated):** `resourceBounds` (`kennel_webhook.go:254-273`) switched only on `cpu` and `memory` without a `default:` branch, allowing tenants to request arbitrary unbounded extended resources (e.g., `nvidia.com/gpu`, `ephemeral-storage`, `hugepages-*`) in `spec.overrides.resources`. Additionally, `imageAllowed` (`kennel_webhook.go:207-221`) accepted whitespace and `..` path traversal segments after a matching prefix.
    - *Remediation:* Added `overrideResourceBounds` rejecting any resource key other than `cpu` and `memory` in `overrides.Resources`, and hardened `imageAllowed` to reject whitespace, invalid leading characters (`/:@.`), and `..` segments. Covered by `TestSecurity` regression cases.
  - **F-06 (High — Remediated):**
    - *(a) Operator finalizer deadlock:* `Security.Handle` denied all `system:` callers and all `Finalizers` edits, blocking `KennelReconciler`'s own `Patch` calls to add/remove `control-plane.agentfarm.dev/kennel-cleanup` whenever the webhook was deployed. Remediated by adding `OperatorUsername` to `Security` / `operator.Options`, allowing **only** finalizer-only `Update`s (unchanged `Spec`, `Labels`, `Annotations`, `OwnerReferences`, and only `KennelFinalizer` toggled) from that exact ServiceAccount (`kennel_webhook.go:48-56,223-241`), wired via Kubernetes Downward API (`POD_NAMESPACE` + `POD_SERVICE_ACCOUNT`) in `config/manager/manager.yaml` and `cmd/kennel-operator/main.go`. Verified in `TestSecurityOperatorFinalizerUpdate` and live TLS envtest `TestManagerServesKennelAdmission` (both finalizer addition and deletion through the live webhook).
    - *(b) Webhook overlay namespace mismatch:* `config/webhook-overlay/kustomization.yaml` lacked `namespace: agent-sandbox-system`, causing `Service/webhook-service` and `ValidatingWebhookConfiguration.webhooks[*].clientConfig.service.namespace` to render in `namespace: system` while the Deployment ran in `agent-sandbox-system`. Remediated by adding `namespace: agent-sandbox-system` to `config/webhook-overlay/kustomization.yaml:3`.
- **Verified clean:**
  - Fails closed when `AGENTFARM_GATEWAY_MCP_ROLES` is unset/empty and `spec.gatewayMCP.servers` is non-empty (`kennel_webhook.go:183-203`).
  - Validates `AdmissionRequest.UserInfo.Groups` against `GatewayMCPRoles`, rejects unknown servers and unauthorized groups.
  - Enforces exact `owner` == `UserInfo.Username` and `req.Namespace == identity.NamespaceForSubject(subject)` and active `User` binding (`kennel_webhook.go:57-60,85-94`).
  - Enforces `AllowedImagePrefixes` on all containers, initContainers, and `overrides.Image`; blocks `AGENTFARM_` env prefix and invalid env var names; requires `runtimeClassName` in `{gvisor, kata}`; blocks host namespaces, `hostPath`, `hostPort`, privileged containers, `nodeName`, `ephemeralContainers`, and `resourceClaims`; bounds CPU (4), memory (8Gi), workspace (20Gi), and shmSize (2Gi).
  - `config/webhook-overlay/namespace-selector-patch.yaml` excludes `kube-system` and `agent-sandbox-system` on both `advisory.kennel.agentfarm.dev` (`failurePolicy: Ignore`) and `security.kennel.agentfarm.dev` (`failurePolicy: Fail`).

---

### 4. NetworkPolicy Correctness

- **Files audited:** `internal/controller/user_controller.go:202-211`, `internal/controller/user_rbac.go:181-233`, `internal/controller/cilium_policy.go:31-111`.
- **Critical/High/Important issues:** **No Critical, High, or Important issues found.**
- **Verified clean:**
  - `agentfarm-default-deny` (`user_controller.go:203-211`) selects all pods (`PodSelector: {}`) and enforces both `Ingress` and `Egress` deny-all.
  - `agentfarm-internal-allow` (`user_rbac.go:181-233`) allows ingress only from namespace `agent-sandbox-system`, egress UDP/TCP 53 only to `kube-system` pods labeled `k8s-app=kube-dns` (ANDed in a single `NetworkPolicyPeer`), and egress TCP 80/443/8080 only to `r.llmNamespace()` (`llm`).
  - `agentfarm-sandbox-fqdn` (`cilium_policy.go:31-111`) strictly validates exact FQDNs (rejecting IPs, wildcards, schemes, ports, bare hostnames), selects only `k8s:agentfarm.dev/sandbox-egress=fqdn` pods, removes unmanaged `specs` lists on reconcile, restricts DNS rules to exact `matchName` entries on `kube-dns:53` and TCP/443 to `toFQDNs`, and safely removes owned policy when disabled.
- **Low / Informational observations (I-01):**
  - On Cilium clusters where both `agentfarm-internal-allow` (K8s `NetworkPolicy`) and `agentfarm-sandbox-fqdn` (`CiliumNetworkPolicy`) are active, policy rules are additive: the L3/L4 `kube-dns:53` rule in `agentfarm-internal-allow` (needed to resolve internal `*.llm.svc.cluster.local` services) allows querying arbitrary external DNS names (potential DNS-tunneling egress channel) even though TCP/443 egress remains restricted by `toFQDNs`. When running exclusively on Cilium, consider replacing the K8s `NetworkPolicy` DNS rule with Cilium L7 `matchPattern: "*.<llm-ns>.svc.cluster.local"` rules.
  - `agentfarm-internal-allow` ingress allows any pod in `agent-sandbox-system`; once `sandbox-router` pod labels are standardized, tighten with a `PodSelector`.
  - Disabling `--enable-internal-network-policy` after previously enabling it does not delete an existing `agentfarm-internal-allow` policy (unlike Cilium egress, which calls `removeCiliumEgress`).

---

### 5. Finalizer Safety

- **Files audited:** `internal/controller/user_rbac.go:48-115,253-269`, `internal/controller/kennel_controller.go:230-286`.
- **Findings:**
  - **F-07 (High — Remediated):** `reconcileUserDelete` (`user_rbac.go:65-105`) previously listed and deleted all `Kennel`s in namespace `user.Name` *before* checking `controlledBy(ns, user, "User")`, so deleting a `User` in `NamespaceOwnershipConflict` could delete Kennels inside an unowned namespace. It also lacked a 5-minute `finalizerTimeout` condition when deletion stalled.
    - *Remediation:* Reordered `reconcileUserDelete` (`user_rbac.go:65-105`) to fetch `Namespace` and verify `controlledBy(ns, user, "User")` **first**, skipping both Kennel and Namespace deletion if the namespace is absent or foreign. Added `recordUserFinalizerTimeout` (`user_rbac.go:253-269`) recording `Ready=False (Reason=FinalizerTimeout)` after 5 minutes across waiting and persistent error paths. Covered by `TestUserDeleteDoesNotTouchForeignNamespaceKennels` and `TestUserDeleteTimeoutAndForceAnnotation`.
  - **F-09 (Medium — Remediated):** Added `"skippedPresetsConfigMap"` to `KennelReconciler.reconcileDelete` force-delete audit log (`kennel_controller.go:248`).
- **Verified clean:**
  - Deletion order cannot deadlock: `UserReconciler` deletes `Kennel`s first -> `KennelReconciler.reconcileDelete` runs without requiring an active `User` (checks `!kennel.DeletionTimestamp.IsZero()` first), deletes `llm` ConfigMap, Secret, ExternalSecret, and Presets ConfigMap, and removes `KennelFinalizer` -> `UserReconciler` then deletes `Namespace` -> removes `UserFinalizer`.
  - Both finalizers honor `agentfarm.dev/force=true` (admin-only, now enforced against tenants by webhook F-03) and enforce 5-minute timeout observability via `FinalizerTimeout`.

---

### 6. Dockerfile & Manager Hardening

- **Files audited:** `Dockerfile`, `internal/operator/manager.go`, `cmd/kennel-operator/main.go`, `config/manager/manager.yaml`, `config/manager/pdb.yaml`.
- **Findings:**
  - **F-09 (Medium — Remediated):** `cmd/kennel-operator/main.go:46-51` previously logged `AGENTFARM_GATEWAY_MCP_ROLES` JSON parse errors before calling `ctrl.SetLogger(...)`, silently dropping the error message before `os.Exit(1)`. Moved `ctrl.SetLogger` immediately after `flag.Parse()` (`main.go:34-36`).
- **Verified clean:**
  - `Dockerfile` uses multi-stage static build (`CGO_ENABLED=0`, `-trimpath -ldflags="-s -w"`), minimal runtime base (`gcr.io/distroless/static:nonroot`), explicit non-root `USER 65532:65532`, and copies no secrets.
  - `config/manager/manager.yaml` enforces `runAsNonRoot: true`, `seccompProfile: RuntimeDefault`, `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: [ALL]`, resource limits, probes, 2 replicas with leader election, and a `PodDisruptionBudget`.
  - `internal/operator/manager.go:80` configures `Client.Cache.DisableFor: [&corev1.Secret{}, &corev1.ConfigMap{}]`, `ReaderFailOnMissingInformer: true`, and namespace-scoped `SandboxTemplate` cache (`templates`).
  - Webhook server and endpoints are registered **only** when `options.Webhook != nil` (`manager.go:54-64,117-127`), with `AllowedImagePrefixes` validated at startup and `StartedChecker()` wired into `/readyz`.
- **Low / Informational observations (I-02):**
  - Pin `Dockerfile` base images (`golang:1.27-alpine`, `gcr.io/distroless/static:nonroot`) and `config/manager/manager.yaml` image (`ghcr.io/agent-farm/kennel-operator:latest`) to immutable `@sha256:` digests in release CI/deployment overlays.

---

### 7. Cross-Namespace Writes

- **Files audited:** `internal/controller/gatewaykey.go`, `internal/controller/kennel_controller.go`, `internal/controller/user_controller.go`, `internal/controller/user_rbac.go`.
- **Findings:**
  - **F-07 (High — Remediated):** Fixed `reconcileUserDelete` foreign-namespace Kennel deletion (see Section 5).
  - **F-09 (Medium — Remediated):** Hardened `gatewaykey.go:149,301` so an empty `kennel.UID` can never match an unlabeled `llm` ConfigMap during ensure or delete. Covered by `TestGatewayKeyEmptyUIDDoesNotAdoptOrDeleteUnlabeledConfigMap`.
- **Verified clean:**
  - The sole intentional cross-namespace write by `KennelReconciler` is the gateway-key hash `ConfigMap` in `r.llmNamespace()` (`llm`), which carries no cross-namespace `OwnerReferences`, is ownership-labeled (`agentfarm.dev/gateway-key=true`, `agentfarm.dev/managed-by=kennel-operator`, `agentfarm.dev/kennel-namespace`, `agentfarm.dev/kennel-name`, `agentfarm.dev/kennel-uid`), is ownership-checked before patch or delete, and is deleted first (with UID+ResourceVersion preconditions) during `KennelFinalizer` cleanup.

---

### 8. Upstream CRD, Kustomize & Envtest/E2E Validation

- **Local upstream CRDs discovered:**
  - `.cilium-envtest-assets/ciliumnetworkpolicies.yaml` (upstream Cilium `CiliumNetworkPolicy` v2 CRD) — **present and tested**.
  - Upstream External Secrets Operator (`ESO_CRD_PATH`) CRD bundle — **not cached locally**; `TestManagerReconcilesESOAndGatewayKeyEndToEnd` ran and passed against its built-in stub ESO CRDs (`internal/operator/eso_envtest_test.go:24-70`).
  - Pinned `sigs.k8s.io/agent-sandbox` CRDs (`agents.x-k8s.io_sandboxes.yaml`, `extensions.agents.x-k8s.io_sandboxtemplates.yaml`) — **loaded directly from Go module cache and tested** in `internal/operator/`.
- **Live-cluster E2E (`AGENTFARM_E2E=1 make test-e2e`):** **Not run** (requires a live Kubernetes cluster and `KUBECONFIG`). Verified compilation and clean skip via `go test -tags=e2e ./test/e2e/...`.

---

## Verification Outputs

All verification commands were run after completing all remediations and regression tests:

| Command | Result |
|---|---|
| `git diff go.mod go.sum` | **Clean** (empty output — zero dependency changes) |
| `kubectl kustomize config/default > /dev/null` | **PASS** (exit 0) |
| `kubectl kustomize config/webhook-overlay > /dev/null` | **PASS** (exit 0; verified `webhook-service` and `clientConfig.service.namespace` both resolve to `agent-sandbox-system`, and `namespaceSelector` excludes `kube-system` and `agent-sandbox-system`) |
| `go build ./... && go vet ./...` | **PASS** (exit 0, zero warnings) |
| `go test -v -tags=e2e ./test/e2e/...` | **PASS** (`TestUserAndKennelLifecycleE2E` compiles and skips cleanly without `AGENTFARM_E2E=1`) |
| `KUBEBUILDER_ASSETS="/Users/alex/Library/Application Support/io.kubebuilder.envtest/k8s/1.37.0-darwin-amd64" go test -count=1 ./...` | **PASS** (`cmd/sandbox-controlplane`, `internal/controller`, `internal/controlplane`, `internal/operator`, `internal/presets`, `internal/webhook/v1alpha1` all pass) |
| `CILIUM_CRD_PATH=".../.cilium-envtest-assets/ciliumnetworkpolicies.yaml" KUBEBUILDER_ASSETS="..." go test -v -count=1 ./internal/operator -run Cilium` | **PASS** (`TestManagerReconcilesCiliumPolicy` passed in 5.79s against real upstream Cilium CRD) |
| `AGENTFARM_E2E=1 make test-e2e` | **Not run** (requires live cluster) |
