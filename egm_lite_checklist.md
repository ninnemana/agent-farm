# EGM-Lite Execution Checklist — Phase 1

**Scope:** CRD types, scheme, generated CRDs, and module scaffolding.
**Design:** `docs/designs/kennel-operator.md` (Phases table, items 2-5 and 25-34).
**Spec review:** 4 P1, 6 P2 findings folded in.

## Tasks

- [x] **1. Create `go.mod` and `go.sum`.** Module `github.com/agent-farm/agent-farm`. Pin `sigs.k8s.io/controller-runtime` v0.25.2, `k8s.io/api` v0.37.2, `k8s.io/apimachinery` v0.37.2, and `sigs.k8s.io/agent-sandbox` v1.0.2. ESO is deferred to Phase 2 (typed vs `unstructured`). Run `go mod tidy`. Rationale: the operator imports the upstream `Sandbox`/`SandboxTemplate`; ESO is not imported in Phase 1.
- [x] **2. Create `PROJECT`.** operator-sdk project file: domain `agentfarm.dev`, repo `github.com/agent-farm/agent-farm`, resources `Kennel` (namespaced) and `User` (cluster-scoped). Rationale: `make manifests` and operator-sdk targets read it.
- [x] **3. Create `api/v1alpha1/groupversion_info.go`.** Register `control-plane.agentfarm.dev/v1alpha1` with `SchemeBuilder` and `AddToScheme`. Add the package-level `+kubebuilder:object:generate=true` marker (or a `doc.go` with it). Rationale: the CRD group/version and deepcopy generation.
- [x] **4. Create `api/v1alpha1/kennel_types.go`.** `KennelSpec`, `CredentialsSpec`, `GatewayMCPSpec`, `OverridesSpec`, `KennelStatus`, and the `Kennel`/`KennelList` types. Include:
  - `+kubebuilder:object:root=true`, `+kubebuilder:subresource:status`, `+kubebuilder:resource:scope=Namespaced,shortName=kennel`.
  - Printer columns: `Phase`, `Ready`, `Age`.
  - `KennelSpec`: `profile` (required), `owner` (required), `requestID`, `displayName`, `repoURL`, `gitRef`, `credentials`, `gatewayMCP`, `presets`, `overrides`, `operatingMode`, `shutdownTime`, `deletionPolicy`, `failedPodPolicy`.
  - `CredentialsSpec`: `backend` (enum `secret-manager`, default `secret-manager`), `backendPath`, `secretRef` (default `user-credentials`), `mcpServerNames`.
  - `GatewayMCPSpec`: `servers []string`.
  - `OverridesSpec`: `image *string`, `command []string`, `args []string`, `env map[string]string`, `ports []int32`, `resources *corev1.ResourceRequirements`, `workspace *resource.Quantity`, `shmSize *resource.Quantity`.
  - `KennelStatus`: `phase` (enum `Pending`, `Provisioning`, `Ready`, `Suspended`, `Failed`, `Deleting`), `conditions []metav1.Condition`, `sandboxRef`, `credentialsSecretRef`, `gatewayKeySecretRef`, `gatewayKeyConfigMapRef`, `presetsConfigMapRef` as `*corev1.LocalObjectReference`, `expiresAt *metav1.Time`, `apiURL string`.
  - Enums: `operatingMode` (`Running`, `Suspended`), `deletionPolicy` (`Delete`, `Retain`), `failedPodPolicy` (`Retain`, `Recreate`).
  - Defaults: `credentials.secretRef: user-credentials`, `credentials.backend: secret-manager`, `deletionPolicy: Delete`, `failedPodPolicy: Recreate`, `operatingMode: Running`.
  - Required fields use `+kubebuilder:validation:Required` or non-omitempty fields, not CEL.
  - CEL: `ports` 1-65535; `shutdownTime` must be in the future on create and may be past on update.
  - Rationale: the CRD is the public contract; dynamic defaults (`shutdownTime`, `displayName`, `backendPath`) stay in the controller.
- [x] **5. Create `api/v1alpha1/user_types.go`.** `UserSpec` (`subject`, `email`, `team`, `displayName`), `UserStatus` (`namespace`, `conditions`), and the `User`/`UserList` types. Include `+kubebuilder:object:root=true`, `+kubebuilder:subresource:status`, `+kubebuilder:resource:scope=Cluster,shortName=user`, and printer columns. Mark `subject` and `email` required. Rationale: the cluster-scoped identity object.
- [x] **6. Create `Makefile`.** Targets: `build`, `test`, `test-e2e`, `manifests`, `manifests-rbac`, `generate`, `proto`, `lint`, `envtest-assets`, `docker-build`, `deploy`. Pin `controller-gen` v0.18.0 and `setup-envtest` v0.25.2. `manifests` runs `controller-gen crd`; `manifests-rbac` runs `controller-gen rbac webhook` in Phase 2/3; `generate` runs `controller-gen object`; `proto` runs `buf generate`; `lint` runs `golangci-lint run`; `envtest-assets` runs `setup-envtest use`. Rationale: deterministic regeneration.
- [x] **7. Create `.golangci.yml`.** Enable the standard linters used by the repo; keep it minimal. Rationale: `make lint` must run.
- [x] **8. Create kustomize scaffolding.** `config/crd/kustomization.yaml`, `config/rbac/kustomization.yaml`, `config/rbac/service_account.yaml`, `config/webhook/kustomization.yaml`, `config/webhook/service.yaml`, `config/manager/kustomization.yaml`, `config/default/kustomization.yaml`. The `config/default` webhook patches are deferred to Phase 3. Rationale: `config/default` must build.
- [x] **9. Create `config/manager/manager.yaml`.** Operator Deployment with image, args, liveness/readiness probes, metrics port, resources, and the webhook port. Config wiring is Phase 2/3. Rationale: the manager manifest.
- [x] **10. Run `make generate`.** Produce `api/v1alpha1/zz_generated.deepcopy.go`. Rationale: generated, not hand-written.
- [x] **11. Run `make manifests`.** Produce `config/crd/bases/*.yaml` in Phase 1. `config/rbac/role.yaml` and `config/webhook/manifests.yaml` are generated in Phase 2/3, when the controller and webhook markers exist. Rationale: Phase 1 has no controller or webhook source yet.
- [x] **12. Defer webhook manifest verification to Phase 3.** The two `ValidatingWebhookConfiguration` entries (security `Fail`, advisory `Ignore`) are verified when `internal/webhook/v1alpha1/kennel_webhook.go` exists. Note that `namespaceSelector` is ignored for the cluster-scoped `User` resource; the `User` webhook must not rely on it. Rationale: the webhook source is Phase 3.
- [x] **13. Verify the phase gate.** Run `make generate`, `make manifests`, and `go build ./api/...`; confirm the generated files are checked in and `git diff` is clean after regeneration. Rationale: Phase 1 must leave the tree buildable and generated files deterministic.

## Post-Review Fixes

- [x] **F1. Add `ClusterRoleBinding` and leader-election RBAC.** `config/rbac/role_binding.yaml`, `config/rbac/leader_election_role.yaml`, and `config/rbac/leader_election_role_binding.yaml`; wired into `config/rbac/kustomization.yaml`.
- [x] **F2. Remove the inverted `shutdownTime` CEL rule.** The webhook enforces future-on-create and allows past-on-update in Phase 3. The `ports` rule is now item-level validation (`MaxItems=32`, items 1-65535), not CEL.
- [x] **F3. Pin `sigs.k8s.io/agent-sandbox` v1.0.2.** ESO is deferred to Phase 2; the `[⚠️ UNVERIFIED]` tag is resolved for agent-sandbox and the ESO tag becomes `[⏳ ACK]`.
- [x] **F4. Add `version: "2"` to `.golangci.yml`.**
- [x] **F5. Pin `setup-envtest` to v0.25.3; guard `test-e2e`, `proto`, and `docker-build` until their phases.**
- [x] **F6. Add liveness/readiness probes and the metrics port to `manager.yaml`.** Config wiring is Phase 2/3.
- [x] **F7. Schedule validation tests.** Phase 2 envtest for `ports` item bounds; Phase 3 webhook envtest for `shutdownTime`.
- [x] **F8. Add `manifests-rbac` for Phase 2/3.** Phase 1 `manifests` is CRD-only.
- [x] **F9. Defer `config/default` webhook patches to Phase 3.**
- [x] **F10. Replace the `ports` CEL rule with item-level validation.** The CEL rule exceeded the cost budget and the API server rejected the CRD; `MaxItems=32` plus item `minimum`/`maximum` is equivalent and valid.
- [x] **F11. Make `Spec` required for `Kennel` and `User`.** Removed `omitempty` and added `+required` so the CRD root requires `spec`.
- [x] **F12. Make `Credentials` a pointer.** `*CredentialsSpec` so the no-credentials branch is reachable for Go clients.
- [x] **F13. Reword the `shutdownTime` comment and add it to the webhook scope.** The Phase 3 webhook owns future-on-create.

## Deferred Empirical Tests

- Phase 2 envtest: `ports` outside 1-65535 is rejected.
- Phase 3 webhook envtest: create with a past `shutdownTime` is rejected; update to a past value is accepted.
- The `Sandbox` name ≤63 rule when `spec.service: true` is a Phase 3 webhook test.
- RBAC and webhook manifest generation is Phase 2/3.

## Unverified Blind-Spot Risks

- `[✅ VERIFIED]` `sigs.k8s.io/agent-sandbox` v1.0.2 is pinned; the `api/v1beta1` and `extensions/api/v1beta1` packages are imported in `tools.go`.
- `[⏳ ACK]` ESO is deferred to Phase 2; decide typed vs `unstructured` then. The root module pulls every provider, and the `apis` submodule does not contain `externalsecrets/v1beta1`.
- `[⏳ ACK]` The operator may not set `spec.service: true`; if it does, the `Sandbox` name must be ≤63 characters. Decide before Phase 2 and enforce in the Phase 3 webhook.
- `[⏳ ACK]` CEL cannot reference operator config (`MaxCPU`, `MaxMemory`, `MaxWorkspace`, `MaxShm`); those bounds stay in the webhook.
- `[⏳ ACK]` `namespaceSelector` is ignored for the cluster-scoped `User` webhook.

## Pre-Review Exclusions

- `cmd/kennel-operator/main.go` is Phase 2, not Phase 1.
- The PDB (`charts/kennel-operator/templates/pdb.yaml`) is Phase 6.
- The router configuration is a separate workstream.

---

### 🔍 Assumption Lifecycle Legend:

- `[⚠️ UNVERIFIED]`: Siloed external contract. Requires indisputable evidence to verify.
- `[⏳ ACK]`: Acknowledged assumption. Factual evidence unavailable; risk accepted and opaque-box empirical test strictly scheduled.
