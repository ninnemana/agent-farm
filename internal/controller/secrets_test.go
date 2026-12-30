package controller

import (
	"testing"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestUserReconcilerSecretStoreLifecycle(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	c := testClient(t, user)
	r := &UserReconciler{Client: c, EnableESO: true}

	reconcileAndRead(t, ctx, r, c, user)
	userOwnedNS := &corev1.Namespace{}
	if err := c.Get(ctx, client.ObjectKey{Name: user.Name}, userOwnedNS); err != nil {
		t.Fatal(err)
	}
	userOwnedNS.Status.Phase = corev1.NamespaceActive
	if err := c.Status().Update(ctx, userOwnedNS); err != nil {
		t.Fatal(err)
	}

	// Missing UserCredentials Secret -> requeue with CredentialsSecretNotFound.
	res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter != pendingRetry {
		t.Fatalf("expected requeue after %s, got %s", pendingRetry, res.RequeueAfter)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(user.Status.Conditions, SecretStoreReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "CredentialsSecretNotFound" {
		t.Fatalf("unexpected SecretStoreReady condition: %+v", cond)
	}

	// Invalid UserCredentials Secret (missing keys) -> CredentialsSecretInvalid.
	creds := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: DefaultSecretStoreName},
		Data:       map[string][]byte{SecretKeyProjectID: []byte("my-proj")},
	}
	if err := c.Create(ctx, creds); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, user)
	cond = meta.FindStatusCondition(user.Status.Conditions, SecretStoreReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "CredentialsSecretInvalid" {
		t.Fatalf("unexpected SecretStoreReady condition for invalid secret: %+v", cond)
	}

	// Valid UserCredentials Secret -> SecretStore created and owned by User.
	creds.Data[SecretKeyCredentials] = []byte(`{"type":"service_account"}`)
	if err := c.Update(ctx, creds); err != nil {
		t.Fatal(err)
	}
	res, err = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)})
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue once SecretStore is configured, got %s", res.RequeueAfter)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
		t.Fatal(err)
	}
	cond = meta.FindStatusCondition(user.Status.Conditions, SecretStoreReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "SecretStoreConfigured" {
		t.Fatalf("unexpected SecretStoreReady condition: %+v", cond)
	}
	store := secretStoreObject(user.Name, DefaultSecretStoreName)
	if err := c.Get(ctx, client.ObjectKeyFromObject(store), store); err != nil {
		t.Fatal(err)
	}
	if !controlledBy(store, user, "User") {
		t.Fatal("SecretStore is not owned by User")
	}
	projectID, found, err := unstructured.NestedString(store.Object, "spec", "provider", "gcpsm", "projectID")
	if err != nil || !found || projectID != "my-proj" {
		t.Fatalf("unexpected SecretStore gcpsm projectID: %q (found=%v err=%v)", projectID, found, err)
	}
	refKey, found, err := unstructured.NestedString(store.Object, "spec", "provider", "gcpsm", "auth", "secretRef", "secretAccessCredentialsSecretRef", "key")
	if err != nil || !found || refKey != SecretKeyCredentials {
		t.Fatalf("unexpected SecretStore credentials key: %q (found=%v err=%v)", refKey, found, err)
	}
}

func TestUserReconcilerRejectsForeignSecretStore(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	c := testClient(t, user)
	r := &UserReconciler{Client: c, EnableESO: true}
	reconcileAndRead(t, ctx, r, c, user)
	ns := &corev1.Namespace{}
	if err := c.Get(ctx, client.ObjectKey{Name: user.Name}, ns); err != nil {
		t.Fatal(err)
	}
	ns.Status.Phase = corev1.NamespaceActive
	if err := c.Status().Update(ctx, ns); err != nil {
		t.Fatal(err)
	}
	creds := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: DefaultSecretStoreName},
		Data: map[string][]byte{
			SecretKeyProjectID:   []byte("my-proj"),
			SecretKeyCredentials: []byte(`{"type":"service_account"}`),
		},
	}
	foreign := secretStoreObject(user.Name, DefaultSecretStoreName)
	foreign.Object["spec"] = map[string]any{}
	if err := c.Create(ctx, creds); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)}); err == nil {
		t.Fatal("expected SecretStore ownership conflict error")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(user.Status.Conditions, SecretStoreReadyCondition)
	if cond == nil || cond.Reason != "SecretStoreOwnershipConflict" {
		t.Fatalf("expected SecretStoreOwnershipConflict, got %+v", cond)
	}
}

func TestKennelExternalSecretLifecycleAndTeamChange(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:     user.Spec.Subject,
			Profile:   "profile",
			RequestID: "req-123",
			Credentials: &agentfarmv1alpha1.CredentialsSpec{
				MCPServerNames: []string{"github", "linear"},
			},
		},
	}
	c := testClient(t, user, llmNS, kennel)
	r := &KennelReconciler{Client: c, EnableESO: true}

	// Reconcile 1: creates ExternalSecret and reports WaitingForSync.
	reconcileAndRead(t, ctx, r, c, kennel)
	cond := meta.FindStatusCondition(kennel.Status.Conditions, CredentialsSyncedCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "WaitingForSync" {
		t.Fatalf("unexpected CredentialsSynced condition: %+v", cond)
	}
	if kennel.Status.CredentialsSecretRef != nil {
		t.Fatalf("expected nil CredentialsSecretRef before sync, got %+v", kennel.Status.CredentialsSecretRef)
	}

	es := externalSecretObject(kennel.Namespace, externalSecretNameForKennel(kennel.Name))
	if err := c.Get(ctx, client.ObjectKeyFromObject(es), es); err != nil {
		t.Fatal(err)
	}
	if !controlledBy(es, kennel, "Kennel") {
		t.Fatal("ExternalSecret is not owned by Kennel")
	}
	if es.GetAnnotations()[MCPServersAnnotation] != "github,linear" || es.GetAnnotations()[RequestIDAnnotation] != "req-123" {
		t.Fatalf("unexpected ExternalSecret annotations: %v", es.GetAnnotations())
	}
	wantKey := "teams/dev/users/" + user.Name[2:] + "/mcp"
	dataFrom, _, _ := unstructured.NestedSlice(es.Object, "spec", "dataFrom")
	if got := dataFrom[0].(map[string]any)["extract"].(map[string]any)["key"]; got != wantKey {
		t.Fatalf("dataFrom extract key = %q, want %q", got, wantKey)
	}

	// Simulate ESO reporting SecretSynced.
	if err := unstructured.SetNestedSlice(es.Object, []any{
		map[string]any{"type": "Ready", "status": "True", "reason": "SecretSynced"},
	}, "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(ctx, es); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	cond = meta.FindStatusCondition(kennel.Status.Conditions, CredentialsSyncedCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "SecretSynced" {
		t.Fatalf("expected CredentialsSynced=True, got %+v", cond)
	}
	if kennel.Status.CredentialsSecretRef == nil || kennel.Status.CredentialsSecretRef.Name != es.GetName() {
		t.Fatalf("unexpected CredentialsSecretRef: %+v", kennel.Status.CredentialsSecretRef)
	}

	// Team change updates ExternalSecret path and resets CredentialsSynced to WaitingForSync.
	user.Spec.Team = "platform"
	if err := c.Update(ctx, user); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	if err := c.Get(ctx, client.ObjectKeyFromObject(es), es); err != nil {
		t.Fatal(err)
	}
	wantKey = "teams/platform/users/" + user.Name[2:] + "/mcp"
	dataFrom, _, _ = unstructured.NestedSlice(es.Object, "spec", "dataFrom")
	if got := dataFrom[0].(map[string]any)["extract"].(map[string]any)["key"]; got != wantKey {
		t.Fatalf("updated dataFrom extract key = %q, want %q", got, wantKey)
	}
	cond = meta.FindStatusCondition(kennel.Status.Conditions, CredentialsSyncedCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "WaitingForSync" {
		t.Fatalf("expected WaitingForSync after backend path update, got %+v", cond)
	}

	// Deleting the Kennel runs cleanup and deletes the ExternalSecret.
	if err := c.Delete(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(es), es); !apierrors.IsNotFound(err) {
		t.Fatalf("expected ExternalSecret to be deleted, got %v", err)
	}
}

func TestKennelExternalSecretDisabledOrConflict(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:       user.Spec.Subject,
			Profile:     "profile",
			Credentials: &agentfarmv1alpha1.CredentialsSpec{},
		},
	}

	// Disabled ESO sets ExternalSecretsNotConfigured without error.
	c := testClient(t, user, kennel)
	r := &KennelReconciler{Client: c, EnableESO: false}
	reconcileAndRead(t, ctx, r, c, kennel)
	cond := meta.FindStatusCondition(kennel.Status.Conditions, CredentialsSyncedCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "ExternalSecretsNotConfigured" {
		t.Fatalf("expected ExternalSecretsNotConfigured, got %+v", cond)
	}

	// Foreign ExternalSecret causes CredentialsOwnershipConflict error and does not adopt it.
	foreign := externalSecretObject(kennel.Namespace, externalSecretNameForKennel(kennel.Name))
	foreign.Object["spec"] = map[string]any{}
	if err := c.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	r.EnableESO = true
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)})
	if err == nil {
		t.Fatal("expected ownership conflict error")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); err != nil {
		t.Fatal(err)
	}
	cond = meta.FindStatusCondition(kennel.Status.Conditions, CredentialsSyncedCondition)
	if cond == nil || cond.Reason != "CredentialsOwnershipConflict" {
		t.Fatalf("expected CredentialsOwnershipConflict, got %+v", cond)
	}

	// Cleanup must not delete the foreign ExternalSecret.
	if err := r.deleteExternalSecret(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(foreign), foreign); err != nil {
		t.Fatalf("foreign ExternalSecret should not be deleted: %v", err)
	}
}

func TestKennelRejectsTenantCredentialsSourceOverrides(t *testing.T) {
	for _, tc := range []struct {
		name  string
		creds *agentfarmv1alpha1.CredentialsSpec
	}{
		{
			name:  "custom backendPath",
			creds: &agentfarmv1alpha1.CredentialsSpec{BackendPath: "teams/other/users/victim/mcp"},
		},
		{
			name:  "custom secretRef",
			creds: &agentfarmv1alpha1.CredentialsSpec{SecretRef: "other-secret-store"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			user := testUser()
			llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
			kennel := &agentfarmv1alpha1.Kennel{
				ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
				Spec: agentfarmv1alpha1.KennelSpec{
					Owner:       user.Spec.Subject,
					Profile:     "profile",
					Credentials: tc.creds,
				},
			}
			c := testClient(t, user, llmNS, kennel)
			r := &KennelReconciler{Client: c, EnableESO: true}
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}); err != nil {
				t.Fatalf("expected permanent InvalidCredentialsSource status without backoff error, got %v", err)
			}
			if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); err != nil {
				t.Fatal(err)
			}
			cond := meta.FindStatusCondition(kennel.Status.Conditions, CredentialsSyncedCondition)
			if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidCredentialsSource" {
				t.Fatalf("expected InvalidCredentialsSource condition, got %+v", cond)
			}
			if kennel.Status.Phase != agentfarmv1alpha1.KennelPhaseFailed {
				t.Fatalf("expected Failed phase, got %s", kennel.Status.Phase)
			}
			es := externalSecretObject(kennel.Namespace, externalSecretNameForKennel(kennel.Name))
			if err := c.Get(ctx, client.ObjectKeyFromObject(es), es); !apierrors.IsNotFound(err) {
				t.Fatalf("expected no ExternalSecret to be created, got %v", err)
			}
		})
	}
}
