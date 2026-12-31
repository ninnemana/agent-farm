package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestService_APIKeyLifecycle(t *testing.T) {
	svc, cl, _ := newTestService(t)
	ctx := context.Background()
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	bob := Caller{Subject: "okta|bob", Email: "bob@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)

	// 1. Empty list before ConfigMap exists.
	keys, err := svc.ListAPIKeys(ctx, alice)
	if err != nil {
		t.Fatalf("ListAPIKeys empty failed: %v", err)
	}
	if keys == nil || len(keys) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", keys)
	}

	// 2. Validation errors.
	if _, err := svc.CreateAPIKey(ctx, Caller{}, "my-key"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty subject err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.CreateAPIKey(ctx, alice, "   "); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty name err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.CreateAPIKey(ctx, alice, strings.Repeat("a", 65)); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("too long name err = %v, want ErrInvalidArgument", err)
	}

	// 3. Create API key returns af_k_ prefixed plaintext secret once.
	created, err := svc.CreateAPIKey(ctx, alice, "Zed Desktop")
	if err != nil {
		t.Fatalf("CreateAPIKey failed: %v", err)
	}
	if !strings.HasPrefix(created.Secret, APIKeyPrefix) {
		t.Fatalf("Secret %q missing prefix %q", created.Secret, APIKeyPrefix)
	}
	if len(created.Secret) <= len(APIKeyPrefix)+16 {
		t.Fatalf("Secret %q unexpectedly short", created.Secret)
	}
	if created.Key.ID == "" || created.Key.Name != "Zed Desktop" || created.Key.CreatedAt == "" {
		t.Fatalf("unexpected key metadata: %+v", created.Key)
	}
	if !strings.HasPrefix(created.Key.Prefix, APIKeyPrefix) || !strings.HasPrefix(created.Secret, created.Key.Prefix) || created.Key.Prefix == created.Secret {
		t.Fatalf("unexpected prefix %q for secret %q", created.Key.Prefix, created.Secret)
	}

	// 4. Verify ConfigMap stores ONLY sha256:<hex> hash and NEVER plaintext secret.
	var cm corev1.ConfigMap
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: APIKeysConfigMapName}, &cm); err != nil {
		t.Fatalf("Get API keys ConfigMap: %v", err)
	}
	if cm.Labels["agentfarm.dev/managed-by"] != "sandbox-controlplane" {
		t.Fatalf("unexpected ConfigMap labels: %+v", cm.Labels)
	}
	rawJSON := cm.Data["keys.json"]
	if strings.Contains(rawJSON, created.Secret) {
		t.Fatal("CRITICAL: plaintext API key secret leaked into ConfigMap Data")
	}
	sum := sha256.Sum256([]byte(created.Secret))
	wantHash := "sha256:" + hex.EncodeToString(sum[:])
	if !strings.Contains(rawJSON, wantHash) {
		t.Fatalf("expected sha256 hash %q in ConfigMap Data, got %s", wantHash, rawJSON)
	}
	var rawRecords []map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &rawRecords); err != nil {
		t.Fatalf("unmarshal keys.json: %v", err)
	}
	if len(rawRecords) != 1 || rawRecords[0]["keyHash"] != wantHash || rawRecords[0]["owner"] != alice.Subject {
		t.Fatalf("unexpected stored record: %+v", rawRecords)
	}

	// 5. VerifyAPIKey succeeds for valid secret and fails for wrong secret/namespace.
	verified, err := svc.VerifyAPIKey(ctx, created.Secret, aliceNS)
	if err != nil {
		t.Fatalf("VerifyAPIKey failed: %v", err)
	}
	if verified.ID != created.Key.ID || verified.Name != "Zed Desktop" {
		t.Fatalf("unexpected verified key: %+v", verified)
	}
	if _, err := svc.VerifyAPIKey(ctx, created.Secret+"x", aliceNS); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong secret err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.VerifyAPIKey(ctx, "not-prefixed", aliceNS); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("bad prefix err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.VerifyAPIKey(ctx, created.Secret, identity.NamespaceForSubject(bob.Subject)); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong namespace err = %v, want ErrPermissionDenied", err)
	}

	// 6. ListAPIKeys returns the created key (without secret) and isolates tenants.
	keys, err = svc.ListAPIKeys(ctx, alice)
	if err != nil {
		t.Fatalf("ListAPIKeys failed: %v", err)
	}
	if len(keys) != 1 || keys[0].ID != created.Key.ID {
		t.Fatalf("unexpected ListAPIKeys result: %+v", keys)
	}
	bobKeys, err := svc.ListAPIKeys(ctx, bob)
	if err != nil || len(bobKeys) != 0 {
		t.Fatalf("bob ListAPIKeys = (%+v, %v), want empty", bobKeys, err)
	}

	// 7. Create a second key, then delete the first; delete missing returns ErrNotFound.
	created2, err := svc.CreateAPIKey(ctx, alice, "CI Eval")
	if err != nil {
		t.Fatalf("second CreateAPIKey failed: %v", err)
	}
	if created2.Secret == created.Secret || created2.Key.ID == created.Key.ID {
		t.Fatal("expected distinct secrets and IDs")
	}
	if err := svc.DeleteAPIKey(ctx, alice, "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing err = %v, want ErrNotFound", err)
	}
	if err := svc.DeleteAPIKey(ctx, alice, created.Key.ID); err != nil {
		t.Fatalf("DeleteAPIKey failed: %v", err)
	}
	if _, err := svc.VerifyAPIKey(ctx, created.Secret, aliceNS); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("revoked key still verified: err = %v", err)
	}
	if _, err := svc.VerifyAPIKey(ctx, created2.Secret, aliceNS); err != nil {
		t.Fatalf("remaining key failed verify: %v", err)
	}
}

func TestService_APIKeys_RejectsUnmanagedConfigMap(t *testing.T) {
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	unmanaged := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: aliceNS,
			Name:      APIKeysConfigMapName,
		},
		Data: map[string]string{"keys.json": "[]"},
	}
	svc, _, _ := newTestService(t, unmanaged)
	ctx := context.Background()

	if _, err := svc.ListAPIKeys(ctx, alice); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("ListAPIKeys unmanaged err = %v, want ErrFailedPrecondition", err)
	}
	if _, err := svc.CreateAPIKey(ctx, alice, "new-key"); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("CreateAPIKey unmanaged err = %v, want ErrFailedPrecondition", err)
	}
	if err := svc.DeleteAPIKey(ctx, alice, "any"); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("DeleteAPIKey unmanaged err = %v, want ErrFailedPrecondition", err)
	}
}
