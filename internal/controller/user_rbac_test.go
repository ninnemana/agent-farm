package controller

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8syaml "k8s.io/apimachinery/pkg/util/yaml"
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

func TestManagerRoleManifestRBACCompliance(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatalf("read config/rbac/role.yaml: %v", err)
	}
	var role rbacv1.ClusterRole
	if err := k8syaml.Unmarshal(raw, &role); err != nil {
		t.Fatalf("unmarshal ClusterRole: %v", err)
	}

	hasPerm := func(group, resource, verb string) bool {
		for _, rule := range role.Rules {
			if slices.Contains(rule.APIGroups, group) &&
				slices.Contains(rule.Resources, resource) &&
				slices.Contains(rule.Verbs, verb) {
				return true
			}
		}
		return false
	}

	// Verify no wildcards and no escalation/bind/impersonate verbs.
	for _, rule := range role.Rules {
		if slices.Contains(rule.APIGroups, "*") || slices.Contains(rule.Resources, "*") || slices.Contains(rule.Verbs, "*") {
			t.Fatalf("manager-role must not contain wildcard rules: %+v", rule)
		}
		for _, forbidden := range []string{"escalate", "bind", "impersonate"} {
			if slices.Contains(rule.Verbs, forbidden) {
				t.Fatalf("manager-role must not grant %q verb: %+v", forbidden, rule)
			}
		}
	}

	// Verify every rule granted by agentfarm-tenant and agentfarm-team-lead Roles is a subset of manager-role
	// (required by Kubernetes RBAC privilege-escalation rules) and never includes secrets.
	ctx := t.Context()
	user := testUser()
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: user.Name},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
	c := testClient(t, user, ns)
	if err := controllerutil.SetControllerReference(user, ns, c.Scheme()); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(ctx, ns); err != nil {
		t.Fatal(err)
	}
	r := &UserReconciler{Client: c, EnableTenantRBAC: true}
	if err := r.ensureTenantRBAC(ctx, user, user.Name); err != nil {
		t.Fatal(err)
	}
	for _, roleName := range []string{TenantRoleName, TeamLeadRoleName} {
		var generated rbacv1.Role
		if err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: roleName}, &generated); err != nil {
			t.Fatalf("get generated Role %s: %v", roleName, err)
		}
		for _, rule := range generated.Rules {
			for _, g := range rule.APIGroups {
				for _, res := range rule.Resources {
					if res == "secrets" {
						t.Fatalf("Role %s must never grant secrets access", roleName)
					}
					for _, verb := range rule.Verbs {
						if !hasPerm(g, res, verb) {
							t.Fatalf("manager-role missing (%q, %q, %q) required to create/update Role %s without RBAC escalation 403", g, res, verb, roleName)
						}
					}
				}
			}
		}
	}

	// Verify controller-required finalizer permissions and least-privilege restrictions on secrets/configmaps.
	if !hasPerm(agentfarmv1alpha1.GroupVersion.Group, "users", "patch") {
		t.Fatal("manager-role must grant patch on users for UserFinalizer management")
	}
	if !hasPerm(agentfarmv1alpha1.GroupVersion.Group, "kennels/finalizers", "update") {
		t.Fatal("manager-role must grant update on kennels/finalizers for Sandbox blockOwnerDeletion")
	}
	for _, res := range []string{"secrets", "configmaps"} {
		for _, verb := range []string{"list", "watch"} {
			if hasPerm("", res, verb) {
				t.Fatalf("manager-role should not grant cluster-wide %s on uncached %s", verb, res)
			}
		}
	}
}

func TestUserDeleteDoesNotTouchForeignNamespaceKennels(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	foreignNS := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: user.Name},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
	foreignKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: "foreign-work"},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "dev"},
	}
	c := testClient(t, user, foreignNS, foreignKennel)
	r := &UserReconciler{Client: c}

	// First reconcile adds finalizer and hits NamespaceOwnershipConflict.
	reconcileAndRead(t, ctx, r, c, user)
	if !controllerutil.ContainsFinalizer(user, UserFinalizer) {
		t.Fatal("expected UserFinalizer")
	}

	// Deleting the colliding User must NOT delete the foreign Kennel or foreign Namespace.
	if err := c.Delete(ctx, user); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); !apierrors.IsNotFound(err) {
		t.Fatalf("expected colliding User to be deleted cleanly, got %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(foreignKennel), foreignKennel); err != nil {
		t.Fatalf("foreign Kennel must not be deleted when User does not own namespace: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(foreignNS), foreignNS); err != nil {
		t.Fatalf("foreign Namespace must not be deleted: %v", err)
	}
}

func TestUserDeleteTimeoutAndForceAnnotation(t *testing.T) {
	ctx := t.Context()
	baseTime := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	t.Run("timeout records FinalizerTimeout condition", func(t *testing.T) {
		user := testUser()
		user.Finalizers = []string{UserFinalizer}
		ns := &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: user.Name, Finalizers: []string{"kubernetes"}},
			Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
		}
		c := testClient(t, user, ns)
		if err := controllerutil.SetControllerReference(user, ns, c.Scheme()); err != nil {
			t.Fatal(err)
		}
		if err := c.Update(ctx, ns); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(ctx, user); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
			t.Fatal(err)
		}
		r := &UserReconciler{
			Client: c,
			now:    func() time.Time { return user.DeletionTimestamp.Add(finalizerTimeout + time.Minute) },
		}
		res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)})
		if err != nil {
			t.Fatal(err)
		}
		if res.RequeueAfter == 0 {
			t.Fatal("expected requeue while namespace is still terminating")
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
			t.Fatal(err)
		}
		cond := meta.FindStatusCondition(user.Status.Conditions, "Ready")
		if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "FinalizerTimeout" {
			t.Fatalf("expected FinalizerTimeout condition, got %+v", cond)
		}
	})

	t.Run("force annotation bypasses cleanup", func(t *testing.T) {
		user := testUser()
		user.Annotations = map[string]string{ForceAnnotation: "true"}
		user.Finalizers = []string{UserFinalizer}
		ns := &corev1.Namespace{
			ObjectMeta: metav1.ObjectMeta{Name: user.Name},
			Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
		}
		c := testClient(t, user, ns)
		if err := controllerutil.SetControllerReference(user, ns, c.Scheme()); err != nil {
			t.Fatal(err)
		}
		if err := c.Update(ctx, ns); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(ctx, user); err != nil {
			t.Fatal(err)
		}
		r := &UserReconciler{Client: c, now: func() time.Time { return baseTime }}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)}); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); !apierrors.IsNotFound(err) {
			t.Fatalf("expected forced User deletion to remove finalizer, got %v", err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(ns), ns); err != nil {
			t.Fatalf("expected force deletion to skip namespace cleanup, got %v", err)
		}
	})
}
