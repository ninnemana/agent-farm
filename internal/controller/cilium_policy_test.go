package controller

import (
	"testing"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestCiliumEgressPolicy(t *testing.T) {
	config, err := NewCiliumEgress([]string{" PyPI.org. ", "github.com", "pypi.org"})
	if err != nil {
		t.Fatal(err)
	}
	names := []any{map[string]any{"matchName": "github.com"}, map[string]any{"matchName": "pypi.org"}}
	want := map[string]any{
		"endpointSelector": map[string]any{"matchLabels": map[string]any{"k8s:agentfarm.dev/sandbox-egress": "fqdn"}},
		"egress": []any{
			map[string]any{
				"toEndpoints": []any{map[string]any{"matchLabels": map[string]any{
					"k8s:io.kubernetes.pod.namespace": "kube-system", "k8s:k8s-app": "kube-dns",
				}}},
				"toPorts": []any{map[string]any{
					"ports": []any{map[string]any{"port": "53", "protocol": "ANY"}},
					"rules": map[string]any{"dns": names},
				}},
			},
			map[string]any{
				"toFQDNs": names,
				"toPorts": []any{map[string]any{"ports": []any{map[string]any{"port": "443", "protocol": "TCP"}}}},
			},
		},
	}
	if got := config.spec(); !apiequality.Semantic.DeepEqual(got, want) {
		t.Fatalf("unexpected Cilium policy: %#v", got)
	}
}

func TestCiliumEgressRejectsNonHostnames(t *testing.T) {
	for _, host := range []string{"", "localhost", "https://github.com", "github.com:443", "*.github.com", "127.0.0.1", "2001:db8::1"} {
		t.Run(host, func(t *testing.T) {
			if _, err := NewCiliumEgress([]string{host}); err == nil {
				t.Fatalf("accepted %q", host)
			}
		})
	}
}

func TestCiliumPolicyLifecycle(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	config, err := NewCiliumEgress([]string{"github.com"})
	if err != nil {
		t.Fatal(err)
	}
	c := testClient(t, user)
	r := &UserReconciler{Client: c, CiliumEgress: config}
	if err := r.ensureCiliumEgress(ctx, user, user.Name); err != nil {
		t.Fatal(err)
	}
	policy := ciliumPolicyObject(user.Name)
	key := client.ObjectKeyFromObject(policy)
	if err := c.Get(ctx, key, policy); err != nil {
		t.Fatal(err)
	}
	if !controlledBy(policy, user, "User") {
		t.Fatal("Cilium policy is not owned by the User")
	}
	if err := unstructured.SetNestedSlice(policy.Object, []any{map[string]any{"toEntities": []any{"all"}}}, "spec", "egress"); err != nil {
		t.Fatal(err)
	}
	policy.Object["specs"] = []any{map[string]any{"endpointSelector": map[string]any{}}}
	if err := c.Update(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureCiliumEgress(ctx, user, user.Name); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, policy); err != nil {
		t.Fatal(err)
	}
	if _, exists := policy.Object["specs"]; exists || !apiequality.Semantic.DeepEqual(policy.Object["spec"], config.spec()) {
		t.Fatal("reconciliation did not remove policy drift")
	}
	if err := r.removeCiliumEgress(ctx, user, user.Name); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, policy); !apierrors.IsNotFound(err) {
		t.Fatalf("expected owned policy to be deleted, got %v", err)
	}
	foreign := ciliumPolicyObject(user.Name)
	foreign.Object["spec"] = config.spec()
	if err := c.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if err := r.ensureCiliumEgress(ctx, user, user.Name); err == nil {
		t.Fatal("adopted a policy without a User owner")
	}
	if err := r.removeCiliumEgress(ctx, user, user.Name); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, foreign); err != nil {
		t.Fatalf("foreign policy should not be deleted: %v", err)
	}
}
