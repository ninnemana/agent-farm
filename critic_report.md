# Stage 7: Critic Review (Re-review)

**Target:** `docs/designs/kennel-operator.md` (FeatureRange 1-674)
**Standards:** `feature-spec-standard.md` for `egm-design` and `egm-structural`; none for `egm-style`

## Reviewer Status

| Reviewer | Status |
| --- | --- |
| `egm-design` | completed |
| `egm-structural` | completed |
| `egm-style` | completed |

## Blockers

### 1. Owner binding and control-plane `Kennel` creation are mutually exclusive

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CUJ 1; Control plane changes; Handler Contracts; Authorization
- **Discrepancy Description:** CUJ 1 and the control-plane section have the control plane create the `Kennel`, so the admission request's authenticated subject is the control plane's service account. Authorization says the webhook "rejects a `Kennel` whose `spec.owner` does not match the authenticated subject," and the handler table lists `PermissionDenied` as a `CreateSandbox` error. Nothing describes impersonation or a webhook exemption.
- **Rationale & Recommendation:** State the mechanism explicitly: either the control plane impersonates the caller (`Impersonate-User`, with RBAC) or the webhook exempts the control-plane identity and validates `owner` against the `User` CR. Also state how a raw `kubectl` user obtains their exact Okta subject string for `spec.owner`.

### 2. Tenant RBAC is stated four incompatible ways

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Topology; Config and Object Schemas; Secrets flow; Authorization
- **Discrepancy Description:** The document says "tenant RBAC excludes `secrets`"; the owner can read the gateway-key Secret; tenants get only `get/list/watch` on `kennels` and `pods/log`; and tenants get `create/update/delete` on `kennels`. If tenants can read `secrets`, they can read `UserCredentials` (backend credentials). If they cannot, the gateway key is not owner-readable and the accepted risk is misstated. The tenant Role that grants the CRUD required by Goal 2 and CUJ 2 is never specified.
- **Rationale & Recommendation:** Publish the exact tenant Role (`apiGroups`/`resources`/`verbs`/`resourceNames`) and state precisely how gateway-key Secrets are readable while `UserCredentials` is not.

### 3. `Kennel` duplicates upstream `Sandbox` lifecycle fields with no mapping

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CUJ 4; CRD Schemas; SandboxTemplate Contract; Controllers; Error Handling
- **Discrepancy Description:** `Kennel` duplicates `operatingMode`, `shutdownTime`, `shutdownPolicy`, and `failedPodPolicy`, which already exist on the upstream `agents.x-k8s.io/v1beta1 Sandbox`. The mapping is never stated. Consequences: CUJ 4's `deletionPolicy: Retain` cannot hold if the operator propagates `shutdownTime` with `shutdownPolicy: Delete`; CUJ 3's suspend has no defined mechanism; `failedPodPolicy: Recreate` requires the operator to act on a pod the upstream controller owns; and the `Kennel` default `Recreate` diverges from the upstream default `Retain`.
- **Rationale & Recommendation:** Add a field-by-field mapping table to the upstream Sandbox, name the single owner of TTL, define suspend/resume mechanics, and justify the default divergence, or drop the duplicated fields.

## Majors

### 4. `SandboxTemplate` contract does not match the upstream CRD

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** SandboxTemplate Contract; CRDs
- **Discrepancy Description:** The upstream `extensions.agents.x-k8s.io/v1beta1 SandboxTemplate` exposes `spec.podTemplate`, `networkPolicyManagement`, `failedPodPolicy`, and `envVarsInjectionPolicy`; it has no flat `image`/`resources`/`env`/`volumes`/`ports` fields and no `egressProfile`. The document never says whether `SandboxTemplate` is the upstream kind or an agent-farm CRD (the kind name collides).
- **Rationale & Recommendation:** State the group/version/scope, and either map explicitly to `podTemplate` or define a distinct agent-farm CRD with a non-colliding kind. State who owns the per-Sandbox `NetworkPolicy` given upstream `networkPolicyManagement: Managed`.

### 5. Quota table omits the sandbox count and storage

- **Reviewer Lens:** `egm-design`; also `egm-structural` (finding 3)
- **Affected Scope:** Config and Object Schemas; Performance
- **Discrepancy Description:** There is no `count/kennels.control-plane.agentfarm.dev` row, yet the design asserts the `ResourceQuota` cap is enforced by the API server and the columns are labeled "3 sandboxes"/"8 sandboxes." The `pods` row (10/30) matches neither. There is no `requests.storage`/`persistentvolumeclaims` row, so `MaxWorkspace` (20Gi) is webhook-enforced per Kennel but unbounded in aggregate.
- **Rationale & Recommendation:** Add the object-count and storage quota rows with default/max values, reconcile the `pods` numbers, and explain the relationship between webhook bounds (`MaxCPU` 4) and quota (`requests.cpu` 2).

### 6. `failurePolicy: Fail` cannot be scoped per rule

- **Reviewer Lens:** `egm-design`; also `egm-structural` (finding 4)
- **Affected Scope:** Webhook config; Security; Risks
- **Discrepancy Description:** A `ValidatingWebhookConfiguration` sets `failurePolicy` per `webhooks[]` entry, not per CEL rule, so "scope `Fail` to security-relevant rules" is not expressible as written. Three sections describe the same field with incompatible values.
- **Rationale & Recommendation:** Specify two webhook entries (security rules with `Fail`, advisory rules with `Ignore`) or drop the claim and state the availability impact of a webhook outage.

### 7. CUJ 6 team change cannot complete

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CUJ 6; Secrets flow; Controllers
- **Discrepancy Description:** The backend path is `teams/<team>/users/<hash>/mcp`; the control plane writes credentials and the operator has no backend write path. On a team change nothing copies the secret from the old team path to the new one, so `SecretSynced` never becomes true and the Sandbox is withheld. The `SecretStore` is per-user and holds the backend URL and credentials, not a path; "rewrites the `SecretStore`/`ExternalSecret` backend path" is a category error.
- **Rationale & Recommendation:** Assign the backend move to the control plane, define the ordering (move, update ExternalSecret, wait for sync), and correct the `SecretStore` claim.

### 8. Backend deletion has two owners and ESO semantics are wrong

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Secrets flow; Secrets Broker
- **Discrepancy Description:** The operator deletes the backend path in the finalizer; the control plane also removes it. The operator deleting a backend path implies backend credentials the document says it does not hold. `ExternalSecret.spec.deletionPolicy: Delete` governs the target Kubernetes Secret, not the remote backend secret.
- **Rationale & Recommendation:** Assign backend deletion to exactly one component (control plane plus sweeper), and correct the ESO description.

### 9. `credentials` optional vs. ESO gate; per-user backend credentials unprovisioned

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CRD Schemas; Secrets flow; Control plane changes; Security
- **Discrepancy Description:** `credentials` is optional, but the Sandbox is gated on `<kennel>-mcp` reporting `SecretSynced`. The no-credentials path is undefined, and if the ExternalSecret is always created, every user needs backend credentials. The document never says where per-user backend credentials come from.
- **Rationale & Recommendation:** Define the no-credentials path (skip the ExternalSecret and the gate) and state the provisioning mechanism for per-user backend identities, including the backend's identity cap.

### 10. `llm` ConfigMap name collides across users

- **Reviewer Lens:** `egm-design`; also `egm-inventive-catalyst` (Stage 5)
- **Affected Scope:** Config and Object Schemas; Secrets flow
- **Discrepancy Description:** `llm` is one shared namespace; the ConfigMap is named `<kennel>-gateway-key`; Kennel names are client-supplied and unique only within a user namespace. Two users with the same Kennel name collide, and one user's finalizer deletes the other's ConfigMap.
- **Rationale & Recommendation:** Include the namespace hash in the `llm` object name (for example `<hash>-<kennel>-gateway-key`) or key it by a globally unique ID.

### 11. Performance section is unbacked and self-contradictory

- **Reviewer Lens:** `egm-design`; also `egm-style` (finding 1)
- **Affected Scope:** Performance; Config and Object Schemas
- **Discrepancy Description:** The operator must reconcile every `u-<hash>` namespace, so its informers are cluster-wide; `ByObject` restricts by namespace set or selector, and the document explicitly rejects selectors, so the cache grows with users x objects. "Acceptable up to 5,000 sandboxes" has no stated basis. There is no target scale, reconcile throughput, memory estimate, object count, ESO backend call rate, or Postgres connection budget.
- **Rationale & Recommendation:** Add a cost table and a namespace-count ceiling with the mitigation, and state the cache mechanism and its memory bound.

### 12. Orphan sweeper has no safeguards

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Namespace Lifecycle
- **Discrepancy Description:** The sweeper deletes namespaces without a `User` with no age threshold, marker label, owning component, or event. A namespace exists before `status.namespace` is recorded and can be observed without a `User` during creation or after a `force` deletion; deleting it destroys every workspace in it.
- **Rationale & Recommendation:** Require an age threshold and an explicit marker label, name the owning component, and emit an event before deletion.

### 13. Required `name` is a breaking change

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Control plane changes; Rollout and Rollback
- **Discrepancy Description:** Making `name` a required `CreateSandboxRequest` field breaks every existing caller, contradicting "keeps the API surface" and the compatibility goal. The document does not say what the server does when `name` is absent.
- **Rationale & Recommendation:** Define the fallback (server-generated name) or a deprecation window, and state the client migration.

### 14. The spec is not self-contained and its "resolved" claims are false

- **Reviewer Lens:** `egm-design`; also `egm-structural` (finding 1) and `egm-style` (findings 3-4)
- **Affected Scope:** Document status; Open Questions; Router and tokens; Rollout and Rollback
- **Discrepancy Description:** The document declares `DESIGN.md` non-authoritative, yet the router path, webhook config source, operator RBAC, and finalizer timeout appear only there. Open Questions claims "None at this time" and that the rotation cadence is resolved, while the key distribution is still "JWKS or a mounted key-ring ConfigMap." The token TTL is never stated, so "wait one token TTL" is undefined, and the version-skew matrix does not exist in the document.
- **Rationale & Recommendation:** Inline the missing contracts, pick one key-distribution mechanism, state the token TTL, publish the matrix, and correct the Open Questions section.

### 15. Two authorization models are unaddressed

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Overview; Authorization
- **Discrepancy Description:** Clients use Okta OIDC to the Kubernetes API; the control plane keeps its own auth and `MintToken` checks ownership with it. The document never says whether control-plane endpoints authorize via the caller's Kubernetes identity (`SubjectAccessReview`) or their own role logic, so a user's effective permission is the union of two models.
- **Rationale & Recommendation:** State the control plane's authorization mechanism and add it to Alternatives and Risks.

### 16. Missing alternative: direct upstream `Sandbox` with a webhook

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Alternatives Considered
- **Discrepancy Description:** The mandatory-alternatives rule is not satisfied for the most obvious option: clients write the upstream `Sandbox` directly, with a validating webhook and no wrapper CRD. `Kennel` duplicates four upstream fields and must track a moving upstream schema.
- **Rationale & Recommendation:** Add it with a concrete rejection rationale (the wrapper carries credentials, presets, and gateway-key children plus the owner binding).

### 17. Sandbox egress includes the secrets backend

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Config and Object Schemas; Security
- **Discrepancy Description:** The sandbox `NetworkPolicy` allows egress to the secrets backend. The pod mounts the synced Secret and has no need to reach Secret Manager/OpenBao/Vault; this gives a compromised sandbox network reach to the credential store, and the backend URL is unvalidated.
- **Rationale & Recommendation:** Remove the secrets-backend egress rule; ESO, not the pod, talks to the backend.

### 18. Observability omits `User` and namespace failure domains

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Observability
- **Discrepancy Description:** There are no `User`/namespace conditions or metrics, so a stuck namespace finalizer has no signal. There is no token-mint metric. `agentfarm_kennel_ready{phase}` is an ambiguous gauge.
- **Rationale & Recommendation:** Add `User`/namespace conditions and metrics, define metric types and units, and rename the phase metric.

### 19. Control plane watches `Kennel` deletions, contradicting "does not reconcile"

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Components; Secrets flow; Namespace Lifecycle
- **Discrepancy Description:** The control plane "watches `Kennel` deletions and purges conversations and A2A rows," a reconcile loop in a component the document says "does not reconcile them," and a lossy one: a control-plane outage during deletion loses the event, and no sweeper covers conversations/A2A rows.
- **Rationale & Recommendation:** Use a finalizer or an idempotent sweeper keyed on live Kennel UIDs.

### 20. Document status contradicts `docs/host-namespaces.md`

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Document status; Additional Resources
- **Discrepancy Description:** The status block declares `DESIGN.md` historical, while `docs/host-namespaces.md` says it is consistent with `DESIGN.md`, "which is the authoritative design." A fresh reader cannot determine which document governs.
- **Rationale & Recommendation:** Reconcile the status block with the linked resource; a published design should not declare itself non-authoritative.

### 21. `CRDs` and `CRD Schemas` duplicate the field inventory

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** CRDs; CRD Schemas
- **Discrepancy Description:** Two adjacent H3 sections enumerate the same fields twice, with no stated division of responsibility, so the copies will drift.
- **Rationale & Recommendation:** Collapse into one section, or make `CRDs` a one-line object inventory that defers all field detail to `CRD Schemas`.

### 22. Condition sets disagree

- **Reviewer Lens:** `egm-structural`; also `egm-comprehension` (Stage 6)
- **Affected Scope:** Error Handling; Observability
- **Discrepancy Description:** Observability defines five condition types; the Error Handling table lists only three for `KennelReconciler`, omitting `GatewayKeyReady` and `SandboxReady`.
- **Rationale & Recommendation:** Reference the full condition set or explicitly scope the table.

### 23. Operational contracts have no single home

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Goals; Topology; Config and Object Schemas; Controllers; Secrets flow; Secrets Broker; Namespace Lifecycle
- **Discrepancy Description:** The Goals bullet promises a coherent "Operational contracts" grouping of five areas, but no such grouping exists. Secrets appear in three places, namespace lifecycle in three, and user RBAC in four, guaranteeing drift.
- **Rationale & Recommendation:** Give each contract one home and link to it from Goals.

### 24. "5,000 sandboxes" is unbacked

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Performance
- **Discrepancy Description:** The capacity ceiling has no derivation, measurement, or named constraint.
- **Rationale & Recommendation:** Name the limiting resource and the figure behind 5,000, or drop the number.

### 25. Accepted risks are unbacked

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Security
- **Discrepancy Description:** "Two accepted risks are documented" names no accepting owner, no residual-consequence statement, and no reader decision; the gateway-key readability risk contradicts the per-sandbox limit rationale.
- **Rationale & Recommendation:** For each risk, state who accepted it and the concrete operator consequence.

## Nits

### 26. `SecretStore` provider name is wrong

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Config and Object Schemas
- **Discrepancy Description:** ESO providers are a fixed set (gcpsm, vault, ...); `user-credentials` is the auth Secret name.
- **Rationale & Recommendation:** Name the provider and the `auth.secretRef`.

### 27. Per-Kennel `credentials.backend` duplicates the `SecretStore` backend

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CRD Schemas
- **Discrepancy Description:** The per-Kennel backend can disagree with the per-user `SecretStore`; `secret-manager` also differs from `DESIGN.md`'s `secretmanager`.
- **Rationale & Recommendation:** Drop the field or state precedence.

### 28. `credentials.secretRef` conflates the Secret name and the backend path

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CRD Schemas
- **Discrepancy Description:** The field is described as the `UserCredentials` Secret name, but the backend path is `teams/<team>/users/<hash>/mcp`.
- **Rationale & Recommendation:** Split into `backendPath` and `credentialsSecretRef`.

### 29. `requestID` cannot be a condition annotation

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Observability
- **Discrepancy Description:** `metav1.Condition` has no annotations.
- **Rationale & Recommendation:** Put it in the condition message or on the object.

### 30. `AGENTFARM_DB_URL` is plaintext in the Deployment

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Config and Object Schemas
- **Discrepancy Description:** A plaintext DB credential in the Deployment spec.
- **Rationale & Recommendation:** Mount it from a Secret.

### 31. Retiring `cmd/a2a-gateway` changes network exposure

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Control plane changes
- **Discrepancy Description:** Running A2A inside the control plane adds public and peer listeners; this is not in Alternatives or Risks.
- **Rationale & Recommendation:** Add it to Risks.

### 32. Document-status path is ambiguous

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Document status
- **Discrepancy Description:** Two files exist (`/design_draft.md`, `/fubotic/design_draft.md`).
- **Rationale & Recommendation:** Give the full path.

### 33. Cluster-scoped `User` name is unspecified

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CRDs
- **Discrepancy Description:** If the name is derived from email, an email change breaks the mapping.
- **Rationale & Recommendation:** Specify the name derivation.

### 34. `shutdownTime` "must be in the future" blocks TTL patching

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** CRD Schemas
- **Discrepancy Description:** A Kennel at TTL cannot be patched.
- **Rationale & Recommendation:** Allow a past value on update or rely on the warning window.

### 35. `GatewayMCPRoles` keys and group source are undefined

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Config and Object Schemas
- **Discrepancy Description:** The map keys and the webhook's source of caller groups are unstated.
- **Rationale & Recommendation:** Define them.

### 36. Drift detection is not well-defined

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Secrets Broker
- **Discrepancy Description:** `status.syncedResourceVersion` does not identify a path.
- **Rationale & Recommendation:** Define the drift signal.

### 37. Finalizer has no timeout or failure path

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Secrets flow; Error Handling
- **Discrepancy Description:** The `Kennel` finalizer has no timeout; the Error Handling table does not cover finalizer stalls.
- **Rationale & Recommendation:** Add a timeout and a failure path.

### 38. Team leads get `pods/log`

- **Reviewer Lens:** `egm-design`
- **Affected Scope:** Topology
- **Discrepancy Description:** Logs may expose secrets the agent printed.
- **Rationale & Recommendation:** State this as an accepted risk or scope it.

### 39. `Config and Object Schemas` carries eight unrelated topics

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Config and Object Schemas
- **Discrepancy Description:** One H3 carries operator config, control-plane config, webhook, secrets naming, user RBAC, quota, `LimitRange`, and `NetworkPolicy` with no sub-structure.
- **Rationale & Recommendation:** Split into H4s or promote topics.

### 40. Heading case is inconsistent

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Technical Plan headings
- **Discrepancy Description:** Sentence case and title case are mixed at the same level.
- **Rationale & Recommendation:** Pick one convention.

### 41. Thematic break is a hyphen run

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Line 11
- **Discrepancy Description:** The only thematic break is an 80-character hyphen run rather than `---`.
- **Rationale & Recommendation:** Use `---`.

### 42. "Rejected:" repeats the label

- **Reviewer Lens:** `egm-structural`; also `egm-style` (finding 5)
- **Affected Scope:** Alternatives Considered
- **Discrepancy Description:** Every `Reason for Rejection` bullet opens with "Rejected:" after the label already says so; several restate the `Cons` bullet.
- **Rationale & Recommendation:** Delete the leading "Rejected:" and add distinct rationale where it restates `Cons`.

### 43. Goals/Non-Goals/Open Questions formatting is asymmetric

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Goals; Non-Goals; Open Questions
- **Discrepancy Description:** Goals uses bold lead-ins, Non-Goals uses none, and Open Questions is a prose sentence.
- **Rationale & Recommendation:** Normalize.

### 44. UI decision is only in DetailedRange

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Open Questions
- **Discrepancy Description:** The resolved list mentions the UI repository, but the normative statement is only in the DetailedRange.
- **Rationale & Recommendation:** Add the decision to the FeatureRange or drop it from the resolved list.

### 45. Data-flow diagram omits the `Kennel` object and the router-to-sandbox hop

- **Reviewer Lens:** `egm-structural`; also `egm-comprehension` (Stage 6)
- **Affected Scope:** Data flow
- **Discrepancy Description:** The graph shows `kube` and `op` but no CR node, and encodes `router -->|verify locally| agent` and `sb --> agent` as parallel edges.
- **Rationale & Recommendation:** Add the `Kennel` node and express the router-to-sandbox proxy relationship.

### 46. Data flow sits between Handler Contracts and Error Handling

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Handler Contracts; Data flow; Error Handling
- **Discrepancy Description:** A flow diagram conventionally precedes the contracts and error tables that reference it.
- **Rationale & Recommendation:** Move Data flow before Handler Contracts.

### 47. CRD Schemas uses bold pseudo-headings and asymmetric forms

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** CRD Schemas
- **Discrepancy Description:** Bold pseudo-headings substitute for H4s, and `Kennel.spec` is a table while `Kennel.status` and `User.spec` are prose.
- **Rationale & Recommendation:** Use consistent H4s and forms.

### 48. Risk `Owner` column mixes granularities

- **Reviewer Lens:** `egm-structural`
- **Affected Scope:** Risks and Mitigations
- **Discrepancy Description:** Component names and a team name are mixed.
- **Rationale & Recommendation:** Pick one axis.

### 49. Alternatives use subjective language

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Alternatives B, G, H, L
- **Discrepancy Description:** "simple", "Descriptive", and "conflicts conceptually" are subjective or vague.
- **Rationale & Recommendation:** Replace with the specific cost or collision.

### 50. Security and Authorization restate earlier controls

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Security; Authorization
- **Discrepancy Description:** Both paragraphs restate controls already specified in Topology, Secrets flow, and Router and tokens.
- **Rationale & Recommendation:** Remove them or keep only the items not stated earlier.

### 51. "Operational contracts" is an unmeasurable bullet

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Goals
- **Discrepancy Description:** Six contract areas are packed into one bullet.
- **Rationale & Recommendation:** Split or convert to a pointer to the sections that define acceptance.

### 52. "extend API" is undefined

- **Reviewer Lens:** `egm-style`
- **Affected Scope:** Alternative O; CUJ 4
- **Discrepancy Description:** The term appears nowhere else; CUJ 4 describes extension as patching `shutdownTime`.
- **Rationale & Recommendation:** Use one term or name the endpoint.
