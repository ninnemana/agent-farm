# DESIGN — Agent Farm operator (Kennel)

This document is the single reconciled topology for the Agent Farm operator. It
supersedes the earlier shared-namespace draft and the "not a decision" framing in
`docs/host-namespaces.md`. It is a greenfield project modeled on fubotic's
externally observable behavior; it does not migrate fubotic's data.

**Toolchain (verified):** Operator SDK **v1.42.3**, controller-runtime
**v0.25.2**, Kubernetes libraries **v0.37.1**, Go **1.27.3**. Target clusters are
Kubernetes **1.36+**, so CRDs use `apiextensions.k8s.io/v1` and no feature newer
than 1.36.

**API group / domain:** `control-plane.agentfarm.dev`, version `v1alpha1`.

**Two components:**

1. **Control plane** (`sandbox-controlplane`) — request-serving: onboarding,
   token minting, conversations, A2A, feedback, memory/skills proxies, telemetry
   readout. It creates and reads CRs; it does not reconcile them.
2. **Operator** (`kennel-operator`) — reconciles `Kennel`, `GatewayKey`, and
   `User` into upstream `agents.x-k8s.io/Sandbox` objects, Secrets, ConfigMaps,
   namespaces, and status.

They are separate binaries, deployed separately (Helm/manifests). The operator
does not deploy the control plane.

---

## 1. Design principles

1. **Reconcile declarative state; never route request traffic through a
   controller.** The control plane's request paths stay request-serving.
2. **Level-triggered and idempotent.** Every reconcile derives actions from the
   observed state of the CR and its children. Repeated reconciles with no change
   produce no writes.
3. **No blocking waits in `Reconcile`.** ExternalSecret sync, GatewayKey
   readiness, and TTL use watches and `RequeueAfter`.
4. **Owner references where namespaces allow; finalizers only for
   cross-namespace or external cleanup.** The upstream `Sandbox`, credentials
   `ExternalSecret`, presets `ConfigMap`, and gateway-key `Secret` share the user
   namespace and are owned. The gateway-key hash `ConfigMap` lives in `llm` and
   is cleaned by a finalizer.
5. **One secrets owner per object.** The control plane writes MCP credentials to
   the backend; the operator writes gateway keys; ESO syncs backend secrets.
6. **The router verifies tokens locally.** The control plane mints a short-lived
   Ed25519 Scoped-Token v2; the router verifies it with a public key. No
   `TokenReview`, no `SubjectAccessReview`, no token Secret, no operator in the
   data path.
7. **Standard status.** `metav1.Condition` conditions with a redacted `message`,
   `observedGeneration`, and a derived `phase`. Events for milestones and
   failures. Structured logs and Prometheus metrics.
8. **Least-privilege RBAC.** Cluster-scoped only where the resource is
   cluster-scoped (`User`, `Namespace`); namespace-scoped Roles elsewhere.
9. **No single-replica assumption.** Optimistic concurrency and status replace
   the in-process `keyedMutex`; the control plane can scale.
10. **Observability is a contract.** `requestID` propagates to every child
    object, log, event, and condition; a bounded metric table and a `why`
    command make 3 AM triage possible.
11. **Compatibility is explicit.** The namespace model is frozen; CRDs are
    additive-only in `v1alpha1`; the version-skew matrix and rollback unit are
    documented.
12. **One developer-facing CLI.** `agent-farm` wraps the Kubernetes API and the
    control plane so developers do not have to learn both.

---

## 2. Topology

Namespaces are flat; the "team" and "user" grouping is a naming convention, not
nesting. Names are DNS-1123 labels derived from stable identifiers.

```
host cluster
├── templates/                 # SandboxTemplate (shared, read-only)
├── agent-sandbox-system/      # agent-sandbox controller, sandbox-router, operator,
                               # team ConfigMaps (teams, memberships)
├── llm/                       # agentgateway + gateway-key hash ConfigMaps
└── u-<hash>                   # Kennel, GatewayKey, UserCredentials Secret,
                               # SecretStore, ExternalSecret, credentials Secret,
                               # gateway-key Secret, presets ConfigMap,
                               # upstream Sandbox + pod, ResourceQuota,
                               # LimitRange, NetworkPolicy
```

The user namespace name is `u-<first 32 hex of sha256(subject)>`. The `User` CR
records the mapping in `status.namespace`; clients read it rather than
recomputing it. There is no team namespace: the user namespace is labeled with
its team(s) (`agentfarm.dev/team-<team>=true`), and team ConfigMaps live in
`agent-sandbox-system`. The `User` controller creates a RoleBinding in each user
namespace for each team's lead group, because RBAC cannot select by label.
`ResourceQuota` is namespace-scoped, so there is no aggregate team quota;
team-level budgets are a control-plane concern. The per-user quota key is
`count/kennels.control-plane.agentfarm.dev`; terminating `Kennel`s still count,
so delete-then-recreate waits for the finalizer.

The upstream `agent-sandbox` controller's watch scope is a Helm value
(`watchScope: cluster|namespace`). The operator reads presets from Postgres with
a read-only connection whose URL and credentials come from a Kubernetes Secret
in the operator's namespace.

---

## 3. CRDs

All CRDs are `control-plane.agentfarm.dev/v1alpha1`, with
`subresources.status`, printer columns, and CEL validation. Defaults use CRD
`default` markers (no mutating webhook).

| CRD | Scope | Namespace | Purpose |
| --- | --- | --- | --- |
| `Kennel` | namespaced | `u-<hash>` | A developer's sandbox; reconciles the upstream `Sandbox` and its secrets |
| `GatewayKey` | namespaced | `u-<hash>` | Per-sandbox agentgateway key lifecycle |
| `User` | cluster-scoped | — | Identity, team, and namespace lifecycle |

Dropped from the earlier draft: `Profile`, `Team`, `TeamMembership`, `Preset`,
`ApiKey`. `Profile` is replaced by `SandboxTemplate` directly (the `Kennel`
webhook validates the contract). Teams live in ConfigMaps, presets in Postgres,
and API keys in ConfigMaps, all managed by the control plane.

### 3.1 Kennel

```yaml
apiVersion: control-plane.agentfarm.dev/v1alpha1
kind: Kennel
metadata:
  name: sb-abc123def456
  namespace: u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d
spec:
  profile: terminal
  owner: okta:00u1abcdEFGHijklmn
  requestID: 7f3c9a1e2b4d6f80
  displayName: brave-falcon
  repoURL: https://github.com/fubotv/x.git
  gitRef: main
  credentials:
    backend: secretmanager          # secretmanager | openbao | vault
    secretRef: teams/eng/users/u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d/mcp   # backend path
    mcpServerNames: [github, linear]
  gatewayMCP:
    servers: [swe]
  presets:
    personaID: 3f2a...
    skillIDs: [7c1d...]
    guardrailIDs: []
  overrides:
    image: us-docker.pkg.dev/proj/agents/claude@sha256:...
    command: ["/bin/sh"]
    args: ["-c", "claude"]
    env: {IS_SANDBOX: "1"}
    ports: [8080]
    resources: {cpu: "4", memory: 8Gi}
    workspace: {size: 20Gi}
    shmSize: 1Gi
  operatingMode: Running          # Running | Suspended
  shutdownTime: "2026-12-17T00:00:00Z"
  failedPodPolicy: Recreate       # Retain | Recreate
status:
  observedGeneration: 3
  phase: Ready                    # Provisioning | Ready | Suspended | Failed
  conditions:
    - type: ProfileValid
      status: "True"
      reason: ContractSatisfied
      message: ""
      lastTransitionTime: "2026-12-14T00:00:00Z"
    - type: CredentialsSynced
      status: "True"
      reason: ExternalSecretReady
      lastTransitionTime: "2026-12-14T00:00:01Z"
    - type: GatewayKeyReady
      status: "True"
      reason: KeyIssued
      lastTransitionTime: "2026-12-14T00:00:02Z"
    - type: Ready
      status: "True"
      reason: SandboxReady
      lastTransitionTime: "2026-12-14T00:00:30Z"
  sandboxRef: {name: sb-abc123def456, uid: 0f1e...}
  credentialsSecretRef: mcp-user-u-9f2c
  gatewayKeyRef: agw-sbx-9a8b...
  presetsConfigMapRef: sb-abc123def456-presets
  expiresAt: "2026-12-17T00:00:00Z"
  apiURL: https://sandbox-router.tail1234.ts.net/sandbox/u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d/sb-abc123def456/7681/
```

**Spec fields**

| Field | Type | Required | Validation |
| --- | --- | --- | --- |
| `profile` | string | yes | DNS-1123 label; must reference a valid `SandboxTemplate` in `templates` |
| `owner` | string | yes | stable subject; the webhook enforces it matches the namespace's `User` |
| `requestID` | string | no | ≤128, `^[A-Za-z0-9._:-]+$`; tracing only (the name is the idempotency key) |
| `displayName` | string | no | 1–64, no double spaces |
| `repoURL` | string | no | `https://github.com/<owner>/<repo>[.git]` |
| `gitRef` | string | no | requires `repoURL` |
| `credentials.backend` | string | no | `secretmanager` / `openbao` / `vault` |
| `credentials.secretRef` | string | no | backend path; empty reuses stored |
| `credentials.mcpServerNames` | []string | no | ≤16 DNS labels |
| `gatewayMCP.servers` | []string | no | subset of configured roles + `default`/`memory` |
| `presets.*` | object | no | UUIDs; caps from config |
| `overrides.*` | object | no | image digest, command/args, env, ports, resources, workspace, shm |
| `operatingMode` | string | no | `Running` (default) / `Suspended` |
| `shutdownTime` | metav1.Time | no | the controller defaults it to `creationTimestamp + maxLifetime` |
| `failedPodPolicy` | string | no | `Recreate` (default) / `Retain` |

**CEL validation (examples):**

```yaml
x-kubernetes-validations:
  - rule: "self.gitRef == '' || self.repoURL != ''"
  - rule: "self.operatingMode in ['Running','Suspended']"
  - rule: "self.failedPodPolicy in ['Retain','Recreate']"
  - rule: "self.overrides.ports.all(p, p >= 1024 && p <= 65535)"
  - rule: "self.overrides.env.all(k, !k.startsWith('ANTHROPIC_') && !k.startsWith('OPENAI_') && !k.startsWith('FUBOTIC_'))"
```

The `owner` binding and profile validity are a validating webhook (§9).

The `Kennel` name is client-supplied and is the idempotency key: a retry with
the same name returns `AlreadyExists` and the client reads the existing
`Kennel`. `requestID` is a tracing label. The controller defaults `shutdownTime`
to `creationTimestamp + maxLifetime` when it is empty and deletes the `Kennel`
at that time (the owner reference deletes the upstream `Sandbox`).

### 3.2 SandboxTemplate (no Profile CRD)

`SandboxTemplate` is the source of truth for a profile. The `Kennel` validating
webhook checks the referenced `SandboxTemplate` against the contract
(`runtimeClassName`, `credentials-volume`, `clone-container`, `agent` container
with a port that does not mount the credentials volume, `workspace` claim).
`ListProfiles` lists the `SandboxTemplate`s in `templates` and returns the ones
that pass the contract, with their defaults. There is no `Profile` CRD and no
`ProfileReconciler`.

### 3.3 GatewayKey

```yaml
apiVersion: control-plane.agentfarm.dev/v1alpha1
kind: GatewayKey
metadata:
  name: agw-sbx-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d
  namespace: u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d
spec:
  owner: okta:00u1abcdEFGHijklmn
  sandboxRef: sb-abc123def456
  team: eng
  models: "gpu"
  profile: "default,swe"
status:
  observedGeneration: 1
  keyID: agw-sbx-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d
  secretRef: sb-abc123def456-gateway-key
  configMapRef: {namespace: llm, name: agw-sbx-9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d}
  conditions:
    - type: Ready
      status: "True"
      reason: KeyIssued
```

The controller generates `agw_sk_<random>`, writes it to a Kubernetes Secret in
the user namespace, writes the hash + metadata ConfigMap in `llm`, and reports
status. A finalizer deletes the Secret and the cross-namespace ConfigMap. No
external backend is used for gateway keys.

The design creates one hash ConfigMap per sandbox in `llm` (multiple per
namespace). If the object count becomes a problem, batch keys per team into one
ConfigMap; the trade-off is write contention and the 1 MiB object limit.

### 3.4 User

```yaml
apiVersion: control-plane.agentfarm.dev/v1alpha1
kind: User
metadata: {name: u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d}
spec:
  subject: okta:00u1abcdEFGHijklmn
  email: alex@example.com
  team: eng
  displayName: Alex Ninneman
status:
  observedGeneration: 1
  namespace: u-9f2c1a7b4e6d8c0a2b4d6f8e0a2c4e6d
  conditions:
    - type: NamespaceReady
      status: "True"
      reason: Created
    - type: Ready
      status: "True"
      reason: Onboarded
```

The control plane's onboarding API creates the `User` CR after authenticating
the caller with Okta. The controller creates the namespace, RoleBinding,
ResourceQuota, LimitRange, NetworkPolicy, and a namespace finalizer. Deleting the
`User` deletes the namespace; the finalizer honors a `force` annotation.

Namespace creation is eager on onboarding: the `Kennel` cannot exist before the
namespace, so lazy creation is impractical. The cost is one namespace per
onboarded user. Only an admin/operator may set
`agentfarm.dev/force-delete: "true"` on the `User`; the controller removes the
finalizer and emits an event listing what it skipped.

---

## 4. Secrets

### 4.1 MCP credentials

The control plane writes MCP credentials to the configured backend (Secret
Manager, OpenBao, or Vault). Two input modes:

- **Existing backend secret:** the user names an existing backend path; the
  operator creates an `ExternalSecret` to sync it.
- **User-entered credentials:** the CLI/UI writes the credentials to the backend
  with the user's backend credentials, then the operator creates the
  `ExternalSecret`.

Each user namespace has one `SecretStore` built from the `UserCredentials`
Secret (backend choice + credentials). The backend enforces per-user policies so
a user cannot read another user's path. The operator creates the
`ExternalSecret`; ESO syncs it into a Kubernetes Secret the pod mounts.

`UserCredentials` is a Secret, not a CR, so the credentials are not stored in
etcd as a custom resource.

**Naming.** The Okta subject is the identifier. The namespace is
`u-<first 32 hex sha256(subject)>`; the `UserCredentials` Secret and the
`SecretStore` are named `user-credentials` in that namespace; the backend path
is `teams/<team>/users/<hash>/mcp`; the per-`Kennel` `ExternalSecret` and synced
Secret are `<kennel>-mcp`.

**Idempotency and drift.** Backend paths are deterministic
(`teams/<team>/users/<hash>/mcp`); the control plane creates the secret if
absent and adds a version if present, and records a content hash on the
`ExternalSecret` annotation. The `Kennel` controller checks
`ExternalSecret.status.syncedResourceVersion`; a missing backend secret sets
`CredentialsSynced=False` with reason `SecretMissing`.

**Deletion.** The control plane deletes the backend secret on `DeleteSandbox`
(it has the user's backend credentials). A direct `Kennel` deletion leaves the
backend secret for the control-plane orphan sweeper, which is a documented gap.

**Backend URL trust.** The operator does not validate the backend URL in
`UserCredentials`; the user is trusted to point it at a legitimate backend. This
is a deliberate trade-off (no allowlist) and is documented as a risk.

### 4.2 Gateway keys

The operator generates gateway keys and writes them to Kubernetes Secrets in the
user namespace. The hash + metadata goes to a ConfigMap in `llm`. The user can
read the gateway-key Secret in their namespace; that is accepted for the sandbox
owner, and the key is per-sandbox.

---

## 5. Router and tokens

The control plane mints a short-lived Ed25519 Scoped-Token v2, exactly as
fubotic does today (`internal/token/mint.go`). The token is bound to the
sandbox's namespace, name, UID, port, method, and path (or sandbox-scoped for
browser sessions). The router verifies it locally with the matching public key;
there is no `TokenReview`, no `SubjectAccessReview`, no token Secret, and no
operator in the data path.

The control plane exposes a token-minting endpoint (and `CreateSandbox` /
`ResumeSandbox` still return a token for clients that use them). A client that
creates a `Kennel` directly calls the token endpoint after creation; the control
plane reads the `Kennel`, checks ownership, and mints the token. The browser
uses the `?token=` bootstrap on the router URL, which the router exchanges for a
session cookie; the token is short-lived and sandbox-scoped.

The router path is `/sandbox/<namespace>/<name>/<port>/`. `Kennel.status.apiURL`
is the base URL without a token; the token endpoint returns the browser URL with
the token.

---

## 6. Controllers

Every controller uses `controller-runtime` with `For`, `Owns`, and `Watches`,
sets owner references, reports conditions + `observedGeneration`, emits Events,
and exposes metrics. Reconciles are level-triggered and idempotent.

### 6.1 KennelReconciler

- **Watches:** `Kennel`; `Owns` upstream `Sandbox`, credentials `ExternalSecret`,
  presets `ConfigMap`, `GatewayKey`; `Watches` `SandboxTemplate`.
- **Reconcile:**
  1. If deleting, run the finalizer: delete the gateway-key Secret and hash
     ConfigMap (via `GatewayKey`), the presets ConfigMap, and the upstream
     `Sandbox`. Owner references handle the rest.
  2. Default `shutdownTime` to `creationTimestamp + maxLifetime` if empty; if
     `now >= shutdownTime`, delete the `Kennel` (the owner reference deletes the
     upstream `Sandbox`).
  3. Resolve the `SandboxTemplate`; if invalid, set `ProfileValid=False` and
     `phase=Failed`.
  4. Ensure the credentials `ExternalSecret` (`<kennel>-mcp`) from
     `spec.credentials`, referencing the per-user `SecretStore`; requeue until
     `SecretSynced`.
  5. Ensure the `GatewayKey` CR; requeue until `Ready`.
  6. Resolve the presets bundle from the read-only Postgres store and write the
     presets `ConfigMap`.
  7. Build the upstream `Sandbox` from the `SandboxTemplate` + overrides; create
     or update it (owner ref); set `operatingMode`, `shutdownTime`,
     `failedPodPolicy`, labels, annotations.
  8. Observe the upstream `Sandbox` conditions; map to `phase`; update status.
  9. `RequeueAfter` for TTL and pending dependencies.
- **Drift correction:** re-derive the upstream spec from the CR + template each
  reconcile; update only when different.
- **Dependency failure:** set the relevant condition `False` with a redacted
  message; requeue with backoff; never create the upstream Sandbox before the
  key Secret exists.
- **Finalizer order:** delete the `GatewayKey` and wait for its finalizer (Secret
  + `llm` ConfigMap); delete the presets ConfigMap and the `<kennel>-mcp`
  `ExternalSecret`; delete the upstream `Sandbox`. Bounded 5-minute timeout; on
  timeout, log, emit an event, and remove the finalizer, leaving the orphan for
  the sweeper. The backend secret is the control plane's job or the sweeper's;
  the finalizer never blocks on it.

### 6.2 GatewayKeyReconciler

- **Watches:** `GatewayKey`; `Owns` the gateway-key `Secret`; watches the `llm`
  `ConfigMap` by label.
- **Reconcile:** generate the key, write the Secret, write the hash ConfigMap,
  update status. Finalizer deletes both.

### 6.3 UserReconciler

- **Watches:** `User`; `Owns` `Namespace`, `RoleBinding`, `ResourceQuota`,
  `LimitRange`, `NetworkPolicy`.
- **Reconcile:** create the namespace and its RBAC/quota/policy; create the
  `SecretStore` (`user-credentials`) from the `UserCredentials` Secret; add the
  namespace finalizer; update `status.namespace` and conditions. On `User`
  deletion, delete the namespace; the finalizer honors `force`.
- **Orphan sweep:** a required control-plane sweeper deletes backend secrets
  whose `Kennel` is gone; the `GatewayKey` and `Kennel` finalizers handle
  Kubernetes objects.
- **`force`:** only an admin/operator can set
  `agentfarm.dev/force-delete: "true"`; the controller removes the finalizer and
  emits an event listing what it skipped.
- **Team changes:** an admin-only control-plane UI updates team membership; the
  `User` controller reconciles the namespace labels, the team-lead RoleBindings,
  and `GatewayKey.spec.team` for the namespace's keys.
- **Finalizer order:** delete the namespace; the namespace finalizer deletes the
  `Kennel`s (their finalizers run) and the `SecretStore`/`UserCredentials` Secret
  (GC); wait for the namespace to be gone, then remove the `User` finalizer.
  `force` bypasses the namespace and `Kennel` finalizers and logs what it
  skipped.

### 6.4 Observability contract

- `requestID` is copied to every child object (label/annotation), log line,
  event, and condition message; the control plane and operator emit OTel spans
  linked by `requestID`.
- Metrics (bounded labels): `kennel_reconcile_total{result,reason}`,
  `kennel_dependency_stuck_seconds{dependency}`, `kennel_phase{phase}`,
  `gatewaykey_reconcile_total{result}`, `user_reconcile_total{result}`,
  `namespace_terminating_seconds`, `router_token_mint_total{result}`,
  `router_auth_decisions_total{outcome}`, plus controller-runtime workqueue
  metrics.
- Conditions carry a redacted `message`, a `reason` from a cause taxonomy
  (`ESODown`, `BackendAuthExpired`, `SecretMissing`, `QuotaExceeded`,
  `TokenMintFailed`, `TemplateInvalid`), and `lastTransitionTime`;
  `retryCount`/`lastAttemptTime` are annotations.
- `agent-farm why <kennel>` walks the dependency chain and names the blocking
  dependency.
- Router denials are a structured log + metric with cause and subject.
- `User` conditions: `NamespaceReady`, `NamespaceTerminating` (listing blocking
  finalizers/Kennels), `Ready`; an event on every `force` use.
- Quota denial: the control plane pre-checks and emits an event.

### 6.5 UX

- `agent-farm` CLI: `login` (onboarding), `create`, `list`, `connect`, `why`,
  `doctor`. It uses the Kubernetes API for CRUD and the control plane for
  tokens/onboarding.
- `agent-farm login` calls the onboarding API, which creates the `User` CR; the
  CLI polls `User.status` until `Ready`.
- The CLI collapses conditions into one actionable message; webhook denials
  carry the failing `SandboxTemplate` field and quota counts.
- Destructive ops: `--dry-run`, confirmation, grace period; `force` logs what it
  orphans.

---

## 7. Control plane changes

The control plane keeps its API surface but delegates declarative state to CRs:

| Operation | New |
| --- | --- |
| Onboarding | authenticates with Okta, creates the `User` CR |
| Token minting | `MintToken` RPC mints a Scoped-Token v2 for a `Kennel`; `CreateSandbox`/`ResumeSandbox` still return tokens |
| `CreateSandbox` | validates, writes credentials to the backend, creates the `Kennel` CR (required client-supplied `name`), returns name/phase/URLs/token |
| `GetSandbox` / `ListSandboxes` | reads `Kennel` CRs |
| `SuspendSandbox` / `ResumeSandbox` | patches `Kennel.spec.operatingMode` |
| `DeleteSandbox` | deletes the `Kennel` CR + conversations |
| `ListProfiles` | lists `SandboxTemplate`s and returns the valid ones |
| `CreateApiKey` / `ListApiKeys` / `DeleteApiKey` | ConfigMaps (unchanged) |
| `ConversationService` | Postgres (unchanged) |
| `PresetService` | Postgres (unchanged); the operator resolves bundles read-only |
| `TeamService` | ConfigMaps (unchanged); an admin-only UI updates membership |
| `FeedbackService` | GCS + GitHub (unchanged) |
| `SendAgentMessage` / `/v1` | unchanged; reads `Kennel` status |
| A2A gateway | reads `Kennel` CRs |
| Memory/skills proxies | unchanged |
| Telemetry readout | unchanged |

The control plane no longer needs write access to upstream `Sandbox`,
`ExternalSecret`, or gateway-key ConfigMaps.

---

## 8. RBAC

### 8.1 Operator

| Controller | Resources | Verbs |
| --- | --- | --- |
| Kennel | `kennels` (+status, finalizers) | get,list,watch,create,update,patch,delete |
| Kennel | `sandboxes`, `externalsecrets`, `configmaps`, `secrets` | get,list,watch,create,update,patch,delete |
| Kennel | `gatewaykeys`, `sandboxtemplates` | get,list,watch |
| GatewayKey | `gatewaykeys` (+status, finalizers), `secrets`, `configmaps` | get,list,watch,create,update,patch,delete |
| User | `users` (+status, finalizers), `namespaces`, `rolebindings`, `resourcequotas`, `limitranges`, `networkpolicies` | get,list,watch,create,update,patch,delete |
| All | `events` | create,patch |
| All | `leases` (operator ns) | get,create,update |

### 8.2 Control plane

| Resources | Verbs |
| --- | --- |
| `users` | create,get,list,watch |
| `kennels` | get,list,watch,create,update,patch,delete |
| `sandboxtemplates` | get,list,watch |
| `secrets`, `configmaps` (user namespaces) | get,list,watch,create,update,patch,delete |
| `events` | create,patch |

The control plane holds the Ed25519 signing key; the router holds the matching
public key. No `TokenReview` or `SubjectAccessReview` RBAC is needed.

---

## 9. Webhooks

CEL handles field-level validation. Webhooks are used only where CEL cannot
reach:

1. **`Kennel` validating webhook** (create/update): the referenced
   `SandboxTemplate` exists and satisfies the contract; `owner` matches the
   namespace's `User` subject; `gatewayMCP.servers` are within the configured
   roles; `overrides.image` is in the operator's `AllowedImagePrefixes` (an
   empty list disables the check) and digest-pinned; `overrides` resource bounds
   are within the configured limits.

The webhook reads its config from a ConfigMap `kennel-operator-config` in the
operator's namespace (mounted into the webhook server, watched for changes); the
DB URL stays in a separate Secret. Settings: `failurePolicy: Fail` (the image
allowlist and owner binding are security checks; an outage blocks creates and
that impact is documented), `timeoutSeconds: 10`, `sideEffects: None`,
`admissionReviewVersions: [v1]`, `matchPolicy: Equivalent`, rules `CREATE` and
`UPDATE` on `kennels`.

No mutating webhooks; defaults are CRD `default` markers. Conversion webhooks
are added only when a second version is introduced.

---

## 10. Upgrade path

- **Versioning:** start at `v1alpha1`; add `v1beta1` with a conversion webhook
  when the schema stabilizes. Keep `v1alpha1` served until all CRs are migrated.
- **Additive-only in `v1alpha1`:** no required-field additions; status enums are
  append-only.
- **CRD changes:** additive fields are safe; removals require a conversion or a
  new version. Status fields are never required.
- **Version-skew matrix:** control plane, operator, and CRDs are versioned
  independently; the control plane tolerates an older operator and vice versa
  for additive changes. The router's public key must match the control plane's
  signing key (rotation via `kid`).
- **Conversion webhook:** add at `v1beta1`, before the first external client
  ships.
- **Rollback unit:** operator + control plane + router revert together; CRD
  storage-version downgrade is unsupported. Revert images and keep the CRs; do
  not delete CRs (deleting runs finalizers that tear down sandboxes and
  secrets).
- **Proto:** keep `token`/`token_expires_at`/`browser_url`; add a `MintToken` RPC
  for direct-to-Kubernetes clients; `Kennel.status.apiURL` is token-free; the
  browser keeps `?token=`.

---

## 11. Greenfield: no data migration

This is a separate implementation modeled on fubotic's behavior. It does not
import fubotic's data, adopt its existing `Sandbox` objects, or preserve its
legacy per-user keys. State starts empty. There is no migration Job and no
adoption controller.

---

## 12. Testing

- **Unit tests:** port `internal/sandbox/build_test.go`, `policy`,
  `displayname`, `identity`, `token`, `gatewaykey`, `secrets`, `apikey`,
  `conversation`, `preset`, `keysweep`, `a2a`, `feedback`, `okta`, `team`,
  `sandboxtelemetry`, `compat`, `iap` where the logic moves into the operator.
- **envtest per controller:** create, update, delete, drift correction,
  dependency failure (invalid template, ExternalSecret not synced, GatewayKey not
  ready), and repeated reconciles causing no changes (assert no writes).
- **kind e2e:** deploy the operator + CRDs + a stub upstream `Sandbox`
  controller, create a `Kennel`, verify the upstream `Sandbox`, credentials
  ExternalSecret, gateway-key Secret + hash ConfigMap, presets ConfigMap,
  suspend/resume/delete, and TTL.
- **Parity checklist:** every item in `ANALYSIS.md` marked verified, not
  verified, or intentionally changed.

---

## 13. Parity checklist (preview)

| ANALYSIS.md item | Status target |
| --- | --- |
| CreateSandbox 7 steps | Verified (control plane + controller) |
| Idempotent create | Verified (`requestID` + name) |
| Sandbox cap | Verified (`ResourceQuota` on `count/kennels`) |
| Template contract | Verified (`SandboxTemplate` + webhook) |
| Overrides + bounds | Verified (CEL + controller) |
| Credentials write/sync | Verified (control plane + controller) |
| Gateway key issue/revoke | Verified (`GatewayKey` controller) |
| Router tokens | Verified (Ed25519 Scoped-Token v2, local verification) |
| API keys | Verified (ConfigMaps) |
| Agent chat / compat | Verified (control plane) |
| Conversations | Verified (Postgres) |
| Presets | Verified (Postgres + bundle ConfigMap) |
| Feedback | Verified (control plane) |
| Teams / Okta | Verified (ConfigMaps + control plane) |
| Memory / skills | Verified (control plane) |
| Telemetry readout | Verified (control plane) |
| A2A gateway | Verified (control plane) |
| Key sweeps | Verified (finalizers + optional CronJob) |
| Auth | Verified (Okta OIDC) |
| Single-replica assumption | Intentionally changed (removed) |
| Blocking waits | Intentionally changed (watches) |
| In-memory state | Intentionally unchanged (documented) |
| Per-user/proxy keys | Verified (control plane ConfigMaps) |

---

## 14. Resolved decisions

1. **Two components:** control plane (API) and `kennel-operator` (reconcilers).
2. **CRDs:** `Kennel`, `GatewayKey`, `User`. `Profile` is replaced by
   `SandboxTemplate` directly. Teams → ConfigMaps, presets → Postgres, API keys
   → ConfigMaps.
3. **Identity:** Okta OIDC to Kubernetes RBAC; clients talk directly to the
   Kubernetes API.
4. **Isolation:** flat per-user namespaces (`u-<hash>`) labeled with their
   team(s); no team namespace; team ConfigMaps in `agent-sandbox-system`.
5. **Cap:** `ResourceQuota` on `count/kennels`, not a webhook.
6. **Router:** control-plane-minted Ed25519 Scoped-Token v2, verified locally by
   the router; no `TokenRequest`, `TokenReview`, `SubjectAccessReview`, or token
   Secret.
7. **Credentials:** per-user `SecretStore` + `ExternalSecret`; backend per-user
   policies; `UserCredentials` is a Secret.
8. **Gateway keys:** operator-generated Kubernetes Secrets in the user
   namespace; hash ConfigMap in `llm`.
9. **Onboarding:** control plane API creates a cluster-scoped `User` CR; the
   operator creates the namespace, RBAC, quota, policy, and finalizer; deleting
   the `User` deletes the namespace; the finalizer honors `force`.
10. **Control plane scope:** onboarding, token minting, conversations, A2A,
    feedback, memory/skills proxies, telemetry readout.
11. **Greenfield:** no data migration from fubotic.
12. **Observability:** `requestID` propagation, a bounded metric table, condition
    messages with a cause taxonomy, `agent-farm why`, and router denial audit.
13. **Compatibility:** frozen `u-<hash>` namespace model, additive-only
    `v1alpha1`, version-skew matrix, rollback unit, conversion webhook at
    `v1beta1`, `MintToken` RPC.
14. **UX:** `agent-farm` CLI wrapping both APIs, collapsed onboarding, actionable
    errors, safe destructive operations.
15. **Secrets broker:** deterministic backend paths, conditional create/add,
    content-hash drift detection, control-plane deletion on `DeleteSandbox`,
    control-plane orphan sweeper.
16. **Namespace lifecycle:** eager creation on onboarding, required orphan
    sweeper, admin-only `force`, destructive deletion with confirmation and
    grace period.
17. **TTL:** the controller defaults `shutdownTime` and deletes the `Kennel` at
    that time (the owner reference deletes the `Sandbox`).
18. **Idempotency:** the client supplies the `Kennel` name (required); the name
    is the idempotency key; `requestID` is a tracing label.
19. **Presets:** the operator has read-only Postgres access and resolves the
    bundle itself.
20. **Backend URL trust:** the operator does not validate the `UserCredentials`
    backend URL; users are trusted.
21. **Team changes:** an admin-only control-plane UI updates membership; the
    `User` controller reconciles labels, RoleBindings, and `GatewayKey.spec.team`.
22. **Quota key:** `count/kennels.control-plane.agentfarm.dev`.
23. **Override validation:** the `Kennel` webhook checks `overrides.image`
    against the operator's `AllowedImagePrefixes` (empty disables) and the
    resource bounds against the configured limits.
24. **Gateway-key ConfigMaps:** one per sandbox in `llm` (multiple per
    namespace); batch per team if the count becomes a problem.
25. **API:** add a `MintToken` RPC and a `name` field to `CreateSandboxRequest`.
26. **Watch scope:** the `agent-sandbox` controller's scope is a Helm value
    (`watchScope: cluster|namespace`).
27. **Operator DB access:** a read-only Postgres connection from a Kubernetes
    Secret.
