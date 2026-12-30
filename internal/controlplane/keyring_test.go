package controlplane

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/agent-sandbox/sandbox-router/authz"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newKeyRingTestClient(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme appsv1: %v", err)
	}
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithInterceptorFuncs(funcs).
		Build()
}

func TestKeyRing_SingleAndTwoKeyRoundTripWithRouterAuthorizer(t *testing.T) {
	active, err := GenerateTokenMinter("key-2026-q2", DefaultTokenTTL)
	if err != nil {
		t.Fatalf("GenerateTokenMinter active: %v", err)
	}
	retiring, err := GenerateTokenMinter("key-2026-q1", DefaultTokenTTL)
	if err != nil {
		t.Fatalf("GenerateTokenMinter retiring: %v", err)
	}
	unknown, err := GenerateTokenMinter("key-unknown", DefaultTokenTTL)
	if err != nil {
		t.Fatalf("GenerateTokenMinter unknown: %v", err)
	}

	target := authz.AuthorizationTarget{
		Namespace:   "u-ns",
		SandboxName: "box",
		SandboxUID:  "uid-1",
		Port:        8080,
		Method:      http.MethodGet,
		Path:        "/health",
	}

	t.Run("single-key ring", func(t *testing.T) {
		ring, err := NewKeyRing(KeyRingEntry{KID: active.KeyID(), PublicKey: active.PublicKey()})
		if err != nil {
			t.Fatalf("NewKeyRing: %v", err)
		}
		keySetBytes, err := ring.KeySetJSON()
		if err != nil {
			t.Fatalf("KeySetJSON: %v", err)
		}
		keys, err := authz.ParseScopedTokenVerificationKeys(keySetBytes)
		if err != nil {
			t.Fatalf("ParseScopedTokenVerificationKeys: %v", err)
		}
		authorizer, err := authz.NewScopedTokenAuthorizer(authz.ScopedTokenOptions{
			VerificationKeys: keys,
		})
		if err != nil {
			t.Fatalf("NewScopedTokenAuthorizer: %v", err)
		}

		tok, _, err := active.MintSandboxToken(target.Namespace, target.SandboxName, target.SandboxUID)
		if err != nil {
			t.Fatalf("MintSandboxToken: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "http://router.local/health", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		if err := authorizer.Authorize(context.Background(), req, target); err != nil {
			t.Fatalf("Authorize active token failed: %v", err)
		}

		unkTok, _, err := unknown.MintSandboxToken(target.Namespace, target.SandboxName, target.SandboxUID)
		if err != nil {
			t.Fatalf("MintSandboxToken unknown: %v", err)
		}
		unkReq := httptest.NewRequest(http.MethodGet, "http://router.local/health", nil)
		unkReq.Header.Set("Authorization", "Bearer "+unkTok)
		if err := authorizer.Authorize(context.Background(), unkReq, target); !errors.Is(err, authz.ErrUnauthenticated) {
			t.Fatalf("Authorize unknown kid err = %v, want ErrUnauthenticated", err)
		}
	})

	t.Run("two-key ring verifies active and retiring, rejects unknown", func(t *testing.T) {
		ring, err := NewKeyRing(
			KeyRingEntry{KID: active.KeyID(), PublicKey: active.PublicKey()},
			KeyRingEntry{KID: retiring.KeyID(), PublicKey: retiring.PublicKey()},
		)
		if err != nil {
			t.Fatalf("NewKeyRing: %v", err)
		}
		keySetBytes, err := ring.KeySetJSON()
		if err != nil {
			t.Fatalf("KeySetJSON: %v", err)
		}
		keys, err := authz.ParseScopedTokenVerificationKeys(keySetBytes)
		if err != nil {
			t.Fatalf("ParseScopedTokenVerificationKeys: %v", err)
		}
		authorizer, err := authz.NewScopedTokenAuthorizer(authz.ScopedTokenOptions{
			VerificationKeys: keys,
		})
		if err != nil {
			t.Fatalf("NewScopedTokenAuthorizer: %v", err)
		}

		for _, tc := range []struct {
			name    string
			minter  *TokenMinter
			wantErr error
		}{
			{name: "active key accepted", minter: active, wantErr: nil},
			{name: "retiring key accepted", minter: retiring, wantErr: nil},
			{name: "unknown kid rejected", minter: unknown, wantErr: authz.ErrUnauthenticated},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tok, _, err := tc.minter.MintSandboxToken(target.Namespace, target.SandboxName, target.SandboxUID)
				if err != nil {
					t.Fatalf("MintSandboxToken: %v", err)
				}
				req := httptest.NewRequest(http.MethodGet, "http://router.local/health", nil)
				req.Header.Set("Authorization", "Bearer "+tok)
				err = authorizer.Authorize(context.Background(), req, target)
				if tc.wantErr == nil && err != nil {
					t.Fatalf("Authorize failed: %v", err)
				}
				if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
					t.Fatalf("Authorize err = %v, want %v", err, tc.wantErr)
				}
			})
		}
	})
}

func TestKeyRing_DeterministicVersionHashAndValidation(t *testing.T) {
	pub1, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey 1: %v", err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey 2: %v", err)
	}

	// Empty ring rejected.
	if _, err := NewKeyRing(); err == nil {
		t.Fatal("expected error for empty key ring")
	}
	// Empty KID rejected.
	if _, err := NewKeyRing(KeyRingEntry{KID: "", PublicKey: pub1}); err == nil {
		t.Fatal("expected error for empty KID")
	}
	// Whitespace / invalid KID rejected.
	if _, err := NewKeyRing(KeyRingEntry{KID: "bad kid!", PublicKey: pub1}); err == nil {
		t.Fatal("expected error for invalid KID characters")
	}
	// Duplicate KID rejected.
	if _, err := NewKeyRing(
		KeyRingEntry{KID: "dup-kid", PublicKey: pub1},
		KeyRingEntry{KID: "dup-kid", PublicKey: pub2},
	); err == nil {
		t.Fatal("expected error for duplicate KID")
	}
	// Invalid public key length rejected.
	if _, err := NewKeyRing(KeyRingEntry{KID: "k1", PublicKey: pub1[:16]}); err == nil {
		t.Fatal("expected error for short public key")
	}

	// Order-independent deterministic JSON & VersionHash.
	ringA, err := NewKeyRing(
		KeyRingEntry{KID: "kid-b", PublicKey: pub2},
		KeyRingEntry{KID: "kid-a", PublicKey: pub1},
	)
	if err != nil {
		t.Fatalf("NewKeyRing A: %v", err)
	}
	ringB, err := NewKeyRing(
		KeyRingEntry{KID: "kid-a", PublicKey: pub1},
		KeyRingEntry{KID: "kid-b", PublicKey: pub2},
	)
	if err != nil {
		t.Fatalf("NewKeyRing B: %v", err)
	}

	jsonA, err := ringA.KeySetJSON()
	if err != nil {
		t.Fatalf("ringA.KeySetJSON: %v", err)
	}
	jsonB, err := ringB.KeySetJSON()
	if err != nil {
		t.Fatalf("ringB.KeySetJSON: %v", err)
	}
	if string(jsonA) != string(jsonB) {
		t.Fatalf("KeySetJSON not deterministic across input order:\nA=%s\nB=%s", jsonA, jsonB)
	}

	hashA, err := ringA.VersionHash()
	if err != nil {
		t.Fatalf("ringA.VersionHash: %v", err)
	}
	hashB, err := ringB.VersionHash()
	if err != nil {
		t.Fatalf("ringB.VersionHash: %v", err)
	}
	if hashA != hashB {
		t.Fatalf("VersionHash mismatch: %q vs %q", hashA, hashB)
	}
	if len(hashA) != 12 {
		t.Fatalf("VersionHash length = %d (%q), want 12", len(hashA), hashA)
	}
	if errs := validation.IsDNS1123Subdomain(DefaultRouterKeysPrefix + hashA); len(errs) > 0 {
		t.Fatalf("versioned ConfigMap name invalid DNS-1123 subdomain: %v", errs)
	}

	// Different key produces different hash.
	ringC, err := NewKeyRing(KeyRingEntry{KID: "kid-a", PublicKey: pub1})
	if err != nil {
		t.Fatalf("NewKeyRing C: %v", err)
	}
	hashC, err := ringC.VersionHash()
	if err != nil {
		t.Fatalf("ringC.VersionHash: %v", err)
	}
	if hashC == hashA {
		t.Fatalf("expected different hash for different ring, both = %q", hashA)
	}

	// Defensive copy: mutating caller slice does not affect ring.
	pubCopy := append(ed25519.PublicKey(nil), pub1...)
	ringCopy, err := NewKeyRing(KeyRingEntry{KID: "kid-a", PublicKey: pubCopy})
	if err != nil {
		t.Fatalf("NewKeyRing copy: %v", err)
	}
	pubCopy[0] ^= 0xff
	hashCopy, err := ringCopy.VersionHash()
	if err != nil {
		t.Fatalf("ringCopy.VersionHash: %v", err)
	}
	if hashCopy != hashC {
		t.Fatal("mutating caller PublicKey slice mutated KeyRing")
	}
}

func TestKeyRingPublisher_PublishCreateIdempotentConflictAndDeploymentRoll(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	ring, err := NewKeyRing(KeyRingEntry{KID: "key-1", PublicKey: pub})
	if err != nil {
		t.Fatalf("NewKeyRing: %v", err)
	}
	wantJSON, err := ring.KeySetJSON()
	if err != nil {
		t.Fatalf("KeySetJSON: %v", err)
	}
	wantHash, err := ring.VersionHash()
	if err != nil {
		t.Fatalf("VersionHash: %v", err)
	}
	wantCMName := DefaultRouterKeysPrefix + wantHash

	t.Run("creates ConfigMap, idempotent on second publish, patches deployment only when changed", func(t *testing.T) {
		var createCalls, patchCalls int
		replicas := int32(2)
		routerDeploy := &appsv1.Deployment{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "sandbox-router",
				Namespace: DefaultRouterKeysNamespace,
				Labels:    map[string]string{"app": "sandbox-router"},
			},
			Spec: appsv1.DeploymentSpec{
				Replicas: &replicas,
				Template: corev1.PodTemplateSpec{
					ObjectMeta: metav1.ObjectMeta{
						Annotations: map[string]string{"existing-annotation": "keep-me"},
					},
				},
			},
		}

		cl := newKeyRingTestClient(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				createCalls++
				return c.Create(ctx, obj, opts...)
			},
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				patchCalls++
				return c.Patch(ctx, obj, patch, opts...)
			},
		}, routerDeploy)

		pub := &KeyRingPublisher{
			Client:           cl,
			RouterDeployment: "sandbox-router",
		}

		// First publish creates ConfigMap and patches Deployment.
		cmName, err := pub.Publish(context.Background(), ring)
		if err != nil {
			t.Fatalf("first Publish: %v", err)
		}
		if cmName != wantCMName {
			t.Fatalf("cmName = %q, want %q", cmName, wantCMName)
		}
		if createCalls != 1 || patchCalls != 1 {
			t.Fatalf("calls after first publish: create=%d patch=%d, want 1, 1", createCalls, patchCalls)
		}

		var cm corev1.ConfigMap
		if err := cl.Get(context.Background(), types.NamespacedName{Namespace: DefaultRouterKeysNamespace, Name: wantCMName}, &cm); err != nil {
			t.Fatalf("Get ConfigMap: %v", err)
		}
		if cm.Labels[ManagedByLabel] != "sandbox-controlplane" {
			t.Fatalf("managed-by label = %q, want sandbox-controlplane", cm.Labels[ManagedByLabel])
		}
		if cm.Labels["agentfarm.dev/router-keys"] != "true" {
			t.Fatalf("router-keys label = %q, want true", cm.Labels["agentfarm.dev/router-keys"])
		}
		if cm.Data[DefaultRouterKeysDataKey] != string(wantJSON) {
			t.Fatalf("ConfigMap keys.json = %q, want %q", cm.Data[DefaultRouterKeysDataKey], string(wantJSON))
		}

		var deploy appsv1.Deployment
		if err := cl.Get(context.Background(), types.NamespacedName{Namespace: DefaultRouterKeysNamespace, Name: "sandbox-router"}, &deploy); err != nil {
			t.Fatalf("Get Deployment: %v", err)
		}
		if deploy.Spec.Template.Annotations["agentfarm.dev/router-keys-configmap"] != wantCMName {
			t.Fatalf("deployment annotation = %q, want %q", deploy.Spec.Template.Annotations["agentfarm.dev/router-keys-configmap"], wantCMName)
		}
		if deploy.Spec.Template.Annotations["existing-annotation"] != "keep-me" {
			t.Fatalf("unrelated deployment annotation mutated: %+v", deploy.Spec.Template.Annotations)
		}
		if deploy.Spec.Replicas == nil || *deploy.Spec.Replicas != 2 {
			t.Fatalf("unrelated deployment replicas mutated: %v", deploy.Spec.Replicas)
		}

		// Second publish is completely idempotent: no Create, no Patch.
		cmName2, err := pub.Publish(context.Background(), ring)
		if err != nil {
			t.Fatalf("second Publish: %v", err)
		}
		if cmName2 != wantCMName {
			t.Fatalf("second cmName = %q, want %q", cmName2, wantCMName)
		}
		if createCalls != 1 || patchCalls != 1 {
			t.Fatalf("second publish should be no-op, got create=%d patch=%d", createCalls, patchCalls)
		}
	})

	t.Run("rejects foreign ConfigMap lacking managed-by label", func(t *testing.T) {
		foreign := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      wantCMName,
				Namespace: DefaultRouterKeysNamespace,
				Labels:    map[string]string{ManagedByLabel: "someone-else"},
			},
			Data: map[string]string{DefaultRouterKeysDataKey: string(wantJSON)},
		}
		cl := newKeyRingTestClient(t, interceptor.Funcs{}, foreign)
		publisher := &KeyRingPublisher{Client: cl}
		if _, err := publisher.Publish(context.Background(), ring); err == nil {
			t.Fatal("expected ownership conflict error for foreign ConfigMap")
		} else if !errors.Is(err, ErrKeyRingConfigMapConflict) {
			t.Fatalf("err = %v, want ErrKeyRingConfigMapConflict", err)
		}
	})

	t.Run("rejects managed ConfigMap with mismatched keys.json content", func(t *testing.T) {
		mismatched := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      wantCMName,
				Namespace: DefaultRouterKeysNamespace,
				Labels: map[string]string{
					ManagedByLabel:              "sandbox-controlplane",
					"agentfarm.dev/router-keys": "true",
				},
			},
			Data: map[string]string{DefaultRouterKeysDataKey: `{"keys":[]}`},
		}
		cl := newKeyRingTestClient(t, interceptor.Funcs{}, mismatched)
		publisher := &KeyRingPublisher{Client: cl}
		if _, err := publisher.Publish(context.Background(), ring); err == nil {
			t.Fatal("expected content conflict error for mismatched keys.json")
		} else if !errors.Is(err, ErrKeyRingConfigMapConflict) {
			t.Fatalf("err = %v, want ErrKeyRingConfigMapConflict", err)
		}
	})

	t.Run("rejects terminating ConfigMap with matching name", func(t *testing.T) {
		now := metav1.Now()
		terminating := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:              wantCMName,
				Namespace:         DefaultRouterKeysNamespace,
				DeletionTimestamp: &now,
				Finalizers:        []string{"test/fin"},
				Labels: map[string]string{
					ManagedByLabel:              "sandbox-controlplane",
					"agentfarm.dev/router-keys": "true",
				},
			},
			Data: map[string]string{DefaultRouterKeysDataKey: string(wantJSON)},
		}
		cl := newKeyRingTestClient(t, interceptor.Funcs{}, terminating)
		publisher := &KeyRingPublisher{Client: cl}
		if _, err := publisher.Publish(context.Background(), ring); err == nil {
			t.Fatal("expected conflict error for terminating ConfigMap")
		} else if !errors.Is(err, ErrKeyRingConfigMapConflict) {
			t.Fatalf("err = %v, want ErrKeyRingConfigMapConflict", err)
		}
	})

	t.Run("handles AlreadyExists race by re-verifying ownership and content", func(t *testing.T) {
		created := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      wantCMName,
				Namespace: DefaultRouterKeysNamespace,
				Labels: map[string]string{
					ManagedByLabel:              "sandbox-controlplane",
					"agentfarm.dev/router-keys": "true",
				},
			},
			Data: map[string]string{DefaultRouterKeysDataKey: string(wantJSON)},
		}
		var getCalls int
		cl := newKeyRingTestClient(t, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				getCalls++
				if getCalls == 1 {
					return apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, key.Name)
				}
				return c.Get(ctx, key, obj, opts...)
			},
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "configmaps"}, obj.GetName())
			},
		}, created)

		publisher := &KeyRingPublisher{Client: cl}
		cmName, err := publisher.Publish(context.Background(), ring)
		if err != nil {
			t.Fatalf("Publish after benign AlreadyExists race failed: %v", err)
		}
		if cmName != wantCMName {
			t.Fatalf("cmName = %q, want %q", cmName, wantCMName)
		}
	})

	t.Run("rejects invalid prefix producing invalid DNS-1123 name", func(t *testing.T) {
		cl := newKeyRingTestClient(t, interceptor.Funcs{})
		publisher := &KeyRingPublisher{
			Client:     cl,
			NamePrefix: "INVALID_PREFIX!",
		}
		if _, err := publisher.Publish(context.Background(), ring); err == nil {
			t.Fatal("expected error for invalid DNS-1123 ConfigMap name prefix")
		} else if !strings.Contains(err.Error(), "DNS-1123") {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("fails when RouterDeployment is set but missing", func(t *testing.T) {
		cl := newKeyRingTestClient(t, interceptor.Funcs{})
		publisher := &KeyRingPublisher{
			Client:           cl,
			RouterDeployment: "missing-router",
		}
		if _, err := publisher.Publish(context.Background(), ring); err == nil {
			t.Fatal("expected error when RouterDeployment does not exist")
		}
	})
}

func TestKeyRingPublisher_NeedsRotationBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	pub := &KeyRingPublisher{
		Now: func() time.Time { return now },
	}

	cases := []struct {
		name      string
		createdAt time.Time
		maxAge    time.Duration
		want      bool
	}{
		{
			name:      "default maxAge: 1 second under 90d -> false",
			createdAt: now.Add(-DefaultKeyRotationAge + time.Second),
			maxAge:    0,
			want:      false,
		},
		{
			name:      "default maxAge: exactly 90d -> true",
			createdAt: now.Add(-DefaultKeyRotationAge),
			maxAge:    0,
			want:      true,
		},
		{
			name:      "default maxAge: over 90d -> true",
			createdAt: now.Add(-DefaultKeyRotationAge - time.Hour),
			maxAge:    0,
			want:      true,
		},
		{
			name:      "custom maxAge: under 24h -> false",
			createdAt: now.Add(-23 * time.Hour),
			maxAge:    24 * time.Hour,
			want:      false,
		},
		{
			name:      "custom maxAge: exactly 24h -> true",
			createdAt: now.Add(-24 * time.Hour),
			maxAge:    24 * time.Hour,
			want:      true,
		},
		{
			name:      "future timestamp -> false",
			createdAt: now.Add(time.Minute),
			maxAge:    0,
			want:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pub.NeedsRotation(tc.createdAt, tc.maxAge); got != tc.want {
				t.Fatalf("NeedsRotation(%v, %v) = %v, want %v", tc.createdAt, tc.maxAge, got, tc.want)
			}
		})
	}
}
