package controller

import (
	"bytes"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func TestGatewayKeyProvisionReuseRotateAndCleanup(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:     user.Spec.Subject,
			Profile:   "dev-profile",
			RequestID: "req-abc",
		},
	}
	c := testClient(t, user, llmNS, kennel)
	r := &KennelReconciler{Client: c, rand: bytes.NewReader(bytes.Repeat([]byte{0x42}, 128))}

	reconcileAndRead(t, ctx, r, c, kennel)
	if !controllerutil.ContainsFinalizer(kennel, KennelFinalizer) {
		t.Fatal("expected KennelFinalizer to be added")
	}
	cond := meta.FindStatusCondition(kennel.Status.Conditions, GatewayKeyReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "GatewayKeyProvisioned" {
		t.Fatalf("unexpected GatewayKeyReady condition: %+v", cond)
	}
	secretName := gatewayKeySecretName(kennel.Name)
	cmName := gatewayKeyConfigMapName(kennel.Namespace, kennel.Name)
	if kennel.Status.GatewayKeySecretRef == nil || kennel.Status.GatewayKeySecretRef.Name != secretName {
		t.Fatalf("unexpected GatewayKeySecretRef: %+v", kennel.Status.GatewayKeySecretRef)
	}
	if kennel.Status.GatewayKeyConfigMapRef == nil || kennel.Status.GatewayKeyConfigMapRef.Name != cmName {
		t.Fatalf("unexpected GatewayKeyConfigMapRef: %+v", kennel.Status.GatewayKeyConfigMapRef)
	}

	secret := &corev1.Secret{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: kennel.Namespace, Name: secretName}, secret); err != nil {
		t.Fatal(err)
	}
	if !controlledBy(secret, kennel, "Kennel") {
		t.Fatal("gateway-key Secret is not owned by Kennel")
	}
	rawKey1 := string(secret.Data[GatewayKeySecretField])
	if !strings.HasPrefix(rawKey1, GatewayKeyPrefix) {
		t.Fatalf("unexpected key format: %q", rawKey1)
	}

	cm := &corev1.ConfigMap{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: LLMNamespace, Name: cmName}, cm); err != nil {
		t.Fatal(err)
	}
	if cm.Labels[GatewayKeyLabel] != "true" || cm.Labels[kennelUIDLabel] != string(kennel.UID) {
		t.Fatalf("unexpected ConfigMap labels: %v", cm.Labels)
	}
	if len(cm.OwnerReferences) != 0 {
		t.Fatal("cross-namespace llm ConfigMap must not have owner references")
	}
	if _, hasRaw := cm.Data[GatewayKeySecretField]; hasRaw {
		t.Fatal("llm ConfigMap must never store the raw gateway key")
	}
	if !strings.HasPrefix(cm.Data["keyHash"], "sha256:") || cm.Data["keyHash"] != hashGatewayKey(rawKey1) || cm.Data["owner"] != user.Spec.Subject || cm.Data["team"] != "dev" ||
		cm.Data["profile"] != "dev-profile" || cm.Data["sandbox"] != "work" || cm.Data["kind"] != "sandbox" {
		t.Fatalf("unexpected ConfigMap data: %v", cm.Data)
	}

	// Re-reconciling must keep the exact same key (no rotation when owner/team unchanged).
	r.rand = bytes.NewReader(bytes.Repeat([]byte{0x99}, 128))
	reconcileAndRead(t, ctx, r, c, kennel)
	if err := c.Get(ctx, client.ObjectKeyFromObject(secret), secret); err != nil {
		t.Fatal(err)
	}
	if string(secret.Data[GatewayKeySecretField]) != rawKey1 {
		t.Fatal("gateway key rotated unexpectedly without owner/team change")
	}

	// Deleting the llm ConfigMap repairs it using the existing Secret key (no rotation).
	if err := c.Delete(ctx, cm); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	if err := c.Get(ctx, client.ObjectKey{Namespace: LLMNamespace, Name: cmName}, cm); err != nil {
		t.Fatal(err)
	}
	if cm.Data["keyHash"] != hashGatewayKey(rawKey1) {
		t.Fatal("ConfigMap drift repair rotated the key instead of reusing Secret")
	}

	// Changing User.Spec.Team rotates the key and updates both Secret and ConfigMap.
	user.Spec.Team = "security"
	if err := c.Update(ctx, user); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	if err := c.Get(ctx, client.ObjectKeyFromObject(secret), secret); err != nil {
		t.Fatal(err)
	}
	rawKey2 := string(secret.Data[GatewayKeySecretField])
	if rawKey2 == rawKey1 {
		t.Fatal("expected gateway key rotation on team change")
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: LLMNamespace, Name: cmName}, cm); err != nil {
		t.Fatal(err)
	}
	if cm.Data["keyHash"] != hashGatewayKey(rawKey2) || cm.Data["team"] != "security" {
		t.Fatalf("ConfigMap did not reflect rotated key/team: %v", cm.Data)
	}

	// Deleting the Kennel removes ConfigMap, Secret, and finalizer, completing deletion.
	if err := c.Delete(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: LLMNamespace, Name: cmName}, cm); !apierrors.IsNotFound(err) {
		t.Fatalf("expected llm ConfigMap to be deleted, got %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(secret), secret); !apierrors.IsNotFound(err) {
		t.Fatalf("expected gateway-key Secret to be deleted, got %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); !apierrors.IsNotFound(err) {
		t.Fatalf("expected Kennel to be deleted after finalizer removal, got %v", err)
	}
}

func TestGatewayKeyMissingNamespaceAndOwnershipConflict(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "profile"},
	}

	// Missing llm namespace -> LLMNamespaceNotFound.
	c := testClient(t, user, kennel)
	r := &KennelReconciler{Client: c}
	reconcileAndRead(t, ctx, r, c, kennel)
	cond := meta.FindStatusCondition(kennel.Status.Conditions, GatewayKeyReadyCondition)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "LLMNamespaceNotFound" {
		t.Fatalf("expected LLMNamespaceNotFound, got %+v", cond)
	}

	// Create llm namespace and a foreign ConfigMap with a different kennel-uid.
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	foreignCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: LLMNamespace,
			Name:      gatewayKeyConfigMapName(kennel.Namespace, kennel.Name),
			Labels:    map[string]string{kennelUIDLabel: "someone-else"},
		},
	}
	if err := c.Create(ctx, llmNS); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, foreignCM); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}); err == nil {
		t.Fatal("expected ownership conflict on foreign llm ConfigMap")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); err != nil {
		t.Fatal(err)
	}
	cond = meta.FindStatusCondition(kennel.Status.Conditions, GatewayKeyReadyCondition)
	if cond == nil || cond.Reason != "GatewayKeyOwnershipConflict" {
		t.Fatalf("expected GatewayKeyOwnershipConflict, got %+v", cond)
	}

	// Cleanup must NOT delete the foreign ConfigMap.
	if err := r.deleteGatewayKey(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(foreignCM), foreignCM); err != nil {
		t.Fatalf("foreign llm ConfigMap should not be deleted: %v", err)
	}
}

func TestKennelForceDeleteBypassesCleanup(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "work",
			Namespace:   user.Name,
			UID:         "kennel-uid",
			Annotations: map[string]string{ForceAnnotation: "true"},
			Finalizers:  []string{KennelFinalizer},
		},
		Spec: agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "profile"},
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: LLMNamespace,
			Name:      gatewayKeyConfigMapName(kennel.Namespace, kennel.Name),
			Labels:    map[string]string{kennelUIDLabel: string(kennel.UID)},
		},
	}
	c := testClient(t, user, llmNS, kennel, cm)
	r := &KennelReconciler{Client: c, now: func() time.Time { return now }}
	if err := c.Delete(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); !apierrors.IsNotFound(err) {
		t.Fatalf("expected forced Kennel deletion to remove finalizer, got %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(cm), cm); err != nil {
		t.Fatalf("expected force deletion to skip llm ConfigMap cleanup, got %v", err)
	}
}

func TestGatewayKeyEmptyUIDDoesNotAdoptOrDeleteUnlabeledConfigMap(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name}, // empty UID
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "profile"},
	}
	unlabeledCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: LLMNamespace,
			Name:      gatewayKeyConfigMapName(kennel.Namespace, kennel.Name),
		},
	}
	c := testClient(t, user, llmNS, kennel, unlabeledCM)
	r := &KennelReconciler{Client: c}

	if _, err := r.ensureGatewayKey(ctx, kennel, user); err == nil {
		t.Fatal("expected ownership conflict when Kennel UID is empty and ConfigMap exists")
	}
	if err := r.deleteGatewayKey(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(unlabeledCM), unlabeledCM); err != nil {
		t.Fatalf("unlabeled llm ConfigMap must not be deleted by empty-UID Kennel: %v", err)
	}
}
