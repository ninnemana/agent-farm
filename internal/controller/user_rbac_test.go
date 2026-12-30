package controller

import (
	"testing"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func TestUserReconcilerRBACNetworkAndFinalizer(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	c := testClient(t, user)
	r := &UserReconciler{
		Client:                      c,
		EnableTenantRBAC:            true,
		EnableInternalNetworkPolicy: true,
	}

	// Reconcile 1: adds finalizer and creates Namespace.
	reconcileAndRead(t, ctx, r, c, user)
	if !controllerutil.ContainsFinalizer(user, UserFinalizer) {
		t.Fatal("expected UserFinalizer to be added")
	}
	ns := &corev1.Namespace{}
	if err := c.Get(ctx, client.ObjectKey{Name: user.Name}, ns); err != nil {
		t.Fatal(err)
	}
	ns.Status.Phase = corev1.NamespaceActive
	if err := c.Status().Update(ctx, ns); err != nil {
		t.Fatal(err)
	}

	// Reconcile 2: provisions tenant RBAC, team-lead RBAC, internal NetworkPolicy, marks Ready.
	reconcileAndRead(t, ctx, r, c, user)
	if !meta.IsStatusConditionTrue(user.Status.Conditions, "Ready") {
		t.Fatalf("expected User Ready=True, got %+v", user.Status.Conditions)
	}

	tenantRole := &rbacv1.Role{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: TenantRoleName}, tenantRole); err != nil {
		t.Fatal(err)
	}
	for _, rule := range tenantRole.Rules {
		for _, res := range rule.Resources {
			if res == "secrets" {
				t.Fatal("tenant Role must never grant access to secrets")
			}
		}
	}
	leadBinding := &rbacv1.RoleBinding{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: TeamLeadRoleName}, leadBinding); err != nil {
		t.Fatal(err)
	}
	if len(leadBinding.Subjects) != 1 || leadBinding.Subjects[0].Name != TeamLeadGroupPrefix+"dev" {
		t.Fatalf("unexpected team-lead binding subjects: %+v", leadBinding.Subjects)
	}

	internalPolicy := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: InternalAllowPolicyName}, internalPolicy); err != nil {
		t.Fatal(err)
	}
	if len(internalPolicy.Spec.Ingress) != 1 || len(internalPolicy.Spec.Egress) != 2 {
		t.Fatalf("unexpected internal allow policy: %+v", internalPolicy.Spec)
	}

	// Removing team deletes the team-lead RoleBinding.
	user.Spec.Team = ""
	if err := c.Update(ctx, user); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, user)
	if err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: TeamLeadRoleName}, leadBinding); !apierrors.IsNotFound(err) {
		t.Fatalf("expected team-lead RoleBinding to be deleted, got %v", err)
	}

	// Add a Kennel in the namespace, then delete User:
	// First reconcile deletes the Kennel, next deletes the Namespace, next removes finalizer.
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: "work"},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "dev"},
	}
	if err := c.Create(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, user); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); !apierrors.IsNotFound(err) {
		t.Fatalf("expected User deletion to delete Kennel, got %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKey{Name: user.Name}, ns); !apierrors.IsNotFound(err) {
		t.Fatalf("expected User deletion to delete Namespace, got %v", err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); !apierrors.IsNotFound(err) {
		t.Fatalf("expected User to be removed after finalizer cleanup, got %v", err)
	}
}
