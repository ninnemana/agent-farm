//go:build e2e

package e2e

import (
	"context"
	"os"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestUserAndKennelLifecycleE2E(t *testing.T) {
	if os.Getenv("AGENTFARM_E2E") != "1" {
		t.Skip("set AGENTFARM_E2E=1 and KUBECONFIG to run live-cluster e2e tests")
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		t.Fatalf("load kubeconfig: %v", err)
	}
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	subject := "e2e-" + time.Now().UTC().Format("20060102150405")
	nsName := identity.NamespaceForSubject(subject)
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: nsName},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: subject, Email: subject + "@example.org", Team: "e2e"},
	}
	if err := c.Create(ctx, user); err != nil {
		t.Fatalf("create User: %v", err)
	}
	t.Cleanup(func() {
		_ = c.Delete(ctx, user)
	})
	if err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		err := c.Get(ctx, client.ObjectKey{Name: nsName}, &corev1.Namespace{})
		return err == nil, client.IgnoreNotFound(err)
	}); err != nil {
		t.Fatalf("wait for User namespace %s: %v", nsName, err)
	}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Namespace: nsName, Name: "smoke"},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:          subject,
			Profile:        os.Getenv("AGENTFARM_E2E_PROFILE"),
			DeletionPolicy: agentfarmv1alpha1.DeletionPolicyDelete,
		},
	}
	if kennel.Spec.Profile == "" {
		kennel.Spec.Profile = "default"
	}
	if err := c.Create(ctx, kennel); err != nil {
		t.Fatalf("create Kennel: %v", err)
	}
	if err := c.Delete(ctx, kennel); err != nil {
		t.Fatalf("delete Kennel: %v", err)
	}
	if err := wait.PollUntilContextTimeout(ctx, time.Second, 2*time.Minute, true, func(ctx context.Context) (bool, error) {
		err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel)
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	}); err != nil {
		t.Fatalf("wait for Kennel deletion: %v", err)
	}
}
