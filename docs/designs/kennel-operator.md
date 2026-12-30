# Agent Farm Operator (Kennel)

*   **Author**: Alex Ninneman
*   **Status**: Draft
*   **Date**: 2026-12-15

**Document status:** `docs/designs/kennel-operator.md` is the authoritative
design. `design_draft.md` is a working copy kept in sync. `DESIGN.md` is
historical and is not a source of truth.

--------------------------------------------------------------------------------

## Overview

Agent Farm is a greenfield Kubernetes operator derived from the fubotic control
plane. It turns a developer's coding-agent sandbox into a declarative custom
resource (`Kennel`) that the cluster reconciles, so the deployed state is
auditable in Kubernetes. Clients (UI, CLI, AI skill) talk directly to the
Kubernetes API with Okta OIDC identity, scoped by per-user namespaces. A
separate control plane remains for the request-serving features that are not
declarative: onboarding, token minting, conversations, A2A, feedback,
memory/skills proxies, and telemetry readout.

The design has two components. The **control plane** serves the API surface that
cannot be declarative and mints the short-lived router token. The
**`kennel-operator`** reconciles `Kennel` and `User` into upstream
`agents.x-k8s.io/Sandbox` objects, Secrets, ConfigMaps, namespaces, and status.
The two are separate binaries.

## The Problem

Today fubotic's control plane is a single Go binary that creates and manages
sandboxes imperatively. The deployed state is not fully declarative: the control
plane is the only writer, the sandbox lifecycle logic lives in request handlers,
and the binary assumes a single replica with in-process locks for the sandbox cap
and Secret Manager writes. A developer cannot create a sandbox directly with
their own identity; every operation passes through the control plane.

That shape causes three problems:

1.  **Auditing and visibility.** The desired state of a sandbox is not a
    first-class object in the cluster. Operators cannot inspect or diff it with
    standard Kubernetes tooling, and the control plane is a single point of
    failure for the lifecycle.
2.  **Client coupling.** The UI, CLI, and any future AI skill must all go through
    the control plane for sandbox CRUD, so the client layer cannot be swapped
    without changing the control plane.
3.  **Single-replica limits.** The in-process `keyedMutex` serializes the sandbox
    cap and Secret Manager writes, so the control plane cannot scale
    horizontally.

The proposed solution moves the sandbox lifecycle into a `Kennel` CRD and a
controller, lets clients create and manage `Kennel`s directly through the
Kubernetes API with Okta OIDC identity, and keeps the request-serving features
(conversations, A2A, feedback, proxies, telemetry, token minting) in the control
plane. Per-user namespaces provide read isolation that label-based RBAC cannot.
The upstream `Sandbox` controller and the `sandbox-router` remain in place; the
operator wraps them rather than replacing them.

## Goals

*   **Declarative sandbox lifecycle.** A `Kennel` CRD reconciled cluster-wide
    into the upstream `Sandbox`, credentials `ExternalSecret`, gateway-key
    Secret, presets ConfigMap, and status.
*   **Direct client access.** The UI, CLI, and AI skill can create and manage
    `Kennel`s through the Kubernetes API with Okta OIDC identity, without the
    control plane in the CRUD path.
*   **Read isolation.** Per-user namespaces (`u-<hash>`) with RBAC; team labels
    on the namespace; no team namespace.
*   **Credentials.** MCP credentials through a per-user `SecretStore` +
    `ExternalSecret`; gateway keys as operator-generated Kubernetes Secrets.
*   **A thin control plane.** Onboarding, token minting, conversations, A2A,
    feedback, memory/skills proxies, and telemetry readout stay request-serving.
*   **Operational contracts.** See [Operational Contracts](#operational-contracts).
*   **Greenfield.** No data migration from fubotic.

### Operational Contracts

The operational contracts are defined in [Observability](#observability),
[Rollout and Rollback](#rollout-and-rollback), [CLI](#cli),
[Secrets Broker](#secrets-broker), and
[Namespace Lifecycle](#namespace-lifecycle).

## Non-Goals

*   Migrating fubotic's data, adopting its existing `Sandbox` objects, or
    preserving its legacy per-user keys.
*   Replacing the upstream `agents.x-k8s.io/Sandbox` controller. The router is
    in scope: configure its existing scoped-token v2 support.
*   A VirtualCluster per team.
*   Routing request traffic through a reconcile loop.
*   A control plane that is the only path for `Kennel` CRUD.
*   A team namespace.
*   Aggregate team quota; `ResourceQuota` is namespace-scoped, so team budgets
    are unenforced in this release.
*   The UI lives in a separate repository (`agent-farm-ui`); it is out of scope
    for this repository.

## Open Questions

None at this time. The quota values, egress allowlist, signing-key rotation
cadence, override bounds, UI repository, and team budget policy are resolved.

## Critical User Journeys (CUJs)

### CUJ 1: First sandbox via the CLI

*   **Given**: A developer with an Okta account, onboarded (`User` CR exists and
    `status.namespace` is ready).
*   **When**: They run `agent-farm create` with a profile, repository, and
    credentials.
*   **Then**: `agent-farm create` calls `CreateSandbox`; the control plane writes
    the credentials, creates the `Kennel`, and returns the name and a token; the
    operator reconciles the upstream `Sandbox`, the credentials `ExternalSecret`,
    the gateway-key Secret, and the presets ConfigMap; the sandbox becomes
    `Ready`.

### CUJ 2: Direct-to-Kubernetes client

*   **Given**: A developer with a kubeconfig (Okta OIDC) and a `User` CR.
*   **When**: They `kubectl apply` a `Kennel` with a required `name`.
*   **Then**: The webhook validates the `SandboxTemplate` contract, the owner
    binding, the image allowlist, and the resource bounds; the operator
    reconciles the sandbox; the client calls `MintToken` to get a router token.

### CUJ 3: Suspend and resume

*   **Given**: A `Ready` `Kennel`.
*   **When**: The client patches `operatingMode: Suspended`, then `Running`.
*   **Then**: The pod is removed and recreated on the same workspace volume; the
    token is minted again.

### CUJ 4: TTL expiry

*   **Given**: A `Kennel` with `shutdownTime` (default now + 14 days) and
    `deletionPolicy: Delete`.
*   **When**: The time passes.
*   **Then**: The controller emits warnings at 3, 2, and 1 days before
    `shutdownTime`; the user can patch `shutdownTime` to extend or set
    `deletionPolicy: Retain` to disable deletion; at `shutdownTime` the
    controller deletes the `Kennel`, and the owner reference deletes the upstream
    `Sandbox` and the workspace.

### CUJ 5: Offboarding

*   **Given**: A `User` CR.
*   **When**: An admin deletes it.
*   **Then**: The namespace is deleted; the `Kennel`s and their finalizers run;
    the namespace finalizer removes itself. `force` bypasses cleanup and logs
    what it skipped.

### CUJ 6: Team change

*   **Given**: A `User` with a team.
*   **When**: An admin changes the team in the admin-only UI.
*   **Then**: The `User` controller updates the namespace labels and the
    team-lead RoleBindings. The control plane moves the backend secret from the
    old team path to the new one and updates the `ExternalSecret` path; the
    operator waits for `SecretSynced`. The `SecretStore` holds the backend URL
    and credentials, not the path.

## Technical Plan (Architecture)

### Components

*   **Control plane (`sandbox-controlplane`).** Request-serving. It handles
    onboarding, token minting, conversations, A2A, feedback, memory/skills
    proxies, and telemetry readout. It creates and reads CRs; it does not
    reconcile them.
*   **Operator (`kennel-operator`).** Reconciles `Kennel` and `User` into the
    upstream `agents.x-k8s.io/Sandbox`, Secrets, ConfigMaps, namespaces, and
    status. At least two replicas run with leader election for the controllers;
    every replica serves the webhook; a PodDisruptionBudget keeps one replica
    available.

### Topology

Namespaces are flat. The team grouping is a label, not nesting.

```text
host cluster
├── templates/                 # SandboxTemplate (shared, read-only)
├── agent-sandbox-system/      # agent-sandbox controller, sandbox-router,
│                              # operator, team ConfigMaps
├── llm/                       # agentgateway + gateway-key hash ConfigMaps
└── u-<hash>                   # Kennel, UserCredentials Secret,
                               # SecretStore, ExternalSecret, credentials Secret,
                               # gateway-key Secret, presets ConfigMap,
                               # upstream Sandbox + pod, ResourceQuota,
                               # LimitRange, NetworkPolicy
```

The user namespace name is `u-<first 32 hex of sha256(subject)>`. The `User` CR
records the mapping in `status.namespace`. There is no team namespace: the user
namespace is labeled with its team(s) (`agentfarm.dev/team-<team>=true`), and
team ConfigMaps live in `agent-sandbox-system`. The `User` controller creates a
RoleBinding in each user namespace for each team's lead group, granting read on
`kennels` and `pods/log` but not `secrets`; gateway-key Secrets are owner-only.

### CRDs

`Kennel` is namespaced; `User` is cluster-scoped. Field definitions are in
`### CRD Schemas`.

`Profile` is not a CRD; `SandboxTemplate` is the source of truth and the
`Kennel` webhook validates the contract. `Team`, `TeamMembership`, `Preset`, and
`ApiKey` are not CRDs; teams and API keys live in ConfigMaps, presets in
Postgres. `GatewayKey` is not a CRD; the gateway key is an owned Secret and
`llm` ConfigMap child of `Kennel`.

### CRD Schemas

**`Kennel.spec`**

| Field | Type | Required | Default | Constraints |
| --- | --- | --- | --- | --- |
| `profile` | string | yes | none | Must name an existing `SandboxTemplate`. |
| `owner` | string | yes | none | Okta subject; must match the authenticated identity. |
| `requestID` | string | no | none | Propagated as an annotation. |
| `displayName` | string | no | generated | 1-64 ASCII letters, digits, spaces, hyphens, or underscores. |
| `repoURL` | string | no | empty | Git repository URL. |
| `gitRef` | string | no | default branch | Requires `repoURL`. |
| `credentials.backend` | enum | no | `secret-manager` | Advisory; the per-user `SecretStore` backend wins. |
| `credentials.backendPath` | string | no | `teams/<team>/users/<hash>/mcp` | Backend path for the MCP credentials. |
| `credentials.secretRef` | string | no | `user-credentials` | Name of the `UserCredentials` Secret. |
| `credentials.mcpServerNames` | []string | no | empty | Names of MCP servers. |
| `gatewayMCP.servers` | []string | no | empty | Must be selectable gateway MCP servers. |
| `presets` | []string | no | empty | Preset IDs. |
| `overrides` | object | no | empty | Bounded by the webhook. |
| `operatingMode` | enum | no | `Running` | `Running`, `Suspended`. |
| `shutdownTime` | RFC3339 | no | now + 14d | Must be in the future on create; a past value is allowed on update to force expiry. |
| `deletionPolicy` | enum | no | `Delete` | `Delete`, `Retain`. |
| `failedPodPolicy` | enum | no | `Recreate` | `Retain`, `Recreate`. |

**`overrides`:** `image` (string), `command` ([]string), `args` ([]string),
`env` (map[string]string), `ports` ([]int32), `resources`
(corev1.ResourceRequirements), `workspace` (resource.Quantity), `shmSize`
(resource.Quantity). All fields are optional pointers; maps merge, lists
replace, scalars replace. CEL enforces `ports` 1-65535 and `shmSize` <=
`MaxShm`; the webhook enforces image, env prefix, and resource bounds.

**`Kennel.status`:** `phase` (`Pending`, `Provisioning`, `Ready`, `Suspended`,
`Failed`, `Deleting`), `conditions`, `sandboxRef`, `credentialsSecretRef`,
`gatewayKeySecretRef`, `gatewayKeyConfigMapRef`, `presetsConfigMapRef`,
`expiresAt`, `apiURL`.

**`User.spec`:** `subject` (string, required), `email` (string, required),
`team` (string, optional), `displayName` (string, optional). **Status:**
`namespace`, `conditions`. The `User` object name is
`u-<first 32 hex of sha256(subject)>`.

### Upstream Lifecycle Mapping

The operator is the single owner of `Kennel` lifecycle. It does not set
`shutdownTime` or `shutdownPolicy` on the upstream `Sandbox`; the upstream
controller would tear down the Pod and Service at `shutdownTime` regardless of
`shutdownPolicy`, and `shutdownPolicy` only governs the Sandbox object (default
`Retain`). Instead, the operator deletes the `Sandbox` at `shutdownTime` when
`deletionPolicy: Delete` and leaves it when `Retain`. Suspend patches the
upstream `Sandbox` `operatingMode` to `Suspended`; resume patches it to
`Running`. `failedPodPolicy` maps directly to the upstream field; the `Kennel`
default is `Recreate`, and the design accepts the divergence from the upstream
`Retain` default. If the operator sets `spec.service: true`, the `Sandbox` name
must be at most 63 characters; the webhook enforces that bound.

### SandboxTemplate Contract

`SandboxTemplate` is the upstream `extensions.agents.x-k8s.io/v1beta1` kind. It
is namespaced; the shared templates live in `templates/` and the operator reads
them cross-namespace. The operator inlines the template's `SandboxBlueprint`
(`spec.podTemplate`, `spec.volumeClaimTemplates`,
`spec.persistentVolumeClaimRetentionPolicy`, `spec.service`,
`spec.failedPodPolicy`) into the `Sandbox`; the upstream `Sandbox` has no
`templateRef`, so no same-namespace reference is needed. The operator also reads
`spec.networkPolicyManagement` and `spec.networkPolicy`. It does not read an
`egressProfile`; egress is selected by the template's `networkPolicy` or by an
`agentfarm.dev/egress-profile` annotation. Overrides replace scalar fields and
merge maps; lists are replaced, not merged. The upstream object is
`agents.x-k8s.io/v1beta1 Sandbox`.

The webhook rejects a `Kennel` whose `profile` does not name an existing
`SandboxTemplate`, whose image is outside `AllowedImagePrefixes`, whose
`runtimeClassName` is not `gvisor` or `kata`, or whose resources exceed the
configured bounds. The `overrides` bounds are: image must match
`AllowedImagePrefixes`; command and args are free-form; env names must not use
the reserved `AGENTFARM_` prefix; ports are 1-65535; resources must not exceed
`MaxCPU` (4) or `MaxMemory` (8Gi); workspace size must not exceed `MaxWorkspace`
(20Gi); `shmSize` must not exceed `MaxShm` (2Gi).

### Config and Object Schemas

**Operator config:** `AllowedImagePrefixes` ([]string), `MaxCPU`/`MaxMemory`
(resource.Quantity), `MaxWorkspace`/`MaxShm` (resource.Quantity),
`GatewayMCPRoles` (map[string][]string), `DBURL` (string). `GatewayMCPRoles`
keys are gateway MCP server names; the webhook reads the caller's groups from
`AdmissionRequest.userInfo.groups`. Env vars:
`AGENTFARM_ALLOWED_IMAGE_PREFIXES`, `AGENTFARM_MAX_CPU`,
`AGENTFARM_MAX_MEMORY`, `AGENTFARM_MAX_WORKSPACE`, `AGENTFARM_MAX_SHM`,
`AGENTFARM_GATEWAY_MCP_ROLES`. `AGENTFARM_DB_URL` is mounted from a Secret, not
set as a plaintext env var.

**Control-plane config:** `ListenAddr`, `OktaIssuer`, `OktaClientID`,
`OktaAudience`, `SigningKeyPath`, `DatabaseURL`, `SecretsBackend`,
`RouterPublicKeyPath`.

**Webhook:** two `ValidatingWebhookConfiguration` entries. Security rules
(`owner` binding, image allowlist, resource bounds, runtime class) use
`failurePolicy: Fail`. Advisory rules (`displayName` format, `gitRef` requires
`repoURL`, `shutdownTime` future-on-create) use `failurePolicy: Ignore`. Both
use `sideEffects: None`, `admissionReviewVersions: ["v1"]`,
`timeoutSeconds: 10`, and a `namespaceSelector` that excludes `kube-system` and
`agent-sandbox-system`.

**Secrets:** `SecretStore` uses the `gcpsm` provider with
`auth.secretRef: user-credentials`; `ExternalSecret` uses `refreshInterval: 1h`,
`secretStoreRef: user-credentials`, `target.name: <kennel>-mcp`, and `dataFrom`
the backend path. The gateway-key Secret name is `<kennel>-gateway-key`; the
`llm` ConfigMap name is `<namespace-hash>-<kennel>-gateway-key`; the watch label
is `agentfarm.dev/gateway-key=true`. `data` keys: `key` (the `agw_sk_` value),
`keyHash` (SHA-256 hex), `owner`, `team`, `models`, `profile`, `sandbox`, and
`kind`. The key is 32 random bytes, base64url-encoded after the `agw_sk_`
prefix. The operator writes the key once and rotates it only on owner/team
change.

**User controller:** RoleBinding grants `get/list/watch` on `kennels` and
`pods/log`. `ResourceQuota` defaults and maxima:

| Resource | Per sandbox | Default namespace quota (3 sandboxes) | Maximum namespace quota (8 sandboxes) |
| --- | --- | --- | --- |
| `requests.cpu` | 2 | 6 | 16 |
| `requests.memory` | 4Gi | 12Gi | 32Gi |
| `limits.cpu` | 4 | 12 | 32 |
| `limits.memory` | 8Gi | 24Gi | 64Gi |
| `count/kennels.control-plane.agentfarm.dev` | 1 | 3 | 8 |
| `requests.storage` | 20Gi | 60Gi | 160Gi |
| `persistentvolumeclaims` | 1 | 3 | 8 |
| `pods` | 1 | 6 | 16 |

`LimitRange` sets default requests and limits. `NetworkPolicy` allows ingress
from the router and egress to the LLM gateway, DNS, the API server, and the
allowlisted package registries and Git hosts. The pod does not reach the secrets
backend; ESO does.

### Controllers

*   **`KennelReconciler`.** Watches `Kennel`; owns the upstream `Sandbox`, the
    credentials `ExternalSecret`, the presets `ConfigMap`, and the gateway-key
    `Secret`; manages the `llm` hash `ConfigMap` through its finalizer (it is
    not owner-referenced because `llm` is a different namespace); watches
    `SandboxTemplate` and the user namespace label. Reconcile: run the finalizer on delete; default
    `shutdownTime` to now + 14 days; emit T-3/T-2/T-1 warnings; delete at TTL
    only when `deletionPolicy: Delete`; resolve the `SandboxTemplate`; ensure the
    `<kennel>-mcp` `ExternalSecret`; generate `agw_sk_<random>` and write the
    gateway-key Secret and `llm` hash ConfigMap; resolve the presets bundle from
    the read-only Postgres store and write the ConfigMap; build or update the
    upstream `Sandbox`; observe its conditions and update status; requeue for TTL
    and pending dependencies.
*   **`UserReconciler`.** Watches `User`; owns the `Namespace`, `RoleBinding`,
    `ResourceQuota`, `LimitRange`, and `NetworkPolicy`. Reconcile: create the
    namespace and its RBAC/quota/policy; create the `SecretStore`
    (`user-credentials`) from the `UserCredentials` Secret; add the namespace
    finalizer; update `status.namespace` and conditions. Team changes reconcile
    the labels and team-lead RoleBindings. On `User` deletion, delete the
    namespace; the finalizer honors `force`.

### Secrets flow

MCP credentials go to the configured backend (Secret Manager, OpenBao, or
Vault). The control plane writes them; the operator creates the per-user
`SecretStore` from the `UserCredentials` Secret and the per-`Kennel`
`ExternalSecret` (`<kennel>-mcp`), which ESO syncs into a Kubernetes Secret the
pod mounts. The Okta subject is the identifier: namespace `u-<hash>`, backend
path `teams/<team>/users/<hash>/mcp`.

Onboarding writes the `UserCredentials` Secret in the user namespace. It
contains the backend URL and the per-user backend credentials. The operator
reads it to build the `SecretStore`; the tenant cannot read it because tenant
RBAC excludes `secrets`. Onboarding provisions the per-user backend identity;
the control plane holds the backend admin credential used to create it.

The operator withholds the upstream `Sandbox` until the `<kennel>-mcp`
`ExternalSecret` reports `SecretSynced`; the `Kennel` condition
`CredentialsSynced` reflects this. When `credentials` is absent, the operator
skips the `<kennel>-mcp` `ExternalSecret` and the `CredentialsSynced` gate.

Gateway keys are operator-generated Kubernetes Secrets in the user namespace;
the hash + metadata goes to a ConfigMap in `llm`. The `Kennel` finalizer deletes
both. The finalizer has a 5-minute timeout and records a failure condition if it
cannot finish.

The control plane runs an idempotent sweeper keyed on live `Kennel` UIDs and
purges conversations and A2A rows for UIDs that no longer exist. It does not
watch `Kennel` deletions. The control plane owns backend deletion and removes
the backend path when the `Kennel` is deleted. The operator deletes the
`<kennel>-mcp` `ExternalSecret`; `deletionPolicy: Delete` governs the synced
Kubernetes Secret, not the remote backend secret.

### Router and tokens

The control plane mints a short-lived Ed25519 Scoped-Token v2 bound to the
sandbox's namespace, name, UID, port, method, and path (or sandbox-scoped for
browser sessions). The upstream `sandbox-router` already verifies scoped-token
v2 locally with a key set; there is no `TokenReview`, `SubjectAccessReview`,
token Secret, or operator in the data path. A `MintToken` RPC serves
direct-to-Kubernetes clients; `CreateSandbox`/`ResumeSandbox` still return
tokens; the browser keeps the `?token=` bootstrap.

Tokens use the upstream wire format `v2.<kid>.<payload>.<signature>` and have a
1-hour TTL. The control plane publishes a JSON key set
`{"keys":[{"kid":"...","publicKey":"..."}]}` in a versioned ConfigMap in
`agent-sandbox-system`; the router reads it through
`--authz-scoped-token-verification-keys-file`. The router accepts any key in the
set and rejects an unknown `kid`. V2 requires `--cache-enabled` and Pod read
RBAC. Rotation: publish the new key under a new ConfigMap name, roll the router
Deployment, wait one token TTL, retire the old key. Rotate every 90 days, plus
an immediate emergency rotation on suspected compromise.

### Control plane changes

Onboarding creates the `User` CR and writes the `UserCredentials` Secret.
`CreateSandbox` validates, writes credentials to the backend, creates the
`Kennel` (required client-supplied `name`), and returns name/phase/URLs/token.
`GetSandbox`/`ListSandboxes` read `Kennel` CRs. `SuspendSandbox`/`ResumeSandbox`
patch `Kennel.spec.operatingMode`. `DeleteSandbox` deletes the `Kennel` and its
conversations. `ListProfiles` lists valid `SandboxTemplate`s. Conversations,
A2A, feedback, memory/skills proxies, and telemetry readout are unchanged. A2A
runs inside `sandbox-controlplane`; `cmd/a2a-gateway` is retired.

The client-supplied `name` is the idempotency key. The control plane uses a
conditional backend create and does not take the in-process `keyedMutex`; it
runs multiple replicas.

### Handler Contracts

| Handler | Validation | Idempotency | Errors |
| --- | --- | --- | --- |
| `CreateSandbox` | `validateCreate`; profile, repo, resources, credentials | Client-supplied `name`; existing name returns the existing `Kennel` | `InvalidArgument`, `AlreadyExists`, `PermissionDenied` |
| `GetSandbox`/`ListSandboxes` | Namespace from identity | Read-only | `NotFound` |
| `SuspendSandbox`/`ResumeSandbox` | `operatingMode` transition | Patch is idempotent | `NotFound`, `FailedPrecondition` |
| `DeleteSandbox` | Owner check | Delete is idempotent | `NotFound` |
| `MintToken` | Owner check; port, method, path | Short-lived token | `PermissionDenied`, `NotFound` |
| `ListProfiles` | None | Read-only | None |

### Data flow

```mermaid
flowchart LR
  client[UI / CLI / AI skill]
  kube[Kubernetes API]
  kennel[Kennel CR]
  cp[control plane]
  op[kennel-operator]
  sb[upstream Sandbox]
  eso[External Secrets]
  backend[Secret Manager / OpenBao / Vault]
  pg[Postgres presets]
  router[sandbox-router]
  agent[agent adapter]

  client -->|create Kennel| kube
  kube -->|stores| kennel
  client -->|onboard, mint token| cp
  cp -->|create User, write creds| kube
  cp -->|write creds| backend
  kennel -->|watch| op
  op -->|create Sandbox, Secret, ConfigMap| kube
  op -->|create ExternalSecret| eso
  eso -->|read| backend
  op -->|read presets| pg
  client -->|token| router
  router -->|verify locally| agent
  router -->|proxy| sb
  sb --> agent
```

### Error Handling

| Controller | Transient | Terminal | Requeue | Condition |
| --- | --- | --- | --- | --- |
| `KennelReconciler` | API-server conflict, ESO not synced | Template not found, invalid override | 30s for pending dependencies; TTL at `shutdownTime` | `Ready`, `CredentialsSynced`, `GatewayKeyReady`, `PresetsReady`, `SandboxReady` |
| `UserReconciler` | Namespace terminating | Invalid team | 30s | `Ready` |

### CLI

`agent-farm login` calls onboarding; `create` calls `CreateSandbox`; `list`
reads `Kennel`s; `connect` calls `MintToken`; `why` walks conditions; `doctor`
checks the kubeconfig, OIDC, and namespace.

### Secrets Broker

The control plane writes credentials to the backend and is idempotent on the
client-supplied `name`. Drift is a mismatch between the desired backend path and
the `ExternalSecret` `spec.dataFrom`. Deletion removes the backend path and the
`ExternalSecret`.

### Namespace Lifecycle

The `User` controller creates the namespace eagerly on `User` creation. The
orphan sweeper deletes namespaces that have no `User`, are older than 24 hours,
and carry the `agentfarm.dev/orphan-candidate=true` label; it emits an event
before deletion. The control plane owns the sweeper; the operator does not
delete namespaces. `force` is the admin-only annotation
`agentfarm.dev/force=true`; it bypasses cleanup and logs the backend paths,
gateway keys, and workspace data it skipped.

## Alternatives Considered

### Alternative A: VirtualCluster per team

*   **Pros**: Strong API isolation per team; a separate API server and etcd;
    team-level RBAC.
*   **Cons**: The sandbox pods, the `Sandbox` controller, the router, and the
    `SandboxTemplate`s live in the host cluster, so a vcluster isolates API
    objects, not the workload. It adds cross-cluster reconciliation and a
    per-team control plane.
*   **Reason for Rejection**: the workload stays host-side, so the
    isolation benefit does not justify the cross-cluster complexity.

### Alternative B: Shared workloads namespace with label-based RBAC

*   **Pros**: One namespace; no per-user RBAC.
*   **Cons**: Kubernetes RBAC cannot filter by label, so any user with `list`
    sees every `Kennel`.
*   **Reason for Rejection**: read isolation fails.

### Alternative C: Admission policy for read scoping

*   **Pros**: No per-user namespaces.
*   **Cons**: Admission control only intercepts writes; it cannot stop `get`,
    `list`, or `watch`.
*   **Reason for Rejection**: it cannot enforce read isolation.

### Alternative D: Shared team `SecretStore`

*   **Pros**: One store per team; fewer backend identities.
*   **Cons**: A shared store has team-wide read credentials and cannot enforce
    per-user read isolation; a user who can create an `ExternalSecret` can read
    another user's path.
*   **Reason for Rejection**: per-user read isolation requires a
    per-user store.

### Alternative E: Manual Kubernetes Secret for MCP credentials

*   **Pros**: No backend dependency; simple.
*   **Cons**: The user manages the Secret; no backend per-user policies; the pod
    mounts a user-managed Secret.
*   **Reason for Rejection**: the backend-based flow already covers
    existing and user-entered credentials; a manual Secret adds a second
    credential path.

### Alternative F: One-shot Job or adoption controller for migration

*   **Pros**: Handles existing objects.
*   **Cons**: This is greenfield; there is no fubotic data to migrate.
*   **Reason for Rejection**: no data to migrate.

### Alternative G: `ControlPlane` CRD

*   **Pros**: One CRD deploys the control plane.
*   **Cons**: The control plane is a separate component; a CRD adds coupling.
*   **Reason for Rejection**: the control plane is deployed by
    Helm/manifests; a CRD adds a second lifecycle and RBAC surface.

### Alternative H: `AgentSandbox` as the CRD name

*   **Pros**: Matches the domain name.
*   **Cons**: The kind name collides with the upstream `Sandbox`.
*   **Reason for Rejection**: `Kennel` avoids the name clash.

### Alternative I: IAP authentication

*   **Pros**: Reuses fubotic's existing auth.
*   **Cons**: IAP is Google-specific; the new system uses Okta OIDC.
*   **Reason for Rejection**: IAP is Google-specific and does not
    provide the Okta group claims the team model needs.

### Alternative J: `TokenReview` on the user's long-lived kubeconfig token

*   **Pros**: No token minting; Kubernetes-native.
*   **Cons**: The long-lived kubeconfig token becomes the data-plane credential;
    a leaked kubeconfig grants API and sandbox access; per-request API-server
    load.
*   **Reason for Rejection**: the Ed25519 mint is short-lived and
    verified locally.

### Alternative K: `TokenRequest` + `TokenReview` + `SubjectAccessReview`

*   **Pros**: Short-lived, audience-scoped tokens; no signing key in the control
    plane.
*   **Cons**: Authorizes the service account, not the user; stores a bearer
    token at rest; adds API-server round-trips; breaks when the operator is
    down; drops UID and per-route scope.
*   **Reason for Rejection**: the Ed25519 mint is short-lived,
    route-scoped, UID-bound, and verified locally.

### Alternative L: Status-only CRDs (`Profile`, `Team`, `TeamMembership`, `Preset`, `ApiKey`)

*   **Pros**: Declarative; GitOps-visible.
*   **Cons**: They validate rather than reconcile; five controllers, RBAC
    blocks, and envtest suites for admission control; `ApiKey` usage in status is
    a hot-path etcd write.
*   **Reason for Rejection**: `Profile` is replaced by
    `SandboxTemplate` directly; teams and API keys move to ConfigMaps; presets
    to Postgres.

### Alternative M: Team namespace

*   **Pros**: A place for team-scoped resources; team-lead RBAC in one
    namespace.
*   **Cons**: Namespace proliferation; team quota still cannot aggregate across
    user namespaces; most team resources are ConfigMaps or Postgres.
*   **Reason for Rejection**: team labels on the user namespace plus
    per-namespace RoleBindings are simpler.

### Alternative N: Make the existing control plane HA and persist desired state

*   **Pros**: No new CRD or second binary; reuses the existing handlers.
*   **Cons**: The control plane remains the only writer; clients stay coupled;
    the desired state is still not a first-class cluster object.
*   **Reason for Rejection**: it does not solve the auditing and
    client-coupling problems.

### Alternative O: Suspend on TTL expiry instead of deleting

*   **Pros**: No irreversible workspace loss; the user can resume.
*   **Cons**: Suspended sandboxes consume quota and require a separate reaper.
*   **Reason for Rejection**: the design chooses deletion to bound
    quota; a warning window and patching `shutdownTime` are the mitigation.

### Alternative P: Clients write the upstream `Sandbox` directly

*   **Pros**: No wrapper CRD; no duplicated lifecycle fields; clients use the
    upstream schema directly.
*   **Cons**: The upstream object has no place for credentials, presets, gateway
    keys, or the owner binding; every client would need to create and own the
    child Secrets and ConfigMaps.
*   **Reason for Rejection**: the wrapper carries the credential,
    preset, and gateway-key children plus the owner binding; without it, every
    client re-implements that lifecycle.

## Non-Functional Requirements

### Security

Okta OIDC to Kubernetes RBAC; per-user namespaces for read isolation; per-user
`SecretStore` with backend per-user policies; Ed25519 router tokens verified
locally; image allowlist and owner binding in the webhook; `failurePolicy: Fail`
scoped to security-relevant rules.

Sandbox pods run under `gvisor` or `kata`, selectable per `SandboxTemplate`
profile. The default egress posture allows DNS, the Kubernetes API server, the
LLM gateway, the secrets backend, and the allowlisted hosts below; all other
egress is denied. A stricter or looser posture can be selected per profile.
`NetworkPolicy` alone cannot enforce FQDN allowlists; this posture requires a
CNI with FQDN policy (Cilium, Calico) or an egress proxy.

| Category | Hosts |
| --- | --- |
| Go | `proxy.golang.org`, `sum.golang.org`, `storage.googleapis.com` |
| npm | `registry.npmjs.org` |
| PyPI | `pypi.org`, `files.pythonhosted.org` |
| Rust | `crates.io`, `static.crates.io`, `index.crates.io` |
| Maven | `repo.maven.apache.org`, `repo1.maven.org` |
| Ruby | `rubygems.org` |
| Git | `github.com`, `api.github.com`, `codeload.github.com`, `raw.githubusercontent.com`, `objects.githubusercontent.com`, `gitlab.com`, `bitbucket.org` |
| Container registries (optional) | `registry-1.docker.io`, `ghcr.io`, `quay.io` |

Two risks are accepted by the platform team: the operator trusts the
`UserCredentials` backend URL (no allowlist), and the sandbox owner can read the
gateway-key Secret. The first means a compromised `UserCredentials` can point
the operator at an arbitrary backend; the second means a compromised sandbox can
use its own gateway key until rotation. Team leads can read `pods/log`, which may
expose secrets the agent printed; this is accepted for team support.

### Authorization

`MintToken` verifies that the caller's Okta subject equals `Kennel.spec.owner`
and that the `Kennel` is in the caller's namespace; otherwise it returns
`PermissionDenied`. The control plane writes `Kennel`s with a user-scoped client
that forwards the caller's Okta token (`Impersonate-User`), so the admission
subject is the user, not the control-plane service account. Its admin-scoped
client is used only for `User` and `UserCredentials` writes. Control-plane RPCs
authorize with `SubjectAccessReview` against the caller's Kubernetes identity;
`MintToken` additionally checks `Kennel.spec.owner`.

The tenant Role grants `get`, `list`, `watch`, `create`, `update`, and `delete`
on `kennels` in the user namespace, and `get` on `pods/log`. It does not grant
`secrets`. The owner may read the specific `<kennel>-gateway-key` Secret through
a `resourceNames` rule; `UserCredentials` is not readable by the tenant. `User`,
`ResourceQuota`, `LimitRange`, `NetworkPolicy`, `SecretStore`, and `RoleBinding`
are admin-only. The webhook rejects a `Kennel` whose `spec.owner` does not match
the authenticated subject.

### Risks and Mitigations

| Failure mode | Blast radius | Mitigation | Owner |
| --- | --- | --- | --- |
| Operator pod down | No reconcile; TTL, suspend, and resume stall | At least two replicas with leader election; PodDisruptionBudget | Platform |
| Webhook down | `Kennel` writes rejected | Every replica serves the webhook; scope `Fail` to security-relevant rules | Platform |
| ESO down | Pod starts without MCP credentials | Withhold the `Sandbox` until `ExternalSecret` reports `SecretSynced` | Operator |
| Secrets backend down | Credential writes fail | Retry with backoff; set a condition; do not create a partial `Kennel` | Control plane |
| Postgres down | Presets unavailable | Cache the last-known bundle; set a condition; requeue | Operator |
| Router down | Data-plane access fails | Existing router HA; no operator in the data path | Platform |
| Control plane down | No onboarding or `MintToken`; conversations and A2A unavailable | Multiple replicas; clients cache tokens until expiry | Platform |
| A2A in the control plane | Public and peer listeners widen exposure | NetworkPolicy restricts A2A peers; audit the listeners | Platform |
| API-server throttling | Reconcile delays | Client-side rate limiting and exponential backoff | Operator |

### Performance

The router verifies tokens locally, so there are no per-request API-server
calls. The operator uses namespace-scoped informers for `Kennel` and `Sandbox`
and `ByObject` for Secrets; the cache grows with users x objects. At 1,000 users
and 3 sandboxes per user, the estimated object count is 3,000 `Kennel`s, 3,000
`Sandbox`s, 3,000 gateway-key Secrets, and 3,000 `llm` ConfigMaps. The operator
memory budget is 2 GiB at that scale. The `llm` ConfigMap count is acceptable up
to 3,000 sandboxes; above that, batch per team. ESO refreshes each
`ExternalSecret` hourly, so the backend call rate is one per sandbox per hour.
The operator uses a bounded Postgres connection pool of 10 per replica.

### Rollout and Rollback

CRDs are additive-only in `v1alpha1`; a conversion webhook is added at
`v1beta1`. The version-skew matrix is published in `docs/version-skew.md` and
covers control plane, operator, CRDs, and the router. The router is in scope; it
already supports scoped-token v2, so the change is configuration and a
Deployment roll on key rotation. Rollback is a unit: operator + control plane
+ router revert together, and the CRs are kept (deleting them is teardown). The
operator RBAC is generated from `config/rbac`; the `Kennel` finalizer has a
5-minute timeout. The proto keeps `token`/`token_expires_at`/`browser_url` and
adds `MintToken` and the required `name` field.

### Observability

`requestID` propagates to every child object, log, and event as an annotation,
and to each condition message; the metric table is bounded; conditions carry a
redacted message and a cause taxonomy; `agent-farm why <kennel>` walks the
dependency chain; router denials are logged and counted.

Condition types: `Ready`, `CredentialsSynced`, `GatewayKeyReady`,
`PresetsReady`, `SandboxReady`. `User` conditions: `Ready`, `NamespaceReady`,
`RBACReady`. Reasons: `Reconciling`, `TemplateNotFound`,
`ExternalSecretNotSynced`, `GatewayKeyFailed`, `PresetsUnavailable`,
`SandboxFailed`. Cause taxonomy: `UserError`, `DependencyError`,
`PlatformError`. Metrics: `agentfarm_kennel_reconcile_total{result}`,
`agentfarm_kennel_phase{phase}`, `agentfarm_externalsecret_sync_seconds`,
`agentfarm_gatewaykey_created_total`,
`sandbox_router_authz_decisions_total{decision,sandbox_namespace}`,
`agentfarm_user_reconcile_total{result}`,
`agentfarm_namespace_terminating_seconds`, `agentfarm_token_mint_total{result}`.
Labels are enums; no user IDs.

## Additional Resources

*   [`ANALYSIS.md`](../../ANALYSIS.md), [`DESIGN.md`](../../DESIGN.md),
    [`docs/host-namespaces.md`](../host-namespaces.md),
    [`concepts_brief.md`](../../concepts_brief.md).
*   The fubotic source at [`fubotic/ctrl-plane`](../../fubotic/ctrl-plane)
    (behavior reference only).
*   Operator SDK v1.42.3, controller-runtime v0.25.2, `k8s.io/api` v0.37.2.

## Future Improvements

*   **Batch gateway-key ConfigMaps per team** if the per-sandbox count becomes a
    problem in `llm`.
*   **Okta-based backend authentication** (token exchange) instead of static
    backend credentials.
*   **Team-level budgets** (summed usage) beyond `ResourceQuota`.
*   **Lazy namespace creation** if the namespace count becomes a problem.
*   **A read-scoping admission policy** if per-user namespaces become too heavy.

## Detailed Implementation Plan

This is a greenfield project. The control plane packages are ported from
`fubotic/ctrl-plane` and adapted to the CR-backed model.

### Phases

| Phase | Items | Gate |
| --- | --- | --- |
| 1: Types and manifests | 2-5, 25-34 | `go build ./api/...`, `make manifests` |
| 2: Operator controllers | 1, 6-17, 20-23 | `go build ./...`, envtest create/update/delete |
| 3: Webhook and config | 18-19, 24 | webhook envtest |
| 4: Control plane | 35-66, 82-87 | `go test ./internal/...` |
| 5: CLI | 67-69 | CLI tests |
| 6: Packaging and e2e | 70-81, 88-90 | `make test-e2e` |

The router is configured, not modified. It lives in
`kubernetes-sigs/agent-sandbox/sandbox-router` and already supports scoped-token
v2; its gate is a two-key-ring and unknown-`kid` test.

### Target Files to Create/Modify

#### Operator (`kennel-operator`)

1.  `cmd/kennel-operator/main.go` (Create). Manager wiring: scheme, leader
    election, webhook server, `KennelReconciler` and `UserReconciler`, metrics,
    health probes.
1a. `Dockerfile` (Create). Builds `cmd/kennel-operator` for the distroless image.
2.  `api/v1alpha1/groupversion_info.go` (Create). Registers
    `control-plane.agentfarm.dev/v1alpha1`.
3.  `api/v1alpha1/kennel_types.go` (Create). `Kennel` spec/status, CEL markers,
    printer columns, defaults.
4.  `api/v1alpha1/user_types.go` (Create). `User` spec/status.
5.  `api/v1alpha1/zz_generated.deepcopy.go` (Create, generated). Deepcopy.
6.  `internal/controller/kennel_controller.go` (Create). `KennelReconciler`:
    finalizer (5-minute timeout), T-3/T-2/T-1 warnings, `shutdownTime`
    defaulting, `deletionPolicy`, `failedPodPolicy`, `operatingMode`, template
    resolution, `ExternalSecret`, gateway key, presets, upstream `Sandbox`,
    `requestID` annotation, status.
7.  `internal/controller/user_controller.go` (Create). `UserReconciler`:
    namespace, RBAC, `ResourceQuota`, `LimitRange`, `NetworkPolicy`,
    `SecretStore`, `status.namespace`, conditions, `force` annotation,
    orphan-candidate label, finalizer ordering, team changes.
8.  `internal/controller/sandbox_builder.go` (Create). Builds the upstream
    `Sandbox` from a `SandboxTemplate` plus overrides; injects gateway env,
    mounts the presets ConfigMap, sets labels/annotations/lifecycle, and removes
    `ANTHROPIC_API_KEY`; ported from
    `fubotic/ctrl-plane/internal/sandbox/build.go`.
9.  `internal/controller/policy.go` (Create). Override bounds; ported from
    `fubotic/ctrl-plane/internal/sandbox/policy.go`.
10. `internal/controller/displayname.go` (Create). Display-name generation;
    ported from `fubotic/ctrl-plane/internal/sandbox/displayname.go`.
11. `internal/controller/presets.go` (Create). Reads the `presets` table
    (`id`, `kind`, `slug`, `name`, `body`) through `internal/preset`; selects
    rows by `Kennel.spec.presets`; renders the `<kennel>-presets` ConfigMap with
    keys `persona.md`, `skills/<slug>.md`, and `guardrails.md`; requeues every 5
    minutes. The read-only DB Secret is `agentfarm-presets`; the pool is 10.
12. `internal/controller/secrets.go` (Create). `SecretStore` and
    `ExternalSecret` management; ported from
    `fubotic/ctrl-plane/internal/secrets/externalsecret.go`.
13. `internal/controller/gatewaykey.go` (Create). Generates `agw_sk_<random>`
    (32 random bytes, base64url), writes the gateway-key Secret, and renders the
    `llm` ConfigMap `<namespace-hash>-<kennel>-gateway-key` with keys `key`,
    `keyHash` (SHA-256 hex), `owner`, `team`, `models`, `profile`, `sandbox`, and
    `kind`; rotates only on owner/team change; ported from
    `fubotic/ctrl-plane/internal/gatewaykey/gatewaykey.go`.
14. `internal/controller/conditions.go` (Create). Condition helpers and the
    cause taxonomy.
15. `internal/controller/metrics.go` (Create). Operator metrics only:
    `agentfarm_kennel_reconcile_total`, `agentfarm_kennel_phase`,
    `agentfarm_externalsecret_sync_seconds`, `agentfarm_gatewaykey_created_total`,
    `agentfarm_user_reconcile_total`, `agentfarm_namespace_terminating_seconds`.
    The control plane owns `agentfarm_token_mint_total`; the router owns
    `sandbox_router_authz_decisions_total`.
16. `internal/controller/profile.go` (Create). Template contract validation;
    ported from `fubotic/ctrl-plane/internal/sandbox/profile.go`.
17. `internal/controller/status.go` (Create). Phase mapping: `Pending` (no
    `Sandbox`), `Provisioning` (not ready), `Ready`, `Suspended`, `Failed`,
    `Deleting`; ported from
    `fubotic/ctrl-plane/internal/sandbox/status.go` with the new phases.
18. `internal/webhook/v1alpha1/kennel_webhook.go` (Create). Two webhook
    entries: security rules (template contract, owner binding, image allowlist,
    resource bounds, runtime class, gateway MCP roles) with `failurePolicy: Fail`;
    advisory rules (`displayName` format, `gitRef` requires `repoURL`) with
    `failurePolicy: Ignore`.
19. `internal/operator/config/config.go` (Create). Reads the
    `agent-sandbox-system/kennel-operator-config` ConfigMap; keys:
    `allowedImagePrefixes`, `maxCPU`, `maxMemory`, `maxWorkspace`, `maxShm`,
    `gatewayMCPRoles`. `dbURL` is read from the `agentfarm-db` Secret. The
    webhook reads the same ConfigMap through the manager.
20. `internal/controller/suite_test.go` (Create). envtest setup.
21. `internal/controller/kennel_controller_test.go` (Create). Cases: create,
    update, delete, drift (mutate the `Sandbox` image), dependency failure
    (missing template), repeated reconcile (no duplicate children), TTL expiry.
22. `internal/controller/user_controller_test.go` (Create). Cases: create
    namespace, team change, delete, `force`.
23. `internal/controller/sandbox_builder_test.go` (Create). Cases: template
    mapping, override merge, invalid image, resource bounds.
24. `internal/webhook/v1alpha1/kennel_webhook_test.go` (Create). Cases: valid,
    missing template, owner mismatch, image outside allowlist, resources over
    bounds, invalid runtime class, invalid gateway MCP role.
25. `config/crd/bases/*.yaml` (Create, generated). CRDs.
25a. `config/rbac/role.yaml` markers: `kennels`/`users`/`namespaces`
    (get/list/watch/create/update/delete, finalizers), `sandboxes`
    (get/list/watch/create/update/delete), `externalsecrets`/`secretstores`
    (get/list/watch/create/update/delete), `secrets` (get/create/update/delete),
    `configmaps` in `llm` (get/create/update/delete), `events` (create),
    `leases` (get/create/update).
26. `config/rbac/role.yaml` (Create, generated). RBAC.
27. `config/webhook/manifests.yaml` (Create, generated). Webhook config.
28. `config/manager/manager.yaml` (Create). Operator Deployment.
29. `config/default/kustomization.yaml` (Create). Kustomize entrypoint.
30. `config/crd/kustomization.yaml`, `config/rbac/kustomization.yaml`,
    `config/rbac/service_account.yaml`, `config/webhook/kustomization.yaml`,
    `config/webhook/service.yaml`, `config/manager/kustomization.yaml`, and the
    `config/default` webhook patches (Create).
31. `Makefile` (Create). Targets: `build`, `test`, `test-e2e`, `manifests`,
    `generate`, `proto`, `lint`, `envtest-assets`, `docker-build`, `deploy`.
32. `.golangci.yml` (Create).
33. `PROJECT` (Create). operator-sdk project file.
34. `go.mod` (Create); `go.sum` (generated by `go mod tidy`). One module at the repo root,
    `github.com/agent-farm/agent-farm`. Dependencies include
    `sigs.k8s.io/controller-runtime` v0.25.2, `k8s.io/api` v0.37.2,
    and `sigs.k8s.io/agent-sandbox` v1.0.2 (the `api/v1beta1` and
    `extensions/api/v1beta1` packages). ESO is added in Phase 2 (typed or
    `unstructured`). Register all schemes in `main.go`.

#### Router (external, configuration)

The router lives in `kubernetes-sigs/agent-sandbox/sandbox-router` and already
supports scoped-token v2 with `kid` and a multi-key file. Configure it; do not
modify it:

- `--authz-mode=scoped-token`
- `--authz-scoped-token-verification-keys-file=<mounted JSON key set>`
- `--cache-enabled` (required by v2) with cluster-wide Pod read RBAC
- a versioned ConfigMap name in the Pod template, so a key-set change rolls the
  Deployment

The gate is a two-key-ring and unknown-`kid` test against the existing
implementation. No router code change is required.

#### Control plane (`sandbox-controlplane`)

35. `cmd/sandbox-controlplane/main.go` (Create). Wiring: config, Okta verifier,
    token minter, Kubernetes client, secrets backend, server, conversations,
    presets, teams, feedback, proxies, telemetry, A2A, downloads, HTTP handler.
36. `internal/server/server.go` (Create). `Server` and dependencies.
37. `internal/server/create.go` (Create). `CreateSandbox` validates, writes
    credentials, creates the `Kennel` (required `name`), returns URLs/token.
    `name` is a DNS-1123 label, 1-63 characters. Existing name owned by the
    caller returns the existing `Kennel`; another owner returns `AlreadyExists`.
    Order: write credentials, create `Kennel`, read status, mint token; on a
    partial failure, delete the `Kennel`. The impersonating client is per
    request, cached by token hash. `UserCredentials` keys: `backendURL`,
    `username`, `password`.
38. `internal/server/lifecycle.go` (Create). `Get`/`List`/`Suspend`/`Resume`/
    `Delete` on `Kennel` CRs. `Delete` also purges conversations and the backend
    path.
39. `internal/server/profiles.go` (Create). `ListProfiles` lists valid
    `SandboxTemplate`s.
40. `internal/server/agentchat.go` (Create). Chat and `/v1` read `Kennel` status.
41. `internal/server/token.go` (Create). `MintToken` RPC.
42. `internal/server/onboarding.go` (Create). Creates the `User` CR and the
    `UserCredentials` Secret.
43. `internal/server/apikeys.go` (Create). API keys in ConfigMaps; ported from
    `fubotic/ctrl-plane/internal/apikey/apikey.go`.
44. `internal/server/validate.go` (Create). Request validation; ported from
    `fubotic/ctrl-plane/internal/server/validate.go`.
45. `internal/server/auth.go` (Create). Replaces `RequireIAPUser` with Okta
    OIDC plus `SubjectAccessReview` and impersonation; ported from
    `fubotic/ctrl-plane/internal/server/auth.go`.
46. `internal/conversation/{service.go,store.go,postgres.go,memstore.go,reaper.go}`
    and `internal/conversation/migrations/0001_conversations.sql` (Create).
    Ported conversation store.
47. `internal/preset/{service.go,types.go,postgres.go,memstore.go}` and
    `internal/preset/migrations/0001_presets.sql` (Create). Ported preset store.
48. `internal/team/{service.go,store.go,verifier.go,admin.go}` (Create). Teams
    in ConfigMaps.
49. `internal/feedback/{service.go,storage.go,github.go,image.go}` (Create).
    Ported feedback.
50. `internal/memory/{proxy.go,distill.go}` and `internal/skills/proxy.go`
    (Create). Ported proxies.
51. `internal/sandboxtelemetry/{handler.go,loki.go}` (Create). Ported telemetry
    readout.
52. `internal/a2a/{server.go,engine.go,store.go,postgres.go,memstore.go,reaper.go,ui.go,upstream.go,card.go,types.go,errors.go,notify.go,sandboxes.go}`
    and `internal/a2a/config/config.go` (Create). Ported A2A gateway.
53. `internal/token/mint.go` (Create). Keep the fubotic implementation: it
    already calls `authz.MintScopedTokenV2` and `authz.MintScopedTokenV2Sandbox`
    from `sigs.k8s.io/agent-sandbox/sandbox-router/authz`, so the wire format
    `v2.<kid>.<payload>.<signature>` cannot drift from the router.
54. `internal/secrets/backend.go` (Create). GCP Secret Manager implementation
    of `SecretManagerAPI`; OpenBao and Vault are follow-up. `writer.go` defines
    the interface.
55. `internal/secrets/payload.go` (Create). Credentials payload; ported.
56. `internal/secrets/externalsecret.go` (Dropped). The operator owns the only
    `externalsecret.go` port; the control plane does not keep a second copy.
57. `internal/identity/identity.go` (Create). Okta subject, namespace hash,
    owner key.
58. `internal/auth/okta.go` (Create). Okta OIDC verifier (replaces
    `internal/iap`).
59. `internal/okta/{client.go,mapper.go}` (Create). Okta group mapper; ported.
60. `internal/compat/{anthropic.go,chat.go,compat.go,gateway.go,openai.go,wire.go}`
    (Create). `/v1` compatibility; ported.
61. `internal/telemetry/telemetry.go` (Create). Access logs and OTLP; ported.
62. `internal/keysweep/{lease.go,live.go,reaper.go,secretmanager.go}` and
    `cmd/key-sweeper/main.go` (Create). Ported orphan sweeper.
63. `proto/sandbox/v1/{sandbox,conversation,preset,team,feedback}.proto`
    (Create, copied from `fubotic/ctrl-plane/proto/sandbox/v1`). Add `MintToken`
    and the `name` field to `sandbox.proto`:

    ```proto
    message MintTokenRequest {
      string namespace = 1;
      string name = 2;
      uint32 port = 3;
      string method = 4;
      string path = 5;
      bool browser_session = 6;
    }
    message MintTokenResponse {
      string token = 1;
      google.protobuf.Timestamp expires_at = 2;
    }
    service SandboxService {
      rpc MintToken(MintTokenRequest) returns (MintTokenResponse);
    }
    message CreateSandboxRequest {
      // existing fields 1-12
      string name = 13;
    }
    ```

64. `gen/` (Create, generated). Connect/protobuf output.
65. `internal/controlplane/config/config.go` (Create). Fields: `ListenAddr`,
    `OktaIssuer`, `OktaClientID`, `OktaAudience`, `SigningKeyPath`,
    `DatabaseURL`, `SecretsBackend`, `RouterPublicKeyPath`, `ConfigFile`,
    `LogLevel`, `MetricsAddr`, `A2AListenAddr`, `DownloadsDir`.
66. `internal/server/create_test.go`, `internal/server/lifecycle_test.go`,
    `internal/server/token_test.go`, `internal/server/onboarding_test.go`,
    `internal/server/apikeys_test.go`, `internal/conversation/service_test.go`,
    `internal/conversation/store_test.go`, `internal/preset/service_test.go`,
    `internal/preset/store_test.go`, `internal/team/service_test.go`,
    `internal/team/store_test.go`, `internal/feedback/service_test.go`,
    `internal/a2a/server_test.go`, `internal/a2a/engine_test.go`,
    `internal/token/mint_test.go`, `internal/secrets/backend_test.go`,
    `internal/secrets/payload_test.go` (Create). Ported and adapted tests.

#### CLI (`agent-farm`)

67. `cmd/agent-farm/main.go` (Create). CLI entry.
68. `internal/cli/{login.go,create.go,list.go,connect.go,why.go,doctor.go}`
    (Create). `login` calls onboarding; `create` calls `CreateSandbox`;
    `connect` calls `MintToken`; `why` walks conditions; `doctor` checks the
    environment.
69. `internal/cli/{login,create,list,connect,why,doctor}_test.go` (Create).

#### UI

70. `agent-farm-ui` (separate repository, out of scope). OIDC login, `Kennel`
    CRUD, `MintToken`, and `why` views. It consumes the Kubernetes API and
    `MintToken`; its changes are tracked there. The control plane no longer
    serves `/`; it redirects to the UI repository's deployment.

#### Manifests and docs

71. `charts/kennel-operator/{Chart.yaml,values.yaml,templates/deployment.yaml,templates/service.yaml,templates/rbac.yaml,templates/webhook.yaml,templates/configmap.yaml,templates/pdb.yaml}`
    (Create). Operator Deployment, Service, RBAC, webhook, ConfigMap, and
    PodDisruptionBudget. Kustomize (`config/`) is authoritative; the chart is
    rendered from it. The webhook uses cert-manager and the
    `agentfarm-webhook-cert` Secret.
72. `charts/sandbox-controlplane/{Chart.yaml,values.yaml,templates/deployment.yaml,templates/service.yaml,templates/configmap.yaml,templates/rbac.yaml,templates/networkpolicy.yaml,templates/serviceaccount.yaml,templates/_helpers.tpl,templates/externalsecret.yaml}`
    (Create). Port/adapt `fubotic/charts/ctrl-plane`; keep its ExternalSecrets
    for feedback, presets, conversations, telemetry, Okta, and the signing key.
73. `README.md` (Create). Project overview and quick start.
74. `docs/designs/kennel-operator.md` (Modify). The published design.
75. `docs/host-namespaces.md` (Modify). Update the topology, namespace
    lifecycle, and quota sections to match this design.
76. `docs/operator.md` (Create). Operator guide.
77. `docs/cli.md` (Create). CLI guide.
78. `docs/parity.md` (Create). The parity checklist against `ANALYSIS.md`.
79. `docs/version-skew.md` (Create). Compatibility rules for control plane,
    operator, CRDs, and router.

#### Tests

80. `test/e2e/e2e_test.go` (Create). kind e2e: deploy the operator, CRDs, a stub
    upstream `Sandbox` controller that sets `Ready=True` and creates a fake pod,
    bootstrap `templates`/`llm` namespaces and a `SandboxTemplate` fixture,
    create a `Kennel`, verify the upstream objects, suspend/resume/delete, TTL.
81. `test/e2e/kind/config.yaml` (Create). kind cluster config.
82. `cmd/rex-connect/main.go` (Create). Ported CLI.
83. `cmd/fubotic-acp/main.go` (Create). Ported CLI.
84. `internal/server/downloads.go` (Create). Serves `/downloads/`.
85. `internal/token/keyring.go` (Create). Publishes a versioned
    `agent-sandbox-system/agentfarm-router-keys-<version>` ConfigMap containing
    the JSON key set `{"keys":[{"kid":"...","publicKey":"..."}]}`; rotates on
    startup when the active key is older than 90 days and on an admin endpoint.
    The router Deployment is rolled on each new ConfigMap name.
86. `internal/keysweep/namespace.go` (Create). Deletes namespaces with no
    `User`, older than 24 hours, labeled `agentfarm.dev/orphan-candidate=true`;
    emits an event.
87. `internal/secrets/writer.go` (Create). `SecretManagerAPI` interface.
87a. `internal/secrets/{directsync_e2e.go,memory_e2e.go}`,
    `cmd/sandbox-controlplane/backends_e2e.go`, and
    `internal/feedback/memstore_e2e.go` (Create, `-tags e2e`). Ported e2e
    fakes.
88. `proto/buf.yaml`, `proto/buf.gen.yaml` (Create). Buf config with the
    `go_package_prefix` override.
89. `config/rbac/role_binding.yaml`, `config/rbac/leader_election_role.yaml`,
    `config/rbac/leader_election_role_binding.yaml`,
    `config/rbac/metrics_service.yaml`, `config/rbac/metrics_monitor.yaml`
    (Create).
90. `charts/kennel-operator/templates/pdb.yaml` (Create). PodDisruptionBudget.

### Ports

| New path | Source | Change |
| --- | --- | --- |
| `internal/controller/secrets.go` | `fubotic/ctrl-plane/internal/secrets/externalsecret.go` | Keep `Ensure`, `EnsureGatewayKey`, `EnsureSandboxKey`, `DeleteSandboxKey`, and `SweepSandboxKeys`; replace the `SecretSynced` poll with a watch and `RequeueAfter`. |
| `internal/controller/gatewaykey.go` | `fubotic/ctrl-plane/internal/gatewaykey/gatewaykey.go` | Keep `newKey`, `issue`, `EnsureSandboxWithTeam`, `RevokeSandbox`, `RefreshSandboxTeam`, `RefreshUserSandboxTeams`, and `Rotate`. |
| `internal/server/apikeys.go` | `fubotic/ctrl-plane/internal/apikey/apikey.go` | Keep the ConfigMap format. |
| `internal/auth/okta.go` | `fubotic/ctrl-plane/internal/iap` and `internal/okta` | Replace IAP verification; keep the Okta group mapper. |
| `internal/server/validate.go` | `fubotic/ctrl-plane/internal/server/validate.go` | Keep `validateCreate`. |
| `internal/controller/sandbox_builder.go` | `fubotic/ctrl-plane/internal/sandbox/build.go` | Keep the template contract and annotations. |
| `internal/controller/policy.go` | `fubotic/ctrl-plane/internal/sandbox/policy.go` | Keep the override bounds. |
| `internal/controller/displayname.go` | `fubotic/ctrl-plane/internal/sandbox/displayname.go` | Keep `GenerateDisplayName`, `ValidateDisplayName`, and `DisplayNameOf`. |
| `internal/controller/profile.go` | `fubotic/ctrl-plane/internal/sandbox/profile.go` | Keep `Describe`. |
| `internal/controller/status.go` | `fubotic/ctrl-plane/internal/sandbox/status.go` | Keep `PhaseOf`. |
| `internal/keysweep/*` | `fubotic/ctrl-plane/internal/keysweep/*` | Port the sweeper. |

`internal/controller/secrets.go` is the only `externalsecret.go` port; the
control plane does not keep a second copy. `internal/okta/mapper.go` is the only
Okta group mapper. The webhook is the authoritative validator; `policy.go` and
`profile.go` are helpers; `validateCreate` drops the `maxSandboxesPerUser`
check.

### Port Deltas

| Port | Removed behavior | Changed signature | New error mapping |
| --- | --- | --- | --- |
| `sandbox_builder` | Direct `Sandbox` mutation | `Build(template, kennel)` | `TemplateNotFound` |
| `policy` | Override bounds only | `Validate(overrides, config)` | `InvalidArgument` |
| `secrets` | Direct Secret Manager writes | `Ensure(ctx, kennel)` | `DependencyError` |
| `gatewaykey` | Per-user key | `Ensure(ctx, kennel)` | `DependencyError` |
| `server/create` | `keyedMutex` | `Create(ctx, req)` | `AlreadyExists` |
| `server/lifecycle` | In-process locks | `Patch(ctx, req)` | `FailedPrecondition` |
| `server/auth` | `RequireIAPUser` | `RequireOktaUser` | `Unauthenticated` |

### Identifier Rename

The target module path is `github.com/agent-farm/agent-farm`; rewrite imports
from `github.com/fubotv/fubotic/...` to it.

| fubotic identifier | Agent Farm identifier |
| --- | --- |
| `FUBOTIC_` env prefix | `AGENTFARM_` |
| `fubotic.fubo.tv/` annotation and label prefix | `agentfarm.dev/` |
| `fbk_` API key prefix | `afk_` |
| `accounts.google.com:` IAP subject | Okta `sub` claim |
| `fubotic-purpose`/`fubotic-sandbox`/`fubotic-owner` labels | `agentfarm.dev/purpose`/`sandbox`/`owner` |
| `x-fubotic-*` headers | `x-agentfarm-*` |
| `fubotic/` model prefix | `agentfarm/` |
| `agw-sbx-`/`agw-key-`/`agw-proxy-` prefixes | `agentfarm-sbx-`/`agentfarm-key-`/`agentfarm-proxy-` |

`agw_sk_` stays: it is the agentgateway key prefix, not a fubotic identifier.

Annotation and label inventory: `agentfarm.dev/request-id`,
`agentfarm.dev/owner`, `agentfarm.dev/managed-by`, `agentfarm.dev/team-<team>`,
`agentfarm.dev/gateway-key`, `agentfarm.dev/egress-profile`,
`agentfarm.dev/orphan-candidate`, `agentfarm.dev/force`,
`agentfarm.dev/ttl-warning`.

### Verification Plan

*   **Build**: `make build`; `go build ./...` for a compile check.
*   **Unit tests**: `go test ./...` for the operator, control plane, and CLI.
*   **envtest**: `make test` requires `KUBEBUILDER_ASSETS`; webhook tests install
    a self-signed cert. Each controller test asserts the child object set, the
    `Kennel` phase and conditions, and the requeue result. The e2e stub sets
    `Sandbox` conditions `Ready=True` and creates a fake pod.
*   **Static analysis**: `golangci-lint run`.
*   **E2E**: `make test-e2e` on a local kind cluster; verify the `Kennel` to
    `Sandbox` mapping, credentials `ExternalSecret`, gateway-key Secret + hash
    ConfigMap, presets ConfigMap, suspend/resume/delete, and TTL.
*   **Parity**: `docs/parity.md` marks each `ANALYSIS.md` item as verified, not
    verified, or intentionally changed.
