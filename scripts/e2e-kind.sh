#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CLUSTER_NAME="${CLUSTER_NAME:-agent-farm-e2e}"
IMAGE="${IMAGE:-ghcr.io/agent-farm/kennel-operator:e2e}"
KEEP_CLUSTER="${KEEP_CLUSTER:-0}"
E2E_PROFILE="${AGENTFARM_E2E_PROFILE:-default}"
STUB_SANDBOX="${AGENTFARM_E2E_STUB_SANDBOX:-1}"
OPERATOR_NAMESPACE="agent-sandbox-system"
OPERATOR_DEPLOYMENT="kennel-operator-controller-manager"

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "[e2e-kind] ERROR: required command '$1' not found in PATH" >&2
    exit 1
  fi
}

require_cmd kind
require_cmd kubectl
require_cmd docker
require_cmd go

KUBECONFIG_FILE="$(mktemp "${TMPDIR:-/tmp}/agent-farm-e2e-kubeconfig.XXXXXX")"
export KUBECONFIG="${KUBECONFIG_FILE}"
CREATED_CLUSTER=0

cleanup() {
  if [[ "${KEEP_CLUSTER}" == "1" ]]; then
    echo "[e2e-kind] KEEP_CLUSTER=1 set; leaving kind cluster '${CLUSTER_NAME}' running."
    echo "[e2e-kind] Run 'kind export kubeconfig --name ${CLUSTER_NAME}' to inspect it with kubectl."
    rm -f "${KUBECONFIG_FILE}"
    return
  fi
  if [[ "${CREATED_CLUSTER}" == "1" ]]; then
    echo "[e2e-kind] Deleting kind cluster '${CLUSTER_NAME}'..."
    kind delete cluster --name "${CLUSTER_NAME}" --kubeconfig "${KUBECONFIG_FILE}" || true
  fi
  rm -f "${KUBECONFIG_FILE}"
}
trap cleanup EXIT

if kind get clusters | grep -Fxq "${CLUSTER_NAME}"; then
  echo "[e2e-kind] Reusing existing kind cluster '${CLUSTER_NAME}'."
  kind get kubeconfig --name "${CLUSTER_NAME}" > "${KUBECONFIG_FILE}"
else
  echo "[e2e-kind] Creating kind cluster '${CLUSTER_NAME}' from test/e2e/kind/config.yaml..."
  CREATED_CLUSTER=1
  kind create cluster --name "${CLUSTER_NAME}" --config "${REPO_ROOT}/test/e2e/kind/config.yaml" --kubeconfig "${KUBECONFIG_FILE}"
fi

echo "[e2e-kind] Building kennel-operator image '${IMAGE}'..."
docker build -t "${IMAGE}" "${REPO_ROOT}"

echo "[e2e-kind] Loading image '${IMAGE}' into kind cluster '${CLUSTER_NAME}'..."
kind load docker-image "${IMAGE}" --name "${CLUSTER_NAME}"

AGENT_SANDBOX_DIR="$(cd "${REPO_ROOT}" && go list -m -f '{{.Dir}}' sigs.k8s.io/agent-sandbox)"
if [[ ! -d "${AGENT_SANDBOX_DIR}/k8s/crds" ]]; then
  echo "[e2e-kind] Downloading pinned sigs.k8s.io/agent-sandbox module..."
  (cd "${REPO_ROOT}" && go mod download sigs.k8s.io/agent-sandbox)
  AGENT_SANDBOX_DIR="$(cd "${REPO_ROOT}" && go list -m -f '{{.Dir}}' sigs.k8s.io/agent-sandbox)"
fi

echo "[e2e-kind] Installing Agent Farm CRDs and pinned agent-sandbox CRDs..."
kubectl apply -k "${REPO_ROOT}/config/crd"
kubectl apply -f "${AGENT_SANDBOX_DIR}/k8s/crds/agents.x-k8s.io_sandboxes.yaml"
kubectl apply -f "${AGENT_SANDBOX_DIR}/k8s/crds/extensions.agents.x-k8s.io_sandboxtemplates.yaml"

echo "[e2e-kind] Installing kennel-operator from config/default..."
kubectl create namespace "${OPERATOR_NAMESPACE}" --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -k "${REPO_ROOT}/config/default"

echo "[e2e-kind] Configuring operator Deployment for local kind E2E..."
kubectl -n "${OPERATOR_NAMESPACE}" patch deployment "${OPERATOR_DEPLOYMENT}" --type=strategic -p "{
  \"spec\": {
    \"replicas\": 1,
    \"template\": {
      \"spec\": {
        \"containers\": [{
          \"name\": \"manager\",
          \"image\": \"${IMAGE}\",
          \"imagePullPolicy\": \"IfNotPresent\",
          \"args\": [
            \"--leader-elect\",
            \"--health-probe-bind-address=:8081\",
            \"--metrics-bind-address=:8080\",
            \"--enable-provisioning\",
            \"--enable-tenant-rbac\",
            \"--enable-internal-network-policy\"
          ]
        }]
      }
    }
  }
}"

kubectl -n "${OPERATOR_NAMESPACE}" rollout status "deployment/${OPERATOR_DEPLOYMENT}" --timeout=180s

echo "[e2e-kind] Bootstrapping templates and llm namespaces + SandboxTemplate fixture '${E2E_PROFILE}'..."
kubectl create namespace templates --dry-run=client -o yaml | kubectl apply -f -
kubectl create namespace llm --dry-run=client -o yaml | kubectl apply -f -

cat <<EOF | kubectl apply -f -
apiVersion: extensions.agents.x-k8s.io/v1beta1
kind: SandboxTemplate
metadata:
  name: ${E2E_PROFILE}
  namespace: templates
spec:
  podTemplate:
    spec:
      securityContext:
        runAsNonRoot: true
        runAsUser: 65532
        seccompProfile:
          type: RuntimeDefault
      containers:
        - name: agent
          image: registry.k8s.io/pause:3.10
          resources:
            requests:
              cpu: 100m
              memory: 128Mi
            limits:
              cpu: 500m
              memory: 512Mi
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            runAsNonRoot: true
            runAsUser: 65532
            capabilities:
              drop:
                - ALL
EOF

echo "[e2e-kind] Running E2E test suite..."
(
  cd "${REPO_ROOT}"
  AGENTFARM_E2E=1 \
  AGENTFARM_E2E_PROFILE="${E2E_PROFILE}" \
  AGENTFARM_E2E_STUB_SANDBOX="${STUB_SANDBOX}" \
  go test -v -count=1 -tags=e2e ./test/e2e/...
)

echo "[e2e-kind] E2E suite passed."
