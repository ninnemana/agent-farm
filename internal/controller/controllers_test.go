package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func testClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme, networkingv1.AddToScheme, rbacv1.AddToScheme, agentfarmv1alpha1.AddToScheme, sandboxv1beta1.AddToScheme, extensionsv1beta1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).
		WithStatusSubresource(&agentfarmv1alpha1.Kennel{}, &agentfarmv1alpha1.User{}, &sandboxv1beta1.Sandbox{}).Build()
}

func testUser() *agentfarmv1alpha1.User {
	return &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: identity.NamespaceForSubject("a"), UID: "user-uid", Generation: 1},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "a", Team: "dev"},
	}
}

func TestKennelExpiry(t *testing.T) {
	created := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		elapsed time.Duration
		wait    time.Duration
		warning string
	}{
		{"new", 0, 11 * 24 * time.Hour, ""},
		{"three days", 11 * 24 * time.Hour, 24 * time.Hour, "KennelExpiresInThreeDays"},
		{"two days", 12 * 24 * time.Hour, 24 * time.Hour, "KennelExpiresInTwoDays"},
		{"one day", 13 * 24 * time.Hour, 24 * time.Hour, "KennelExpiresInOneDay"},
		{"elapsed", 14 * 24 * time.Hour, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kennel := &agentfarmv1alpha1.Kennel{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(created)}}
			deadline, wait, warning := kennelExpiry(kennel, created.Add(tc.elapsed))
			if deadline == nil || !deadline.Time.Equal(created.Add(defaultKennelTTL)) || wait != tc.wait || warning != tc.warning {
				t.Fatalf("deadline = %v, wait = %v, warning = %q", deadline, wait, warning)
			}
		})
	}
}

func TestKennelTTLUsesCurrentPolicy(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		policy  agentfarmv1alpha1.DeletionPolicy
		offset  time.Duration
		deleted bool
	}{
		{"delete expired", agentfarmv1alpha1.DeletionPolicyDelete, -time.Hour, true},
		{"retain expired", agentfarmv1alpha1.DeletionPolicyRetain, -time.Hour, false},
		{"extend deadline", agentfarmv1alpha1.DeletionPolicyDelete, 30 * 24 * time.Hour, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			user := testUser()
			deadline := metav1.NewTime(now.Add(tc.offset))
			kennel := &agentfarmv1alpha1.Kennel{
				ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid"},
				Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "missing", ShutdownTime: &deadline, DeletionPolicy: tc.policy},
			}
			c := testClient(t, user, kennel)
			r := &KennelReconciler{Client: c, now: func() time.Time { return now }}
			req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}
			if _, err := r.Reconcile(ctx, req); err != nil {
				t.Fatal(err)
			}
			err := c.Get(ctx, req.NamespacedName, kennel)
			if tc.deleted {
				if !apierrors.IsNotFound(err) {
					t.Fatalf("expected expired Kennel to be deleted, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.policy == agentfarmv1alpha1.DeletionPolicyRetain && kennel.Status.ExpiresAt != nil {
				t.Fatal("retained Kennel reports a deletion deadline")
			}
			if tc.policy == agentfarmv1alpha1.DeletionPolicyDelete && !deadline.Equal(kennel.Status.ExpiresAt) {
				t.Fatalf("override not reflected in status: %v", kennel.Status.ExpiresAt)
			}
		})
	}
}

func TestKennelObservesOnlyOwnedSandbox(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "profile"},
	}
	template := &extensionsv1beta1.SandboxTemplate{ObjectMeta: metav1.ObjectMeta{Name: "profile", Namespace: TemplateNamespace}}
	sandbox := &sandboxv1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: kennel.Name, Namespace: kennel.Namespace, Generation: 1},
		Status: sandboxv1beta1.SandboxStatus{Conditions: []metav1.Condition{{
			Type: "Ready", Status: metav1.ConditionTrue, ObservedGeneration: 1, Reason: "DependenciesReady",
		}}},
	}
	c := testClient(t, user, kennel, template, sandbox)
	r := &KennelReconciler{Client: c}
	reconcileAndRead(t, ctx, r, c, kennel)
	if kennel.Status.SandboxRef != nil || meta.FindStatusCondition(kennel.Status.Conditions, "Ready").Reason != "SandboxOwnershipConflict" {
		t.Fatalf("accepted foreign Sandbox: %+v", kennel.Status)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(sandbox), sandbox); err != nil {
		t.Fatal(err)
	}
	if err := controllerutil.SetControllerReference(kennel, sandbox, c.Scheme()); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	if kennel.Status.SandboxRef == nil || kennel.Status.SandboxRef.Name != sandbox.Name || !meta.IsStatusConditionTrue(kennel.Status.Conditions, "SandboxReady") {
		t.Fatalf("owned Sandbox not observed: %+v", kennel.Status)
	}
	if meta.IsStatusConditionTrue(kennel.Status.Conditions, "Ready") {
		t.Fatal("Kennel marked Ready without provisioning prerequisites")
	}
	rv := kennel.ResourceVersion
	reconcileAndRead(t, ctx, r, c, kennel)
	if kennel.ResourceVersion != rv {
		t.Fatal("stable Kennel status was rewritten")
	}
}

func TestUserReconcileNamespaceAndLimits(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	if want := "u-ca978112ca1bbdcafac231b39a23dc4d"; user.Name != want {
		t.Fatalf("namespaceForSubject(a) = %q, want %q", user.Name, want)
	}
	c := testClient(t, user)
	r := &UserReconciler{Client: c}
	reconcileAndRead(t, ctx, r, c, user)
	ns := &corev1.Namespace{}
	if err := c.Get(ctx, client.ObjectKey{Name: user.Name}, ns); err != nil {
		t.Fatal(err)
	}
	if !controlledBy(ns, user, "User") || ns.Labels[teamLabelPrefix+"dev"] != "true" {
		t.Fatalf("unexpected namespace metadata: %+v", ns.ObjectMeta)
	}
	ns.Status.Phase = corev1.NamespaceActive
	if err := c.Status().Update(ctx, ns); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, user)
	quota := &corev1.ResourceQuota{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: "agentfarm-quota"}, quota); err != nil {
		t.Fatal(err)
	}
	if got := quota.Spec.Hard["count/kennels.control-plane.agentfarm.dev"]; !got.Equal(resource.MustParse("3")) {
		t.Fatalf("Kennel quota = %v, want 3", got)
	}
	policy := &networkingv1.NetworkPolicy{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: "agentfarm-default-deny"}, policy); err != nil {
		t.Fatal(err)
	}
	if len(policy.Spec.PolicyTypes) != 2 || len(policy.Spec.Ingress) != 0 || len(policy.Spec.Egress) != 0 || !controlledBy(policy, user, "User") {
		t.Fatalf("unexpected default-deny policy: %+v", policy.Spec)
	}
	if user.Status.Namespace != ns.Name || meta.IsStatusConditionTrue(user.Status.Conditions, "Ready") {
		t.Fatalf("unexpected User status: %+v", user.Status)
	}
	user.Spec.Team = "infra"
	if err := c.Update(ctx, user); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, user)
	if err := c.Get(ctx, client.ObjectKeyFromObject(ns), ns); err != nil {
		t.Fatal(err)
	}
	if ns.Labels[teamLabelPrefix+"dev"] != "" || ns.Labels[teamLabelPrefix+"infra"] != "true" {
		t.Fatalf("team labels did not reconcile: %v", ns.Labels)
	}
}

func TestUserDoesNotAdoptExistingNamespace(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: user.Name}, Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive}}
	c := testClient(t, user, ns)
	r := &UserReconciler{Client: c}
	reconcileAndRead(t, ctx, r, c, user)
	if user.Status.Namespace != "" || meta.FindStatusCondition(user.Status.Conditions, "Ready").Reason != "NamespaceOwnershipConflict" {
		t.Fatalf("foreign namespace accepted: %+v", user.Status)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(ns), ns); err != nil {
		t.Fatal(err)
	}
	for label := range ns.Labels {
		if strings.HasPrefix(label, "agentfarm.dev/") {
			t.Fatalf("foreign namespace mutated: %v", ns.Labels)
		}
	}
}

func reconcileAndRead(t *testing.T, ctx context.Context, reconciler interface {
	Reconcile(context.Context, ctrl.Request) (ctrl.Result, error)
}, c client.Client, obj client.Object,
) {
	t.Helper()
	key := client.ObjectKeyFromObject(obj)
	if _, err := reconciler.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, obj); err != nil {
		t.Fatal(err)
	}
}
