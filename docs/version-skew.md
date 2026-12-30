# Version Skew and Upgrade/Rollback Policy

This document defines the supported version-skew matrix, API compatibility guarantees, ordered upgrade steps, and atomic rollback rules for Agent Farm components.

## Components in Scope

| Component | Artifact / API | Responsibility |
| --- | --- | --- |
| **CRDs** | `control-plane.agentfarm.dev/v1alpha1` (`User`, `Kennel`) | Authoritative cluster state |
| **kennel-operator** | `ghcr.io/agent-farm/kennel-operator`, `charts/kennel-operator` | Reconciles `User` and `Kennel` CRs, admission webhooks, quotas, NetworkPolicies, ESO, gateway keys, presets |
| **sandbox-controlplane** | `ghcr.io/agent-farm/sandbox-controlplane`, `charts/sandbox-controlplane` | Request-serving HTTP API (`OnboardUser`, `CreateSandbox`, `ResumeSandbox`, `MintToken`), Okta JWT auth, SAR + impersonation, Scoped-Token v2 minting, orphan namespace sweeping |
| **agent-farm CLI** | `cmd/agent-farm` | User CLI (`login`, `create`, `list`, `connect`, `why`, `doctor`) |
| **Upstream agent-sandbox & sandbox-router** | `sigs.k8s.io/agent-sandbox` (`v1.0.15` baseline), `agents.x-k8s.io`, `extensions.agents.x-k8s.io` | Upstream `Sandbox`/`SandboxTemplate` reconciliation and data-plane Scoped-Token v2 verification |

## Supported Version-Skew Matrix

Assume release minor version `N` (e.g. `0.x.y`). Patch releases within the same minor version are always mutually compatible.

| Component A | Component B | Supported Skew | Notes |
| --- | --- | --- | --- |
| **CRDs (`v1alpha1`)** | **kennel-operator** | CRDs `>=` Operator (up to `N+1`) | `v1alpha1` schemas are strictly additive-only; install CRDs before upgrading workloads. |
| **CRDs (`v1alpha1`)** | **sandbox-controlplane** | CRDs `>=` Control Plane (up to `N+1`) | Control plane tolerates unknown optional fields added in newer `v1alpha1` schemas. |
| **kennel-operator** | **sandbox-controlplane** | `N` with `N` or `N-1` (max 1 minor skew during rollout) | Upgrade `kennel-operator` before `sandbox-controlplane` so new CR fields and admission rules are active before writes. |
| **sandbox-controlplane** | **sandbox-router** | Any version supporting Scoped-Token v2 (`v2.<kid>.<payload>.<signature>`) | Both share `sigs.k8s.io/agent-sandbox/sandbox-router/authz`. Router must have `--authz-mode=scoped-token`, `--cache-enabled`, and a key set containing the control plane's active `kid`. |
| **agent-farm CLI** | **sandbox-controlplane** | CLI `N` with Control Plane `N` or `N-1`; Control Plane `N` with CLI `N-1` | HTTP/proto API preserves `token`, `token_expires_at`, `browser_url`, `MintToken`, and required DNS-1123 `name` on `CreateSandbox`. |
| **kennel-operator** | **Upstream agent-sandbox** | Pinned minor line (`sigs.k8s.io/agent-sandbox` `v1.0.x`) | Verify `Sandbox` / `SandboxTemplate` CRD compatibility before crossing upstream minor boundaries. |

### Platform Baseline

- Go toolchain: `1.27.0`
- Kubernetes API / client-go: `v0.37.2`
- controller-runtime: `v0.25.3`
- `sigs.k8s.io/agent-sandbox`: `v1.0.15`

## CRD Evolution Rules

- **`v1alpha1` is strictly additive-only**: new optional fields with safe defaults may be added, but existing fields MUST NOT be renamed, removed, or have their type or validation narrowed in ways that invalidate stored CRs.
- **Conversion webhook at `v1beta1`**: any breaking schema reorganization waits for `v1beta1`, accompanied by a storage-version migration and a conversion webhook served by `kennel-operator`.
- **RBAC parity**: `config/rbac/role.yaml` is the authoritative operator RBAC definition and `charts/kennel-operator/templates/rbac.yaml` MUST remain in 1-to-1 sync with it.

## Scoped-Token v2 and Router Keyring Rotation

`sandbox-controlplane` mints Ed25519 Scoped-Token v2 tokens (`v2.<kid>.<payload>.<signature>`) verified locally by `sandbox-router` without per-request Kubernetes API calls. To avoid token verification failures during key rotation or upgrades:

1. Publish a new versioned ConfigMap (`agentfarm-router-keys-<version>`) containing **both** the previous public key and the newly generated public key (two-key ring).
2. Roll the `sandbox-router` Deployment to mount the new versioned ConfigMap and wait for all router pods to report `Ready`.
3. Switch `sandbox-controlplane` to sign with the new `kid` (Secret mounted at `/var/run/secrets/agentfarm/signing-key/key.json`).
4. Keep the previous public key in the router's verification key set for at least **1x `tokenTTL`** (default `1h`) plus clock-skew buffer before publishing a subsequent ConfigMap that retires the old key.
5. Verify unknown `kid` tokens are rejected fail-closed (`401`/`403`) by `sandbox-router`.

## Ordered Upgrade Procedure

Perform upgrades in this order:

1. **Apply CRDs first** (`config/crd/bases/*.yaml`): confirm `Established=True` for `users.control-plane.agentfarm.dev` and `kennels.control-plane.agentfarm.dev`.
2. **Verify upstream `agent-sandbox` and `sandbox-router`**: confirm `Sandbox`/`SandboxTemplate` CRDs are current and `sandbox-router` is healthy with `--authz-mode=scoped-token` and `--cache-enabled`.
3. **Upgrade `kennel-operator`**:
   - Run `helm upgrade kennel-operator charts/kennel-operator -n agent-sandbox-system ...`.
   - Wait for `Deployment` rollout and `PodDisruptionBudget` health (`>= 2` replicas, `minAvailable: 1`).
   - If enabling admission webhooks (`webhook.enabled=true`), confirm TLS cert Secret (`agentfarm-webhook-cert`) and HTTPS `/readyz` before enforcing `security.kennel.agentfarm.dev` (`failurePolicy: Fail`).
4. **Upgrade `sandbox-controlplane`**:
   - Run `helm upgrade sandbox-controlplane charts/sandbox-controlplane -n agent-sandbox-system ...`.
   - Wait for `/readyz` and verify `GET /.well-known/sandbox-router-keys.json` matches the active key(s) loaded in `sandbox-router`.
5. **Distribute `agent-farm` CLI**: upgrade client binaries after control-plane rollout succeeds.

## Atomic Rollback Procedure

Rollback is executed **as a unit** across the control plane, operator, and router configuration:

1. **Revert workloads together**:
   - Roll back `sandbox-controlplane` (`helm rollback sandbox-controlplane <rev> -n agent-sandbox-system`).
   - Roll back `kennel-operator` (`helm rollback kennel-operator <rev> -n agent-sandbox-system`).
   - If router verification keys or router configuration changed in the same release, restore the previous two-key ConfigMap on `sandbox-router` so in-flight tokens signed during the rollout continue to validate until expiry.
2. **NEVER delete CRDs or `User`/`Kennel` CRs during rollback**:
   - Deleting CRDs or CRs is **destructive teardown**, not rollback. It triggers garbage collection of user namespaces, gateway keys, and upstream `Sandbox` workloads (note: the `Kennel` finalizer enforces a 5-minute cleanup timeout).
   - Because `v1alpha1` CRD changes are additive-only, leaving the newer CRD definitions installed is safe when rolling back `kennel-operator` and `sandbox-controlplane` to `N-1`.
3. **Verify post-rollback health**:
   - Confirm leader election lease acquisition in `kennel-operator` logs and `/readyz` on all replicas.
   - Confirm `sandbox-controlplane` `/readyz` and token minting + router verification for an existing `Kennel`.
