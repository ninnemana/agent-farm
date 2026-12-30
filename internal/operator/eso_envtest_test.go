package operator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/controller"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

const stubESOCRDs = `
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: secretstores.external-secrets.io
spec:
  group: external-secrets.io
  names:
    kind: SecretStore
    listKind: SecretStoreList
    plural: secretstores
    singular: secretstore
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        x-kubernetes-preserve-unknown-fields: true
    subresources:
      status: {}
---
apiVersion: apiextensions.k8s.io/v1
kind: CustomResourceDefinition
metadata:
  name: externalsecrets.external-secrets.io
spec:
  group: external-secrets.io
  names:
    kind: ExternalSecret
    listKind: ExternalSecretList
    plural: externalsecrets
    singular: externalsecret
  scope: Namespaced
  versions:
  - name: v1
    served: true
    storage: true
    schema:
      openAPIV3Schema:
        type: object
        x-kubernetes-preserve-unknown-fields: true
    subresources:
      status: {}
`

func TestManagerReconcilesESOAndGatewayKeyEndToEnd(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run the ESO manager integration test")
	}
	esoCRDPath := os.Getenv("ESO_CRD_PATH")
	if esoCRDPath == "" {
		esoCRDPath = filepath.Join(t.TempDir(), "eso-crds.yaml")
		if err := os.WriteFile(esoCRDPath, []byte(stubESOCRDs), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	upstream, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/agent-sandbox").Output()
	if err != nil {
		t.Fatalf("locate pinned upstream CRDs: %v", err)
	}
	crdDir := filepath.Join(strings.TrimSpace(string(upstream)), "k8s", "crds")

	environment := &envtest.Environment{
		BinaryAssetsDirectory: assets,
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "config", "crd", "bases"),
			esoCRDPath,
			filepath.Join(crdDir, "agents.x-k8s.io_sandboxes.yaml"),
			filepath.Join(crdDir, "extensions.agents.x-k8s.io_sandboxtemplates.yaml"),
		},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := environment.Start()
	if err != nil {
		t.Fatal(err)
	}
	cfg.QPS = 50
	cfg.Burst = 100
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Error(err)
		}
	})
	skipNameValidation := true
	options := Options{
		MetricsBindAddress:     "0",
		HealthProbeBindAddress: "0",
		EnableESO:              true,
	}
	options.controllerOptions.SkipNameValidation = &skipNameValidation
	mgr, err := NewManager(cfg, options)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("manager exited: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("manager did not shut down")
		}
	})

	reader := mgr.GetAPIReader()
	write := mgr.GetClient()

	if err := write.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: controller.LLMNamespace}}); err != nil {
		t.Fatal(err)
	}
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: "u-ca978112ca1bbdcafac231b39a23dc4d"},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "a", Email: "test@example.org", Team: "dev"},
	}
	if err := write.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, client.ObjectKey{Name: user.Name}, &corev1.Namespace{})
		return err == nil, client.IgnoreNotFound(err)
	})
	creds := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: controller.DefaultSecretStoreName},
		Data: map[string][]byte{
			controller.SecretKeyProjectID:   []byte("test-project"),
			controller.SecretKeyCredentials: []byte(`{"type":"service_account"}`),
		},
	}
	if err := write.Create(ctx, creds); err != nil {
		t.Fatal(err)
	}
	// Secrets are intentionally uncached/unwatched; bump User metadata to trigger immediate reconciliation
	// instead of waiting for the 30s pendingRetry timer.
	if err := reader.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
		t.Fatal(err)
	}
	if user.Annotations == nil {
		user.Annotations = map[string]string{}
	}
	user.Annotations["agentfarm.dev/credentials-seeded"] = "true"
	if err := write.Update(ctx, user); err != nil {
		t.Fatal(err)
	}

	store := &unstructured.Unstructured{}
	store.SetGroupVersionKind(schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "SecretStore"})
	await(t, ctx, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: controller.DefaultSecretStoreName}, store)
		return err == nil, client.IgnoreNotFound(err)
	})

	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: "work"},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:          user.Spec.Subject,
			Profile:        "test-profile",
			DeletionPolicy: agentfarmv1alpha1.DeletionPolicyRetain,
			Credentials:    &agentfarmv1alpha1.CredentialsSpec{MCPServerNames: []string{"github"}},
		},
	}
	if err := write.Create(ctx, kennel); err != nil {
		t.Fatal(err)
	}

	es := &unstructured.Unstructured{}
	es.SetGroupVersionKind(schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "ExternalSecret"})
	esKey := client.ObjectKey{Namespace: user.Name, Name: "work-mcp"}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, esKey, es)
		return err == nil, client.IgnoreNotFound(err)
	})

	cmKey := client.ObjectKey{Namespace: controller.LLMNamespace, Name: strings.TrimPrefix(user.Name, "u-") + "-work-gateway-key"}
	cm := &corev1.ConfigMap{}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, cmKey, cm)
		return err == nil, client.IgnoreNotFound(err)
	})
	hash1 := cm.Data["keyHash"]
	if hash1 == "" || cm.Data["team"] != "dev" {
		t.Fatalf("unexpected llm ConfigMap data: %v", cm.Data)
	}

	// Simulate ESO syncing the ExternalSecret.
	if err := reader.Get(ctx, esKey, es); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedSlice(es.Object, []any{
		map[string]any{"type": "Ready", "status": "True", "reason": "SecretSynced"},
	}, "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	if err := write.Status().Update(ctx, es); err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		if err := reader.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); err != nil {
			return false, err
		}
		return meta.IsStatusConditionTrue(kennel.Status.Conditions, controller.CredentialsSyncedCondition) &&
			meta.IsStatusConditionTrue(kennel.Status.Conditions, controller.GatewayKeyReadyCondition), nil
	})

	// Team change triggers Kennel watch -> updates ExternalSecret path and rotates gateway key.
	if err := reader.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
		t.Fatal(err)
	}
	user.Spec.Team = "infra"
	if err := write.Update(ctx, user); err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		if err := reader.Get(ctx, cmKey, cm); err != nil {
			return false, err
		}
		return cm.Data["team"] == "infra" && cm.Data["keyHash"] != hash1, nil
	})
	await(t, ctx, func(ctx context.Context) (bool, error) {
		if err := reader.Get(ctx, esKey, es); err != nil {
			return false, err
		}
		dataFrom, _, _ := unstructured.NestedSlice(es.Object, "spec", "dataFrom")
		if len(dataFrom) == 0 {
			return false, nil
		}
		got := dataFrom[0].(map[string]any)["extract"].(map[string]any)["key"]
		return got == "teams/infra/users/"+strings.TrimPrefix(user.Name, "u-")+"/mcp", nil
	})

	// Deleting the Kennel runs the finalizer and removes the llm ConfigMap, Secret, ExternalSecret, and Kennel.
	if err := write.Delete(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, client.ObjectKeyFromObject(kennel), kennel)
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
	if err := reader.Get(ctx, cmKey, cm); !apierrors.IsNotFound(err) {
		t.Fatalf("expected llm ConfigMap to be cleaned up, got %v", err)
	}
	if err := reader.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: "work-gateway-key"}, &corev1.Secret{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected gateway-key Secret to be cleaned up, got %v", err)
	}
	if err := reader.Get(ctx, esKey, es); !apierrors.IsNotFound(err) {
		t.Fatalf("expected ExternalSecret to be cleaned up, got %v", err)
	}
}
