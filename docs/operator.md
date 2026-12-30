# Kennel operator development

The current operator reconciles user namespaces, quotas, limit ranges, and a default-deny `NetworkPolicy`. It resolves `SandboxTemplate`s and observes any already-owned `Sandbox`, but does not create workloads or grant tenants Kubernetes access yet. A `User` or `Kennel` with `ProvisioningNotConfigured` is not ready for use.

## Verify locally

```sh
make build
make envtest-assets
KUBEBUILDER_ASSETS='<Path printed by make envtest-assets>' go test ./...
make manifests-rbac
kubectl kustomize config/default
kubectl kustomize config/webhook-overlay
```

The manager tests install the CRDs from the pinned `sigs.k8s.io/agent-sandbox` module and the Agent Farm CRDs from `config/crd/bases`. They verify namespace/quota reconciliation, the template watch, and both admission paths over TLS. Envtest runs an API server, not a CNI or the upstream Sandbox controller.

## Admission deployment prerequisites

`config/default` deliberately does not install `ValidatingWebhookConfiguration`. To enable admission, run the manager with `--webhook-cert-dir` pointing to a mounted `tls.crt` and `tls.key`, set `AGENTFARM_ALLOWED_IMAGE_PREFIXES` to a comma-separated list of registry or repository prefixes ending in `/`, and identify the operator's ServiceAccount username via `AGENTFARM_OPERATOR_USERNAME` or both `POD_NAMESPACE` and `POD_SERVICE_ACCOUNT` (which derive `system:serviceaccount:<namespace>:<service-account>` so the security webhook permits operator finalizer patches). The generated manifests in `config/webhook` need to be deployed with a Service that routes to the webhook, a serving certificate valid for that Service, and a matching CA bundle. Verify HTTPS readiness before installing the fail-closed webhook configuration. The API server must map the Okta `sub` claim to the authenticated Kubernetes username; this implementation compares the username and subject exactly.

`config/webhook-overlay` is a kustomize overlay that excludes the `kube-system` and `agent-sandbox-system` namespaces from the webhook's namespaceSelector. Use it when the webhook must not intercept requests from those system namespaces.

## Cilium HTTPS egress

The base deployment remains default-deny. On a cluster running Cilium with DNS proxy/L7 policy enabled, set the manager argument `--cilium-egress-hosts=github.com,api.github.com,registry.npmjs.org` (replace the example with the exact hosts the profile needs). The manager requires the namespaced `cilium.io/v2` `CiliumNetworkPolicy` API when this option is set.

The operator reconciles `agentfarm-sandbox-fqdn` in each managed user namespace. It selects only pods labeled `agentfarm.dev/sandbox-egress=fqdn`. Only the operator or platform administrators should be able to assign that label. The policy permits DNS to the `kube-system` pods with `k8s-app=kube-dns`, only for the configured names, and permits TCP/443 to IPs that Cilium learns from those DNS answers. No ingress, Kubernetes API, secrets backend, or other internal rule is added. If the flag is removed, the next reconciliation removes the operator-owned policy without touching other policies.

Check the cluster's DNS setup before use. NodeLocal DNSCache, custom DNS labels, resolver search suffixes, and redirects may need explicit handling; do not replace the exact DNS rules with a wildcard to make a smoke test pass. Cilium's FQDN rules authorize resolved IPs, not the hostname carried in HTTPS, so shared IPs can be reachable under other names. Other matching allow policies can also widen access. For strict HTTP hostname enforcement, add a compatible L7 control or authenticated egress proxy.

To exercise API acceptance, set `CILIUM_CRD_PATH` to the absolute path to the upstream `ciliumnetworkpolicies.yaml` for your Cilium version, then run `go test ./internal/operator -run Cilium` with `KUBEBUILDER_ASSETS` set. This runs against the real CRD in envtest, not the dataplane. Before enabling tenants, use a dedicated test namespace on the target Cilium cluster to verify that an allowlisted HTTPS request succeeds, an unlisted DNS query is denied, and an unlabeled pod does not receive the egress allowance.

## Operator flags

The manager accepts the following flags:

- `--leader-elect` — enable leader election for the controller manager.
- `--health-probe-bind-address` — address for the health probe server.
- `--metrics-bind-address` — address for the metrics server.
- `--cilium-egress-hosts` — comma-separated list of HTTPS hosts to allow in the Cilium FQDN egress policy.
- `--enable-eso` — enable the External Secrets Operator integration (`SecretStore` and `ExternalSecret` reconciliation).
- `--enable-provisioning` — enable Sandbox provisioning from `SandboxTemplate`s.
- `--enable-tenant-rbac` — enable tenant `Role`/`RoleBinding` creation.
- `--enable-internal-network-policy` — enable the internal allow `NetworkPolicy` for router ingress, DNS, and LLM gateway egress.
- `--llm-namespace` — namespace where the LLM gateway and its `ConfigMap`s live.
- `--presets-db-url-file` — path to a Secret-mounted file containing the read-only PostgreSQL connection URL (preferred over `AGENTFARM_DB_URL`).
- `--presets-db-driver` — `database/sql` driver name for the read-only presets database (defaults to `pgx`, linked via `pgx/v5/stdlib`).
- `--webhook-cert-dir` — directory containing `tls.crt` and `tls.key` for the admission webhook (requires `AGENTFARM_OPERATOR_USERNAME` or `POD_NAMESPACE` + `POD_SERVICE_ACCOUNT` so operator finalizer patches are allowed).

## Presets database

To resolve preset bundles (`persona`, `skill`, `guardrail`) from PostgreSQL, configure the read-only connection URL using `--presets-db-url-file` (preferred: mount the URL from a Kubernetes `Secret` file rather than a plaintext environment variable) or fall back to the `AGENTFARM_DB_URL` environment variable. The SQL driver defaults to `--presets-db-driver=pgx`.

The operator issues parameterized read-only queries against a bounded connection pool of 10 open connections per replica. Leaving both `--presets-db-url-file` and `AGENTFARM_DB_URL` unset disables PostgreSQL presets resolution cleanly without failing startup.

## Gateway MCP authorization

Set `AGENTFARM_GATEWAY_MCP_ROLES` to a JSON object mapping MCP server names to the groups allowed to use them, for example:

```json
{"github": ["agentfarm:tenant", "agentfarm:team-lead"]}
```

The webhook denies any request that would grant a group not listed for the server. If the variable is unset, the webhook fails closed and rejects the request.

## Gateway key hash

The operator writes the gateway key hash into the `llm` namespace as `keyHash: "sha256:<hex>"`. The hash is the SHA-256 of the raw 32-byte key, hex-encoded without a leading `0x`.

## PodDisruptionBudget

`config/manager/pdb.yaml` installs a `PodDisruptionBudget` that keeps the manager available during node drains.

## External Secrets Operator

Set `ESO_CRD_PATH` to the absolute path of the upstream `external-secrets.io` CRD bundle for your ESO version, then run `go test ./internal/operator -run ESO` with `KUBEBUILDER_ASSETS` set. This runs against the real CRD in envtest, not the ESO controller.

Tenant write access and workload creation are still gated behind the flags above. Router ingress, internal DNS and LLM gateway access, tenant RBAC, team-lead identity mapping, gateway keys, and Sandbox provisioning are implemented behind `--enable-internal-network-policy`, `--enable-tenant-rbac`, and `--enable-provisioning`.
