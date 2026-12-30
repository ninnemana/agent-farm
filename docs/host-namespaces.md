# Host namespaces + per-user namespaces (adopted)

This document describes the adopted isolation model. It is consistent with
`docs/designs/kennel-operator.md`, which is the authoritative design.
`DESIGN.md` is historical. The earlier "not a decision" framing is superseded.

## What it is

One real Kubernetes cluster. Teams and users are separated by namespaces, not by
virtual clusters. RBAC grants each user access only to their own namespace, so
`list`/`get` cannot see other users' resources. The operator runs once,
cluster-wide, and reconciles every namespace.

## Topology

Namespaces are flat; the "team" and "user" grouping is a naming convention, not
nesting.

```
host cluster
├── templates/                 # SandboxTemplate (shared, read-only)
├── agent-sandbox-system/      # agent-sandbox controller, sandbox-router, operator,
                               # team ConfigMaps (teams, memberships)
├── llm/                       # agentgateway + gateway-key hash ConfigMaps
└── u-<hash>                   # Kennel, UserCredentials Secret,
                               # SecretStore, ExternalSecret, credentials Secret,
                               # gateway-key Secret, presets ConfigMap,
                               # upstream Sandbox + pod, ResourceQuota,
                               # LimitRange, NetworkPolicy
```

The user namespace name is `u-<first 32 hex of sha256(subject)>`. The `User` CR
records the mapping in `status.namespace`; clients read it rather than
recomputing it. There is no team namespace: the user namespace is labeled with
its team(s) (`agentfarm.dev/team-<team>=true`), and team ConfigMaps live in
`agent-sandbox-system`.

## Identity and access

- Okta OIDC is the cluster's OIDC provider. The CLI login/setup obtains an OIDC
  token and writes a kubeconfig.
- Each user gets a RoleBinding in `u-<hash>` granting
  get/list/watch/create/update/delete on `kennels` and get on `pods/log`. It
  does not grant `secrets`; the owner reads the specific `<kennel>-gateway-key`
  Secret through a `resourceNames` rule.
- Team leads get a RoleBinding in each user namespace for their team, created by
  the `User` controller (RBAC cannot select by label).
- The operator has cluster-wide permissions (see `DESIGN.md` §8).
- `resourceNames` is not used for read scoping; namespaces are.

## Namespace lifecycle

- The control plane's onboarding API authenticates the caller with Okta and
  creates a cluster-scoped `User` CR (subject, email, team, display name).
- The operator creates the namespace, RoleBinding, ResourceQuota, LimitRange,
  NetworkPolicy, and a namespace finalizer.
- On `User` deletion, the operator deletes the namespace; the finalizer deletes
  the user's `Kennel`s (which delete the upstream `Sandbox`es and secrets via
  their finalizers), then removes the finalizer. The finalizer honors a `force`
  annotation to bypass cleanup when the operator or backend is unavailable.
- Namespace creation is eager on onboarding: the `Kennel` cannot exist before
  the namespace, so lazy creation is impractical. The cost is one namespace per
  onboarded user.
- Only an admin/operator may set `agentfarm.dev/force=true` on the `User`; the
  controller removes the finalizer and emits an event listing what it skipped.
- A required control-plane orphan sweeper deletes backend secrets whose
  `Kennel` is gone; the `GatewayKey` and `Kennel` finalizers handle Kubernetes
  objects.
- Team changes are made in an admin-only control-plane UI; the `User` controller
  reconciles the namespace labels and team-lead RoleBindings. The control plane
  moves the backend secret to the new team path and updates the
  `ExternalSecret`.
- The `Kennel` controller defaults `shutdownTime` and deletes the `Kennel` at
  that time (the owner reference deletes the upstream `Sandbox`).
- Finalizer order: the `Kennel` finalizer deletes the gateway-key Secret, the
  `llm` ConfigMap, the presets ConfigMap, the `<kennel>-mcp` `ExternalSecret`,
  and the upstream `Sandbox`, with a 5-minute timeout. The `User` finalizer
  deletes the namespace, waits for it to be gone, then removes itself. `force`
  bypasses both and logs what it skipped.
- The `Kennel` webhook reads `kennel-operator-config` (ConfigMap) in the
  operator's namespace; `failurePolicy: Fail`, `timeoutSeconds: 10`.
- Deleting a namespace destroys every workspace in it. This is offboarding by
  design; document it as a footgun.

## Quota and limits

- Per-user `ResourceQuota`: `count/kennels` (3 default, 8 max), CPU/memory/storage
  requests/limits.
- Per-user `LimitRange`: default/max for pods.
- Per-user `NetworkPolicy`: egress/ingress.
- `maxSandboxesPerUser` is a `ResourceQuota` on
  `count/kennels.control-plane.agentfarm.dev`, enforced by the API server,
  race-free. There is no webhook cap check. Terminating `Kennel`s still count,
  so delete-then-recreate waits for the finalizer.
- `ResourceQuota` is namespace-scoped, so there is no aggregate team quota;
  team-level budgets are a control-plane concern.

## Cross-namespace resources

- `SandboxTemplate` in `templates` (shared, read-only).
- Gateway-key hash `ConfigMap` in `llm` (agentgateway's namespace), written by
  the `Kennel` controller and cleaned by its finalizer.
- Teams and memberships in `agent-sandbox-system` ConfigMaps, managed by the
  control plane.
- Presets in Postgres, managed by the control plane; the operator has read-only
  Postgres access and resolves the bundle itself, writing the per-`Kennel`
  presets ConfigMap.
- The Okta subject is the identifier: the namespace is `u-<hash(subject)>`, the
  `UserCredentials` Secret and `SecretStore` are `user-credentials`, the backend
  path is `teams/<team>/users/<hash>/mcp`, and the per-`Kennel` `ExternalSecret`
  and synced Secret are `<kennel>-mcp`.
- The `Kennel` controller reads across namespaces (RBAC allows).

## Where the upstream Sandbox lives

The `Kennel` and the upstream `Sandbox` share `u-<hash>`. The `agent-sandbox`
controller watches all namespaces. The router path is
`/sandbox/u-<hash>/<name>/<port>/`. Pods run in the user namespace, so
NetworkPolicy and ResourceQuota apply to the workload too.

## Operator watch scope

- One leader-elected operator, cluster-wide list/watch on `Kennel`, `GatewayKey`,
  `User`, `Sandbox`, `ExternalSecret`, `ConfigMap`, `Secret`, `Namespace`.
- Use label selectors and `cache.Options.ByObject` to limit the cache to the
  relevant namespaces; do not cache Secret data cluster-wide.
- Memory grows with the number of namespaces; plan for it.
- The upstream `agent-sandbox` controller's watch scope is a Helm value
  (`watchScope: cluster|namespace`).
- The operator reads presets from Postgres with a read-only connection from a
  Kubernetes Secret.

## Router and tokens

- The control plane mints a short-lived Ed25519 Scoped-Token v2, bound to the
  sandbox's namespace, name, UID, port, method, and path (or sandbox-scoped for
  browser sessions).
- The router verifies scoped-token v2 locally with the key set. There is no
  `TokenReview`, no `SubjectAccessReview`, no token Secret, and no operator in
  the data path.
- A client that creates a `Kennel` directly calls the control plane's token
  endpoint after creation; the control plane reads the `Kennel`, checks
  ownership, and mints the token.
- The browser uses the `?token=` bootstrap on the router URL, which the router
  exchanges for a session cookie; the token is short-lived and sandbox-scoped.
- `Kennel.status.apiURL` is the base URL without a token.

## Trade-offs

Pros:

- Read isolation via RBAC, no vcluster.
- Workload isolation via per-namespace NetworkPolicy/Quota.
- Standard Kubernetes; one operator; no per-team control plane.
- Quotas replace the racy cap check.
- The router verifies tokens locally; no API-server round-trip on the data path.

Cons:

- Namespace proliferation (one per user).
- Operator watches all namespaces; cache memory grows.
- Cross-namespace references (gateway keys, profiles, team presets).
- Namespace deletion is destructive.
- The `agent-sandbox` controller must watch the per-user namespaces.
- Per-user `SecretStore`s mean N backend identities.
- Okta OIDC to RBAC bindings must be automated.
- No aggregate team quota.

## Compared to vcluster

- **vcluster:** separate API server/etcd per team, strong API isolation, but
  cross-cluster reconciliation, a per-team control plane, and the workload still
  runs host-side.
- **Host namespaces:** shared API server/etcd, weaker API isolation, but much
  simpler operationally and enough for trusted teams.
- Use vcluster only for hard multi-tenancy (untrusted tenants, separate API
  versions, separate CRDs).

## Mapping to the design

| Resource | Namespace |
| --- | --- |
| `Kennel` | `u-<hash>` |
| `User` | cluster-scoped |
| `SandboxTemplate` | `templates` |
| upstream `Sandbox` | `u-<hash>` |
| gateway-key `Secret` | `u-<hash>` |
| gateway-key hash `ConfigMap` | `llm` |
| `UserCredentials` `Secret` | `u-<hash>` |
| `SecretStore` / `ExternalSecret` | `u-<hash>` |
| team ConfigMaps | `agent-sandbox-system` |
| operator | cluster-wide |

## Resolved open questions

All five are resolved in `docs/designs/kennel-operator.md`: observability,
compatibility, UX, secrets broker, and namespace lifecycle.
