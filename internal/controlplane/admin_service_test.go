package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestAdminService_FailClosedRBAC(t *testing.T) {
	ctx := context.Background()
	svc, _, _ := newTestService(t)

	// Empty AdminGroups ALWAYS fails closed even if caller has groups.
	callerWithGroups := Caller{Subject: "okta|alice", Email: "alice@example.com", Groups: []string{"platform-admins", "team-leads:platform"}}
	if svc.IsAdmin(callerWithGroups) {
		t.Fatal("IsAdmin must be false when AdminGroups is empty")
	}
	if _, err := svc.ListTeams(ctx, callerWithGroups); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("ListTeams with empty AdminGroups err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.ListUsers(ctx, callerWithGroups); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("ListUsers with empty AdminGroups err = %v, want ErrPermissionDenied", err)
	}

	// Configured AdminGroups still rejects non-members (e.g., Team Leads).
	svc.AdminGroups = []string{"platform-admins"}
	teamLead := Caller{Subject: "okta|lead", Email: "lead@example.com", Groups: []string{"team-leads:platform"}}
	if svc.IsAdmin(teamLead) {
		t.Fatal("Team Lead must not be treated as platform admin")
	}
	if _, err := svc.UpdateTeam(ctx, teamLead, "platform", UpdateTeamRequest{}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("UpdateTeam as non-admin err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.DeleteUser(ctx, teamLead, "u-123", true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("DeleteUser as non-admin err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.ForceDeleteUser(ctx, teamLead, "u-123", true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("ForceDeleteUser as non-admin err = %v, want ErrPermissionDenied", err)
	}
}

func TestAdminService_TeamsAndUsersLifecycle(t *testing.T) {
	ctx := context.Background()
	admin := Caller{Subject: "okta|admin", Email: "admin@example.com", Groups: []string{"platform-admins"}}
	aliceNS := identity.NamespaceForSubject("okta|alice")
	bobNS := identity.NamespaceForSubject("okta|bob")
	delTime := metav1.NewTime(time.Now().UTC().Add(-90 * time.Second))

	teamCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "team-platform",
			Namespace: AdminSystemNamespace,
			Labels:    map[string]string{TeamResourceLabelKey: TeamResourceLabelValue},
		},
		Data: map[string]string{
			"name":        "platform",
			"members":     `["alice@example.com"]`,
			"leadGroups":  `["team-leads:platform"]`,
			"budgetNotes": "5 sandboxes/user",
		},
	}
	unrelatedCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "not-a-team",
			Namespace: AdminSystemNamespace,
		},
		Data: map[string]string{"foo": "bar"},
	}

	userAlice := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: aliceNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|alice", Email: "alice@example.com", DisplayName: "Alice", Team: "platform"},
		Status:     agentfarmv1alpha1.UserStatus{Namespace: aliceNS},
	}
	userBobTerminating := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{
			Name:              bobNS,
			DeletionTimestamp: &delTime,
			Finalizers:        []string{"control-plane.agentfarm.dev/user-cleanup"},
		},
		Spec: agentfarmv1alpha1.UserSpec{Subject: "okta|bob", Email: "bob@example.com", DisplayName: "Bob", Team: "platform"},
		Status: agentfarmv1alpha1.UserStatus{
			Namespace: bobNS,
			Conditions: []metav1.Condition{
				{Type: "NamespaceTerminating", Status: metav1.ConditionTrue, Reason: "WaitingForKennels", LastTransitionTime: delTime},
			},
		},
	}
	nsBob := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:              bobNS,
			DeletionTimestamp: &delTime,
			Finalizers:        []string{"kubernetes"},
		},
	}
	kennelBob := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "stuck-box",
			Namespace:         bobNS,
			DeletionTimestamp: &delTime,
			Finalizers:        []string{"control-plane.agentfarm.dev/kennel-cleanup"},
		},
		Spec:   agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: "okta|bob"},
		Status: agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseDeleting},
	}

	svc, cl, _ := newTestService(t, teamCM, unrelatedCM, userAlice, userBobTerminating, nsBob, kennelBob)
	svc.AdminGroups = []string{"platform-admins"}

	// ListTeams returns only ConfigMaps labeled agentfarm.dev/resource=team.
	teams, err := svc.ListTeams(ctx, admin)
	if err != nil {
		t.Fatalf("ListTeams: %v", err)
	}
	if len(teams) != 1 || teams[0].Name != "platform" || len(teams[0].Members) != 1 {
		t.Fatalf("unexpected teams: %+v", teams)
	}

	// UpdateTeam patches members, leadGroups, budgetNotes.
	updated, err := svc.UpdateTeam(ctx, admin, "platform", UpdateTeamRequest{
		Members:     []string{"alice@example.com", "carol@example.com"},
		LeadGroups:  []string{"team-leads:platform", "team-leads:sre"},
		BudgetNotes: "10 sandboxes/user",
	})
	if err != nil {
		t.Fatalf("UpdateTeam: %v", err)
	}
	if len(updated.Members) != 2 || len(updated.LeadGroups) != 2 || updated.BudgetNotes != "10 sandboxes/user" {
		t.Fatalf("unexpected updated team: %+v", updated)
	}
	if _, err := svc.UpdateTeam(ctx, admin, "not-a-team", UpdateTeamRequest{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateTeam on unlabeled ConfigMap err = %v, want ErrNotFound", err)
	}

	// ListUsers surfaces blocking Kennels, finalizers, and terminatingSeconds.
	users, err := svc.ListUsers(ctx, admin)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("len(users) = %d, want 2", len(users))
	}
	var bobSummary AdminUserSummary
	for _, u := range users {
		if u.Namespace == bobNS {
			bobSummary = u
		}
	}
	if bobSummary.TerminatingSeconds < 80 || len(bobSummary.BlockingKennels) != 1 || bobSummary.BlockingKennels[0] != "stuck-box" {
		t.Fatalf("unexpected bob termination summary: %+v", bobSummary)
	}
	if len(bobSummary.BlockingFinalizers) < 2 {
		t.Fatalf("expected blocking finalizers on bob, got %+v", bobSummary.BlockingFinalizers)
	}

	// DeleteUser dryRun=true does not delete Alice.
	dryResp, err := svc.DeleteUser(ctx, admin, aliceNS, true)
	if err != nil || dryResp.Status != "dry-run" || len(dryResp.ImpactedResources) < 2 {
		t.Fatalf("DeleteUser dry-run = %+v, err = %v", dryResp, err)
	}
	var checkAlice agentfarmv1alpha1.User
	if err := cl.Get(ctx, types.NamespacedName{Name: aliceNS}, &checkAlice); err != nil {
		t.Fatalf("Alice should still exist after dry-run: %v", err)
	}

	// DeleteUser dryRun=false deletes Alice.
	delResp, err := svc.DeleteUser(ctx, admin, aliceNS, false)
	if err != nil || delResp.Status != "deleting" {
		t.Fatalf("DeleteUser real = %+v, err = %v", delResp, err)
	}

	// ForceDeleteUser requires acknowledgeOrphans == true.
	if _, err := svc.ForceDeleteUser(ctx, admin, bobNS, false); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("ForceDeleteUser without ack err = %v, want ErrInvalidArgument", err)
	}

	// ForceDeleteUser annotates blocking Kennels and User with agentfarm.dev/force="true".
	forceResp, err := svc.ForceDeleteUser(ctx, admin, bobNS, true)
	if err != nil {
		t.Fatalf("ForceDeleteUser: %v", err)
	}
	if forceResp.Status != "force-deleting" || len(forceResp.OrphanedResources) < 2 || forceResp.AuditEventRef == "" {
		t.Fatalf("unexpected forceResp: %+v", forceResp)
	}

	var updatedBob agentfarmv1alpha1.User
	if err := cl.Get(ctx, types.NamespacedName{Name: bobNS}, &updatedBob); err != nil {
		t.Fatalf("get bob after force-delete: %v", err)
	}
	if updatedBob.Annotations[ForceAnnotation] != "true" {
		t.Fatalf("User annotation %s = %q, want \"true\"", ForceAnnotation, updatedBob.Annotations[ForceAnnotation])
	}

	var updatedKennel agentfarmv1alpha1.Kennel
	if err := cl.Get(ctx, types.NamespacedName{Namespace: bobNS, Name: "stuck-box"}, &updatedKennel); err != nil {
		t.Fatalf("get kennel after force-delete: %v", err)
	}
	if updatedKennel.Annotations[ForceAnnotation] != "true" {
		t.Fatalf("Kennel annotation %s = %q, want \"true\"", ForceAnnotation, updatedKennel.Annotations[ForceAnnotation])
	}

	// GetUser sets IsAdmin=true for admin callers and false for regular users.
	userAdmin := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: identity.NamespaceForSubject(admin.Subject)},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: admin.Subject, Email: admin.Email},
	}
	if err := cl.Create(ctx, userAdmin); err != nil {
		t.Fatalf("create admin user: %v", err)
	}
	meResp, err := svc.GetUser(ctx, admin)
	if err != nil || !meResp.IsAdmin {
		t.Fatalf("GetUser admin = %+v, err = %v", meResp, err)
	}
}

func TestAdminService_UpdateTeamPreservesCanonicalDataName(t *testing.T) {
	ctx := context.Background()
	admin := Caller{Subject: "okta|admin", Email: "admin@example.com", Groups: []string{"platform-admins"}}

	teamCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "team-platform",
			Namespace: AdminSystemNamespace,
			Labels:    map[string]string{TeamResourceLabelKey: TeamResourceLabelValue},
		},
		Data: map[string]string{
			"name":        "platform",
			"members":     `["alice@example.com"]`,
			"leadGroups":  `["team-leads:platform"]`,
			"budgetNotes": "initial",
		},
	}

	svc, cl, _ := newTestService(t, teamCM)
	svc.AdminGroups = []string{"platform-admins"}

	// Updating by ConfigMap name ("team-platform") must preserve canonical Data["name"] ("platform").
	updated, err := svc.UpdateTeam(ctx, admin, "team-platform", UpdateTeamRequest{
		Members:     []string{"alice@example.com", "bob@example.com"},
		LeadGroups:  []string{"team-leads:platform"},
		BudgetNotes: "updated",
	})
	if err != nil {
		t.Fatalf("UpdateTeam(team-platform): %v", err)
	}
	if updated.Name != "platform" {
		t.Fatalf("updated.Name = %q, want platform", updated.Name)
	}

	var stored corev1.ConfigMap
	if err := cl.Get(ctx, types.NamespacedName{Namespace: AdminSystemNamespace, Name: "team-platform"}, &stored); err != nil {
		t.Fatalf("get stored ConfigMap: %v", err)
	}
	if stored.Data["name"] != "platform" {
		t.Fatalf("stored.Data[\"name\"] = %q, want platform (must not overwrite to team-platform)", stored.Data["name"])
	}
}

func TestAdminService_ForceDeleteAuditEventErrorHandling(t *testing.T) {
	ctx := context.Background()
	admin := Caller{Subject: "okta|admin", Email: "admin@example.com", Groups: []string{"platform-admins"}}
	userNS := identity.NamespaceForSubject("okta|carol")

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}

	// Case 1: Event Create returns NotFound -> force-delete succeeds with empty AuditEventRef (never fabricates).
	user1 := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: userNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|carol", Email: "carol@example.com"},
		Status:     agentfarmv1alpha1.UserStatus{Namespace: userNS},
	}
	clNotFound := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(user1).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Event); ok {
					return apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, AdminSystemNamespace)
				}
				return c.Create(ctx, obj, opts...)
			},
		}).
		Build()

	svcNotFound := &Service{Client: clNotFound, AdminGroups: []string{"platform-admins"}}
	resp, err := svcNotFound.ForceDeleteUser(ctx, admin, userNS, true)
	if err != nil {
		t.Fatalf("ForceDeleteUser with NotFound audit ns err = %v, want nil", err)
	}
	if resp.AuditEventRef != "" {
		t.Fatalf("AuditEventRef = %q, want empty when audit event was not persisted", resp.AuditEventRef)
	}

	// Case 2: Event Create returns Forbidden / unexpected error -> ForceDeleteUser returns an error.
	user2 := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: userNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|carol", Email: "carol@example.com"},
		Status:     agentfarmv1alpha1.UserStatus{Namespace: userNS},
	}
	clForbidden := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(user2).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Event); ok {
					return apierrors.NewForbidden(schema.GroupResource{Resource: "events"}, obj.GetName(), errors.New("denied"))
				}
				return c.Create(ctx, obj, opts...)
			},
		}).
		Build()

	svcForbidden := &Service{Client: clForbidden, AdminGroups: []string{"platform-admins"}}
	if _, err := svcForbidden.ForceDeleteUser(ctx, admin, userNS, true); err == nil {
		t.Fatal("ForceDeleteUser with Forbidden audit event create = nil, want error")
	}
}
