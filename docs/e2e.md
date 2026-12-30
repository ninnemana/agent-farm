# End-to-End (E2E) Testing

Agent Farm includes two E2E lifecycle suites under `test/e2e/` (gated by the `e2e` build tag):

1. **Local envtest E2E (`TestFullLifecycleEnvtestE2E`)** — runs the real `kennel-operator` manager and an in-process `StubSandboxReconciler` against a real `kube-apiserver` + `etcd` via `controller-runtime/pkg/envtest`. No Docker or `kind` cluster required.
2. **Live-cluster `kind` E2E (`TestUserAndKennelLifecycleE2E`)** — builds and deploys `kennel-operator` into a multi-node `kind` cluster (`test/e2e/kind/config.yaml`) and exercises the full `User` + `Kennel` lifecycle against the running Deployment.

## Stub Upstream Sandbox Controller

`test/e2e/stub_sandbox_controller.go` provides `StubSandboxReconciler`, a lightweight `controller-runtime` reconciler that stands in for the upstream `sigs.k8s.io/agent-sandbox` controller during E2E runs:

- `OperatingMode: Running` (or empty): creates/ensures an owned stub Pod (`<sandbox>-0`), sets `Sandbox.Status.ServiceFQDN = <name>.<namespace>.svc.cluster.local`, and reports `Ready=True` (`Reason: DependenciesReady`) and `Suspended=False`.
- `OperatingMode: Suspended`: deletes the owned stub Pod (`<sandbox>-0`) and reports `Ready=False` (`Reason: Suspended`) and `Suspended=True`.

## 1. Local Envtest E2E

### Prerequisites

Install the `envtest` Kubernetes binaries once:

```sh
make envtest-assets
```

Note the printed path for `KUBEBUILDER_ASSETS`.

### Run

```sh
KUBEBUILDER_ASSETS='<path-from-make-envtest-assets>' \
  go test -v -count=1 -tags=e2e ./test/e2e/...
```

If `KUBEBUILDER_ASSETS` is unset, `TestFullLifecycleEnvtestE2E` skips cleanly so `go test -tags=e2e ./test/e2e/...` always exits 0 without external prerequisites.

### What `TestFullLifecycleEnvtestE2E` Verifies

1. Installs Agent Farm CRDs (`config/crd/bases`) and pinned `sigs.k8s.io/agent-sandbox` CRDs from the Go module cache.
2. Starts `operator.NewManager` (`EnableProvisioning`, `EnableTenantRBAC`, `EnableInternalNetworkPolicy`) together with `StubSandboxReconciler`.
3. Bootstraps `templates` and `llm` namespaces plus a `SandboxTemplate` fixture.
4. Creates a `User` and verifies namespace `u-<hash>`, `ResourceQuota`, `LimitRange`, default-deny and internal-allow `NetworkPolicy` objects, tenant and team-lead `Role`/`RoleBinding` objects, and `User` `Ready=True`.
5. Creates a `Kennel` and verifies the gateway-key `Secret`, `llm` hash `ConfigMap` (`keyHash: sha256:...`, never raw key), upstream `Sandbox`, owned stub `Pod` (`<kennel>-0`), `Kennel.Status.Phase == Ready`, `Ready=True`, and `APIURL == http://<name>.<ns>.svc.cluster.local`.
6. Patches `OperatingMode=Suspended` and verifies `Kennel.Status.Phase == Suspended` and stub `Pod` deletion.
7. Patches `OperatingMode=Running` and verifies `Kennel.Status.Phase == Ready` and stub `Pod` recreation.
8. Patches `ShutdownTime` into the past with `DeletionPolicy=Delete` and verifies TTL expiry deletes the `Kennel`, its `llm` hash `ConfigMap`, and its gateway-key `Secret`.

## 2. Live-Cluster `kind` E2E

### Prerequisites

- `docker`
- `kind`
- `kubectl`
- `go`

### Run

```sh
./scripts/e2e-kind.sh
```

The script:

1. Creates (or reuses) a 2-node `kind` cluster (`1 control-plane + 1 worker`) from `test/e2e/kind/config.yaml`.
2. Builds the `kennel-operator` image from `Dockerfile` and loads it into `kind`.
3. Applies Agent Farm CRDs (`config/crd`), pinned `sigs.k8s.io/agent-sandbox` CRDs, and `config/default`, enabling `--enable-provisioning`, `--enable-tenant-rbac`, and `--enable-internal-network-policy`.
4. Bootstraps `templates` and `llm` namespaces plus a fixture `SandboxTemplate`.
5. Runs `AGENTFARM_E2E=1 go test -v -count=1 -tags=e2e ./test/e2e/...`.
6. Deletes the cluster on exit if it was created by the script.

### Useful Environment Variables

| Variable | Default | Purpose |
| --- | --- | --- |
| `CLUSTER_NAME` | `agent-farm-e2e` | `kind` cluster name to create or reuse. |
| `IMAGE` | `ghcr.io/agent-farm/kennel-operator:e2e` | Operator image tag built and loaded into `kind`. |
| `KEEP_CLUSTER` | `0` | Set to `1` to keep the `kind` cluster running after the script exits for debugging. |
| `AGENTFARM_E2E` | unset | Set to `1` to run `TestUserAndKennelLifecycleE2E` against the active `KUBECONFIG`. |
| `AGENTFARM_E2E_PROFILE` | `default` | Name of the `SandboxTemplate` fixture in the `templates` namespace. |
| `AGENTFARM_E2E_STUB_SANDBOX` | `1` (in script) | Set to `1` to run `StubSandboxReconciler` in-process during `TestUserAndKennelLifecycleE2E`; set to `0` when testing against a cluster with the real upstream `agent-sandbox` controller installed. |

### Debugging a Failed `kind` Run

```sh
KEEP_CLUSTER=1 ./scripts/e2e-kind.sh
kind export kubeconfig --name agent-farm-e2e
kubectl --context kind-agent-farm-e2e -n agent-sandbox-system logs deploy/kennel-operator-controller-manager
kind delete cluster --name agent-farm-e2e
```
