package controller

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func TestKennelCRDPortBounds(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run API-server validation")
	}
	environment := &envtest.Environment{
		BinaryAssetsDirectory: assets,
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := environment.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, agentfarmv1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "kennel-crd-test"}}
	if err := c.Create(ctx, ns); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		port  int32
		valid bool
	}{{0, false}, {1, true}, {65535, true}, {65536, false}} {
		t.Run(fmt.Sprint(tc.port), func(t *testing.T) {
			kennel := &agentfarmv1alpha1.Kennel{
				ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("port-%d", tc.port), Namespace: ns.Name},
				Spec: agentfarmv1alpha1.KennelSpec{
					Owner: "test-user", Profile: "profile", Overrides: agentfarmv1alpha1.OverridesSpec{Ports: []int32{tc.port}},
				},
			}
			err := c.Create(t.Context(), kennel)
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !apierrors.IsInvalid(err) {
				t.Fatalf("expected invalid port rejection, got %v", err)
			}
			for _, cause := range err.(apierrors.APIStatus).Status().Details.Causes {
				if cause.Field == "spec.overrides.ports[0]" {
					return
				}
			}
			t.Fatalf("expected port item validation error, got %v", err)
		})
	}
}
