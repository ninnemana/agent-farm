# Agent Farm Operator (Kennel)

* **Author:** Alex Ninneman
* **Date:** 2026-12-15

## Overview

Agent Farm is a greenfield Kubernetes operator modeled on the fubotic control
plane. It turns a developer's coding-agent sandbox into a declarative custom
resource (`Kennel`) that the cluster reconciles, so the deployed state is
auditable and visible in Kubernetes. Clients (UI, CLI, AI skill) talk directly
to the Kubernetes API with Okta OIDC identity, scoped by per-user namespaces
under per-team namespaces. A separate control plane remains for the
request-serving features that are not declarative: onboarding, conversations,
A2A, feedback, memory/skills proxies, and telemetry readout.

The value proposition is declarative sandbox state plus a single place for the
lifecycle logic, so the client layer can be any of UI, API, CLI, or AI skill.
The first Goldfish review found that the earlier draft only partly delivered
that: the control plane stayed on the critical path for onboarding and the
non-Kennel features, and the documents disagreed on the topology. The author
resolved this by reconciling the documents to one topology, narrowing the CRD
set to `Kennel`, `GatewayKey`, and `User`, and switching the router
to operator-minted `TokenRequest` tokens.

## Analysis

### The core contradiction: two authorization systems pretending to be one

Clients authenticate to Kubernetes with Okta OIDC and are authorized by RBAC.
The control plane keeps its own auth and role logic for onboarding, teams,
conversations, A2A, and feedback. A user's effective permission is the union of
two models, and nothing can answer "what can this user do?" Direct-to-Kubernetes
covers only CRUD on `Kennel`; every other operation still passes a gatekeeper.
The seam is "things that happen to be CRDs," not a security boundary. The
inventive recommendation is one authorization decision point: control-plane
endpoints call `SubjectAccessReview` with the caller's token and drop their own
role logic. One binary with two roles is fine; the contradiction is two authz
models, not two processes.

### The design is not actually decided

`DESIGN.md` still describes a shared workloads namespace, no `User` CRD, a
webhook sandbox cap, and control-plane token minting. The hypothesis uses
per-user namespaces, a `User` CRD, quota-based caps, and router
`TokenReview`/`SubjectAccessReview`. `docs/host-namespaces.md` says it is "not a
decision" and lists unresolved questions. Building now means building against
two incompatible topologies. This is the first thing to fix: pick one topology
and rewrite the affected sections of `DESIGN.md`.

### The split does not remove the gatekeeper; it adds a second API

The operator owns sandbox lifecycle and keys. Conversations, A2A, feedback,
memory/skills, telemetry, agent chat, `/v1` compat, and auth all stay in the
control plane. That is not a control-plane/data-plane split; it is the existing
monolith plus a second deployable, second RBAC surface, second upgrade path,
webhooks, and leader election. The stated wins (scale past one replica, no
blocking waits, no `keyedMutex`) are three bugs fixable inside the current
binary. The operator pattern only pays off if declarative GitOps and
multi-tenant Kubernetes control are actual requirements.

### CRD overuse: controllers that own nothing

`Profile`, `Team`, `TeamMembership`, and `Preset` are status-only: they validate
and write conditions. That is admission control, not reconciliation. CEL plus
one validating webhook already does it. Four CRDs, four controllers, four RBAC
blocks, and four envtest suites exist to run validation the API server can do.
`ApiKey` usage in status is a hot-path etcd write on every API call. `Kennel`
duplicates upstream `Sandbox` fields (`overrides`, `operatingMode`,
`shutdownTime`, `failedPodPolicy`) and must track a moving upstream schema.
Recommendation: keep CRDs for `Kennel`, `Profile`, and `GatewayKey`; move
`Team`, `TeamMembership`, `Preset`, and `ApiKey` back to Postgres or plain
ConfigMaps unless GitOps requires them; stop duplicating upstream fields.

### Router `TokenReview` + `SubjectAccessReview` is a hot-path load and a security regression

Per-request `TokenReview` and `SubjectAccessReview` make API-server QPS scale
with request rate, not users. `TokenReview` is not cached server-side; each miss
validates the Okta JWT and each SAR is an authorization round-trip. Cache entries
scale with active sandboxes times users, and revocation (Kennel delete, team
removal) lags until TTL expiry. Worse, dropping token minting means the user's
long-lived Kubernetes bearer token is what the internet-facing router accepts; a
leaked kubeconfig now grants API and sandbox access. Today's short-lived scoped
token is safer. The router change is also not reflected in `DESIGN.md`, which
still says token minting is "unchanged (control plane)." Recommendation: use
`TokenRequest` (audience-scoped, short TTL) for the router, check SAR on a
dedicated `kennels/connect` verb (so "read the CR" is not "use the sandbox"),
cache with a short TTL and explicit invalidation, and do one check per
connection.

### Per-user namespaces and per-user `SecretStore`s are expensive and create an exfiltration path

Each user costs a namespace, RoleBinding, ResourceQuota, LimitRange,
NetworkPolicy, SecretStore, and per-Kennel ExternalSecrets, Secrets, and
ConfigMaps: roughly ten objects per user and fifteen per sandbox, each generating
watch events to the operator, agent-sandbox controller, ESO, and quota
controller. The operator's cluster-wide cache grows with the user count, and a
cold start relists everything. A per-user `SecretStore` means N backend
identities; if the user can write Secrets and `SecretStore` objects in their
namespace, they choose the backend URL and the auth the `ExternalSecret` uses,
which is SSRF from the operator's network position. Recommendation: one store
per team or backend with least-privilege identity; keep backend credentials
operator-only; create namespaces lazily; make deletion non-destructive.

### Secrets ownership is split across three writers

The control plane writes credentials to the backend, the operator writes and
deletes gateway keys, and ESO syncs Secrets. There is no transaction or single
owner. The write-only `SecretsBackend` cannot verify idempotency or detect
drift, despite the design saying "keep an existing key and refresh metadata."
Backend selection is duplicated in `GatewayKey.spec` and control-plane config,
so the two components can disagree. Recommendation: one credential broker,
deterministic names for idempotency, and either a read/verify path or
conditional create; do not duplicate backend configuration.

### The raw gateway key is readable by the user

RBAC grants `secrets get` in `users/<user>`, and the gateway key Secret lives
there. A user can lift the key and spend outside the sandbox, defeating
per-sandbox limits. The hash ConfigMap in `llm` does not prevent this.
Recommendation: keep the key in a namespace the user cannot read, or use a
mechanism that does not hand the raw key to the user.

### Observability is asserted, not specified

There is no rule that `requestID` is copied to child objects, logs, events, or
condition messages, and no trace-context propagation across the API-server
boundary. No metric names, labels, cardinality rules, SLOs, or alerts are
defined. Conditions carry no diagnostic payload: `CredentialsSynced=False` with
reason `ExternalSecretReady` does not distinguish ESO being down, backend auth
expiry, or a missing secret. The `User` CRD has no spec, status, conditions, or
events, yet namespace `Terminating` and stuck finalizers are the hardest 3 AM
cases. Router authorization is a blind spot: a broken OIDC issuer, an
unreachable API server, and a missing RoleBinding all surface as the same 403.
Recommendation: propagate `requestID` everywhere, publish a metric table with
bounded labels, enrich conditions with a redacted message and retry count, add a
"why not ready" command, and define router cache TTL/invalidation and denial
audit.

### Compatibility and versioning are harder, not easier, in greenfield

The expensive surface is not fubotic's data; it is the CRD schema, the namespace
layout, and the router auth mode, all consumed by clients that talk directly to
the API. `apiVersion` versioning cannot migrate a resource's namespace. Every
client pins `v1alpha1` and a namespace, and neither can be converted.
`browserURL`/`apiURL` bake `?token=<scoped-token>` into status; under
`TokenReview` there is no minted token to embed. `CreateSandbox` returns a token
today, and the design claims to keep the API surface without addressing it.
Rollback as written deletes CRs, which runs finalizers that delete secrets,
keys, ExternalSecrets, and the upstream Sandbox: that is teardown, not rollback.
Recommendation: freeze the namespace model, remove `?token=`, define a
two-component version-skew matrix, preserve CRs on rollback, and add a
conversion webhook before the first external client ships.

### UX: two APIs, a long async onboarding chain, and worse errors

Direct-to-Kubernetes does not replace the control plane; it adds a second
surface. Onboarding is six hops across two components, three controllers, and
ESO (control plane → `User` CR → namespace/RoleBinding/quota/NetworkPolicy →
`UserCredentials` Secret → `SecretStore` → `ExternalSecret` → `Kennel`), with no
"wait until ready" primitive and a hidden ordering rule (the `Kennel` is
namespaced, so it cannot exist before the namespace). Error quality regresses:
`INVALID_ARGUMENT` with field violations and `RESOURCE_EXHAUSTED` become generic
admission denials. The per-user `SecretStore` assumes backend access most
developers do not have. Spec inconsistencies will confuse implementers:
`users/<user>` is not a valid namespace name (`/` is illegal), the `owner`
regex is Google-shaped while the identity provider is Okta, `GatewayKey`'s
namespace differs between documents, and token minting is declared solved but
unresolved. Recommendation: pick one developer-facing API (or ship a `kubectl`
plugin and an `agent-farm doctor`), collapse onboarding into one call that
blocks until ready or returns a phase, drop the per-user `SecretStore`, fix the
spec, and make destructive operations safe.

### Resolutions after the first review

The author resolved the three highest-impact findings:

1. **One topology.** `DESIGN.md` is rewritten to the per-user-namespace model:
   `users/<user>` under `teams/<team>`, a cluster-scoped `User` CRD, a
   `ResourceQuota` cap, and operator-minted `TokenRequest` tokens. The earlier
   shared-namespace draft and the "not a decision" framing in
   `docs/host-namespaces.md` are superseded.
2. **Narrowed CRD set.** Keep `Kennel`, `GatewayKey`, and `User`. Drop
   `Profile` (use `SandboxTemplate` directly), `Team`, `TeamMembership`,
   `Preset`, and `ApiKey`: teams move to ConfigMaps, presets to Postgres, and
   API keys to ConfigMaps, all managed by the control plane.
3. **Router Ed25519 mint.** The control plane mints a short-lived Ed25519
   Scoped-Token v2 bound to namespace/name/UID/port/method/path; the router
   verifies it locally with a public key. No `TokenRequest`, `TokenReview`,
   `SubjectAccessReview`, token Secret, or operator in the data path. A client
   that creates a `Kennel` directly calls the control plane's token endpoint
   after creation; the browser uses the `?token=` bootstrap.

### Second review: the TokenRequest model is a regression

The focused second round found that the three changes fixed the topology and the
CRD count but introduced a worse auth model and left several spec errors:

1. **`TokenRequest` is coarser and more fragile than the source.** fubotic mints
   an Ed25519 token in-process, verified locally by the router, bound to
   namespace/name/UID/port/method/path, with no stored secret and no operator in
   the data path. The new model adds a `TokenRequest` call, a stored Secret, a
   refresh loop, a client Secret read, and router `TokenReview` +
   `SubjectAccessReview` + cache. It drops UID and per-route scope, stores a
   bearer token at rest, and breaks when the operator is down (tokens expire).
2. **The SAR authorizes the service account, not the user.** `TokenReview`
   returns `system:serviceaccount:...`; the SAR asks whether that service
   account may `connect` to the Kennel, a binding the operator itself created.
   The check cannot fail for a legitimate holder, so it is a consistency check,
   not an authorization decision. The only real gate is who can read the Secret.
3. **The browser cannot read a Secret.** A browser cannot set an `Authorization`
   header on navigation, so the UI must fetch the token from the control plane,
   reintroducing the gatekeeper. Removing `?token=` breaks "open in browser"
   with no described replacement.
4. **`users/<user>` is not a valid namespace name.** Namespaces are flat and `/`
   is illegal; every example YAML is rejected by the API server. The design also
   uses two encodings of one user (`u-<32 hex>` vs `u-9f2c`). Team quota cannot
   aggregate across per-user namespaces because `ResourceQuota` is
   namespace-scoped.
5. **`Profile` was ceremony; `User` is kept.** `Profile` is dropped in favor of
   `SandboxTemplate` directly (the `Kennel` webhook validates the contract).
   `User` remains for the namespace lifecycle.
6. **Secrets are still wrong.** A per-user `SecretStore` with user-supplied
   credentials lets the user choose the backend URL and identity (SSRF), and the
   gateway key is readable by its owner, defeating the per-sandbox limit.
7. **Cost shifted, not reduced.** `TokenRequest` + Secret write + refresh per
   sandbox is O(sandboxes) API calls and etcd objects; onboarding eagerly creates
   ~10 objects per user; per-user `SecretStore`s mean N backend identities and
   hit GCP key/service-account caps.
8. **Compatibility is under-specified.** The proto still has `token`,
   `token_expires_at`, and `browser_url`; dropping them is a break. The
   router-token Secret schema, client re-read rule, and rollback unit are
   undefined. The audience coupling prevents operator/router version skew.
9. **Observability is still a principle.** No metric table, no correlation-ID
   propagation, conditions carry no message, router denials are unattributable,
   and the `User`/namespace lifecycle has no diagnostic conditions.

**Resolution:** the author reverted the router to the Ed25519 mint. The
`TokenRequest`/`TokenReview`/`SubjectAccessReview` model is dropped. The
namespace naming is fixed to flat `u-<hash>`. `Profile` is dropped in favor of
`SandboxTemplate` directly; `User` is kept. There is no team namespace; user
namespaces are labeled with their teams, and team ConfigMaps live in
`agent-sandbox-system`.

### Ideal Final Result

The contradiction to eliminate is not "namespaces vs shared" or "operator vs
monolith"; it is "two identity systems pretending to be one." Per-user
namespaces are the proven transform for list isolation, so keep them, but make
creation automatic and deletion non-destructive. Collapse authorization to one
decision point (control-plane endpoints call `SubjectAccessReview` with the
caller's token). Use `TokenRequest` for the router instead of the kubeconfig
token. Keep backend credentials operator-only. Move `ApiKey` usage out of
status. Make the key sweeper a required controller, not optional. Define
Okta-to-`TeamMembership` sync ownership and fail-closed revocation. Pick one
status writer per object.

## Goals vs. Non-Goals

* **In-Scope Goals:**
  * Declarative sandbox lifecycle as a `Kennel` CRD, reconciled cluster-wide.
  * Clients (UI, CLI, AI skill) can create and manage `Kennel`s directly via the
    Kubernetes API with Okta OIDC identity.
  * Per-user namespaces under per-team namespaces for read isolation.
  * MCP credentials through a per-user `SecretStore` + `ExternalSecret`, with
    backend per-user policies.
  * Gateway keys as operator-generated Kubernetes Secrets.
  * A control plane for onboarding, conversations, A2A, feedback, memory/skills
    proxies, and telemetry readout.
  * Greenfield: no data migration from fubotic.

* **Out-of-Scope Non-Goals:**
  * Migrating fubotic's data, adopting its objects, or preserving its legacy
    per-user keys.
  * Replacing the upstream `agents.x-k8s.io/Sandbox` controller or the
    `sandbox-router` (the router change is a dependency, not this project).
  * A VirtualCluster per team.
  * Request traffic through a reconcile loop.
  * A control plane that owns `Kennel` CRUD.

## Alternatives Weighed

* **VirtualCluster per team:** rejected by the author because the actual sandbox
  pods, the `Sandbox` controller, the router, and the `SandboxTemplate`s live in
  the host cluster; a vcluster isolates API objects, not the workload, and adds
  cross-cluster reconciliation and a per-team control plane.
* **Shared workloads namespace with label-based RBAC:** rejected because
  Kubernetes RBAC cannot filter by label; any user with `list` sees every
  `Kennel`.
* **Admission policy for read scoping:** rejected because admission control only
  intercepts writes; it cannot stop `get`/`list`/`watch`.
* **Shared team `SecretStore`:** rejected because a shared store has team-wide
  read credentials and cannot enforce per-user read isolation; per-user policies
  on write credentials do not constrain the store's reads.
* **UID-bound router authorization:** rejected because it requires token
  minting, which contradicts `TokenReview`; per-user namespaces remove the
  name-reuse risk that motivated UID binding.
* **Manual Kubernetes Secret for MCP creds:** superseded by the backend-based
  flow (existing backend secret, or user-entered via CLI/UI).
* **One-shot Job / adoption controller for migration:** rejected because this is
  greenfield; there is no fubotic data to migrate.
* **`ControlPlane` CRD:** rejected in favor of two separate components.
* **`AgentSandbox` as the CRD name:** rejected in favor of `Kennel`.
* **IAP authentication:** rejected in favor of Okta OIDC.
* **Scoped-Token v2 minting:** rejected in favor of router `TokenReview` +
  `SubjectAccessReview`.
* **`TokenReview` on the user's long-lived kubeconfig token:** rejected in favor
  of the Ed25519 mint.
* **`TokenRequest` + `TokenReview` + `SubjectAccessReview`:** rejected after the
  second review because it authorizes the service account rather than the user,
  stores a bearer token at rest, adds API-server round-trips, and breaks when
  the operator is down. The source's Ed25519 mint is short-lived, route-scoped,
  UID-bound, and verified locally.
* **Status-only CRDs (`Profile`, `Team`, `TeamMembership`, `Preset`, `ApiKey`):**
  rejected because they validate rather than reconcile; `Profile` is replaced by
  `SandboxTemplate` directly, teams and API keys move to ConfigMaps, presets to
  Postgres.

## Key Decisions & Staging for Next Steps

Resolved during ideation:

1. **Two components:** control plane (API layer) and `kennel-operator`
   (reconcilers).
2. **Core CRD:** `Kennel`; the upstream `Sandbox` reuses the name.
3. **CRD set:** `Kennel`, `GatewayKey`, `User`. `Profile` is replaced by
   `SandboxTemplate` directly. Teams → ConfigMaps, presets → Postgres, API keys
   → ConfigMaps.
4. **Identity:** Okta OIDC to Kubernetes RBAC; clients talk directly to the
   Kubernetes API.
5. **Isolation:** flat per-user namespaces (`u-<hash>`) labeled with their
   team(s); no team namespace; team ConfigMaps in `agent-sandbox-system`.
6. **Cap:** `ResourceQuota` on `count/kennels`, not a webhook.
7. **Router:** control-plane-minted Ed25519 Scoped-Token v2, verified locally by
   the router; no `TokenRequest`, `TokenReview`, `SubjectAccessReview`, or token
   Secret.
8. **Credentials:** per-user `SecretStore` + `ExternalSecret`; backend per-user
   policies; `UserCredentials` is a Secret.
9. **Gateway keys:** operator-generated Kubernetes Secrets in the user
   namespace; hash ConfigMap in `llm`.
10. **Onboarding:** control plane API creates a cluster-scoped `User` CR; the
    operator creates the namespace, RBAC, quota, policy, and finalizer; deleting
    the `User` deletes the namespace; the finalizer honors `force`.
11. **Control plane scope:** onboarding, conversations, A2A, feedback,
    memory/skills proxies, telemetry readout.
12. **Greenfield:** no data migration from fubotic.

Resolutions for the remaining open questions:

1. **Observability.** `requestID` propagates to every child object, log, event,
   and condition; a bounded metric table (`kennel_reconcile_total`,
   `kennel_dependency_stuck_seconds`, `kennel_phase`, `gatewaykey_reconcile_total`,
   `user_reconcile_total`, `namespace_terminating_seconds`,
   `router_token_mint_total`, `router_auth_decisions_total`) and
   `agent-farm why <kennel>` make 3 AM triage possible. Conditions carry a
   redacted message and a cause taxonomy; router denials are logged and counted.
2. **Compatibility.** Freeze `u-<32 hex sha256(subject)>`; additive-only in
   `v1alpha1`; version-skew matrix; rollback unit is operator + control plane +
   router; conversion webhook at `v1beta1`; keep `token`/`token_expires_at`/
   `browser_url` and add a `MintToken` RPC for direct-to-Kubernetes clients.
3. **UX.** Ship an `agent-farm` CLI (`login`, `create`, `list`, `connect`, `why`,
   `doctor`) that wraps the Kubernetes API and the control plane; collapsed
   onboarding; actionable errors; safe destructive operations.
4. **Secrets broker.** Deterministic backend paths, conditional create/add,
   content-hash drift detection, control-plane deletion on `DeleteSandbox`, and
   a control-plane orphan sweeper for direct `Kennel` deletion.
5. **Namespace lifecycle.** Eager creation on onboarding (the `Kennel` needs the
   namespace), a required orphan sweeper, admin-only `force`, and destructive
   deletion with confirmation and a grace period.

Edge-case resolutions:

1. **TTL.** The controller defaults `shutdownTime` to `creationTimestamp +
   maxLifetime` and deletes the `Kennel` at that time; the owner reference
   deletes the upstream `Sandbox`.
2. **Idempotency.** The client supplies the `Kennel` name (required); the name
   is the idempotency key. `requestID` is a tracing label.
3. **Presets.** The operator has read-only Postgres access and resolves the
   bundle itself; the control plane still owns preset CRUD.
4. **Backend URL trust.** The operator does not validate the `UserCredentials`
   backend URL; users are trusted. This is a documented risk.
5. **Okta ID as the identifier.** The namespace is
   `u-<first 32 hex sha256(subject)>`; the `UserCredentials` Secret and
   `SecretStore` are `user-credentials`; the backend path is
   `teams/<team>/users/<hash>/mcp`; the per-`Kennel` `ExternalSecret` and synced
   Secret are `<kennel>-mcp`.
5. **Team changes.** An admin-only control-plane UI updates membership; the
   `User` controller reconciles namespace labels, team-lead RoleBindings, and
   `GatewayKey.spec.team`.
6. **Quota key.** `count/kennels.control-plane.agentfarm.dev`; terminating
   `Kennel`s still count, so delete-then-recreate waits for the finalizer.
7. **Override validation.** The `Kennel` webhook checks `overrides.image`
   against the operator's `AllowedImagePrefixes` (an empty list disables the
   check) and the resource bounds against the configured limits.
8. **Gateway-key ConfigMaps.** One per sandbox in `llm` (multiple per
   namespace); batch per team if the object count becomes a problem.
9. **API.** Add a `MintToken` RPC and a `name` field to `CreateSandboxRequest`.
10. **Watch scope.** The `agent-sandbox` controller's scope is a Helm value
    (`watchScope: cluster|namespace`).
11. **Operator DB access.** A read-only Postgres connection from a Kubernetes
    Secret.
12. **Finalizer order.** `Kennel`: `GatewayKey` → presets ConfigMap and
    `<kennel>-mcp` `ExternalSecret` → upstream `Sandbox`; 5-minute timeout; the
    backend secret is the control plane's or the sweeper's. `User`: delete the
    namespace; the namespace finalizer deletes the `Kennel`s; wait for the
    namespace to be gone; remove the `User` finalizer. `force` bypasses the
    namespace and `Kennel` finalizers and logs what it skipped.
13. **Webhook config.** A ConfigMap `kennel-operator-config` in the operator's
    namespace (watched); `failurePolicy: Fail`, `timeoutSeconds: 10`,
    `sideEffects: None`, `admissionReviewVersions: [v1]`, `matchPolicy:
    Equivalent`, rules `CREATE`/`UPDATE` on `kennels`.
