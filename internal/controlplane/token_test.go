package controlplane

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/agent-sandbox/sandbox-router/authz"
)

func TestTokenMinter_RouteAndSandboxRoundTripWithRouterAuthorizer(t *testing.T) {
	minter, err := GenerateTokenMinter("key-2026-q1", DefaultTokenTTL)
	if err != nil {
		t.Fatalf("GenerateTokenMinter failed: %v", err)
	}
	if minter.KeyID() != "key-2026-q1" {
		t.Fatalf("KeyID() = %q, want %q", minter.KeyID(), "key-2026-q1")
	}
	if len(minter.PublicKey()) != ed25519.PublicKeySize {
		t.Fatalf("PublicKey length = %d, want %d", len(minter.PublicKey()), ed25519.PublicKeySize)
	}

	keySetBytes, err := minter.KeySetJSON()
	if err != nil {
		t.Fatalf("KeySetJSON failed: %v", err)
	}
	// Ensure private key material never appears in KeySetJSON.
	privB64 := base64.RawURLEncoding.EncodeToString(minter.privateKey)
	seedB64 := base64.RawURLEncoding.EncodeToString(minter.privateKey.Seed())
	if strings.Contains(string(keySetBytes), privB64) || strings.Contains(string(keySetBytes), seedB64) {
		t.Fatalf("KeySetJSON leaked private key material")
	}

	verificationKeys, err := authz.ParseScopedTokenVerificationKeys(keySetBytes)
	if err != nil {
		t.Fatalf("ParseScopedTokenVerificationKeys failed: %v", err)
	}
	authorizer, err := authz.NewScopedTokenAuthorizer(authz.ScopedTokenOptions{
		VerificationKeys: verificationKeys,
	})
	if err != nil {
		t.Fatalf("NewScopedTokenAuthorizer failed: %v", err)
	}

	// Route-scoped token round trip.
	routeTarget := RouteTarget{
		Namespace:  "u-1234567890abcdef1234567890abcdef",
		KennelName: "dev-box",
		UID:        "uid-abc-123",
		Port:       8080,
		Method:     http.MethodGet,
		Path:       "/api/v1/status",
	}
	routeTok, routeExp, err := minter.MintRouteToken(routeTarget)
	if err != nil {
		t.Fatalf("MintRouteToken failed: %v", err)
	}
	if !strings.HasPrefix(routeTok, "v2.key-2026-q1.") {
		t.Fatalf("unexpected route token prefix: %q", routeTok)
	}
	if time.Until(routeExp) <= 50*time.Minute || time.Until(routeExp) > time.Hour+2*time.Second {
		t.Fatalf("unexpected route token expiry: %v", routeExp)
	}

	req := httptest.NewRequest(http.MethodGet, "http://router.local/api/v1/status", nil)
	req.Header.Set("Authorization", "Bearer "+routeTok)
	authzTarget := authz.AuthorizationTarget{
		Namespace:   routeTarget.Namespace,
		SandboxName: routeTarget.KennelName,
		SandboxUID:  routeTarget.UID,
		Port:        routeTarget.Port,
		Method:      routeTarget.Method,
		Path:        routeTarget.Path,
	}
	if err := authorizer.Authorize(context.Background(), req, authzTarget); err != nil {
		t.Fatalf("Authorize valid route token failed: %v", err)
	}

	// Route token must be denied for mismatched path/port/UID.
	wrongPath := authzTarget
	wrongPath.Path = "/api/v1/other"
	if err := authorizer.Authorize(context.Background(), req, wrongPath); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("Authorize wrong path err = %v, want ErrForbidden", err)
	}
	wrongUID := authzTarget
	wrongUID.SandboxUID = "uid-different"
	if err := authorizer.Authorize(context.Background(), req, wrongUID); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("Authorize wrong UID err = %v, want ErrForbidden", err)
	}

	// Sandbox-scoped token round trip.
	sandboxTok, sandboxExp, err := minter.MintSandboxToken(routeTarget.Namespace, routeTarget.KennelName, routeTarget.UID)
	if err != nil {
		t.Fatalf("MintSandboxToken failed: %v", err)
	}
	if !strings.HasPrefix(sandboxTok, "v2.key-2026-q1.") {
		t.Fatalf("unexpected sandbox token prefix: %q", sandboxTok)
	}
	if time.Until(sandboxExp) <= 50*time.Minute {
		t.Fatalf("unexpected sandbox token expiry: %v", sandboxExp)
	}

	sandboxReq := httptest.NewRequest(http.MethodPost, "http://router.local/any/path", nil)
	sandboxReq.Header.Set("Authorization", "Bearer "+sandboxTok)
	anyRoute := authz.AuthorizationTarget{
		Namespace:   routeTarget.Namespace,
		SandboxName: routeTarget.KennelName,
		SandboxUID:  routeTarget.UID,
		Port:        3000,
		Method:      http.MethodPost,
		Path:        "/any/path",
	}
	if err := authorizer.Authorize(context.Background(), sandboxReq, anyRoute); err != nil {
		t.Fatalf("Authorize valid sandbox token failed: %v", err)
	}

	// Sandbox token must still be denied for another sandbox UID.
	otherSandbox := anyRoute
	otherSandbox.SandboxUID = "uid-other"
	if err := authorizer.Authorize(context.Background(), sandboxReq, otherSandbox); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("Authorize sandbox token on wrong UID err = %v, want ErrForbidden", err)
	}
}

func TestTokenMinter_TwoKeyRingAndUnknownKIDRejection(t *testing.T) {
	m1, err := GenerateTokenMinter("kid-old", 0)
	if err != nil {
		t.Fatalf("GenerateTokenMinter m1 failed: %v", err)
	}
	m2, err := GenerateTokenMinter("kid-new", 0)
	if err != nil {
		t.Fatalf("GenerateTokenMinter m2 failed: %v", err)
	}
	mUnknown, err := GenerateTokenMinter("kid-unknown", 0)
	if err != nil {
		t.Fatalf("GenerateTokenMinter mUnknown failed: %v", err)
	}

	// Build a two-key ring JSON combining m1 and m2.
	type keyEntry struct {
		KID       string `json:"kid"`
		PublicKey string `json:"publicKey"`
	}
	ringPayload, err := json.Marshal(struct {
		Keys []keyEntry `json:"keys"`
	}{
		Keys: []keyEntry{
			{KID: m1.KeyID(), PublicKey: base64.RawURLEncoding.EncodeToString(m1.PublicKey())},
			{KID: m2.KeyID(), PublicKey: base64.RawURLEncoding.EncodeToString(m2.PublicKey())},
		},
	})
	if err != nil {
		t.Fatalf("marshal key ring failed: %v", err)
	}

	keys, err := authz.ParseScopedTokenVerificationKeys(ringPayload)
	if err != nil {
		t.Fatalf("ParseScopedTokenVerificationKeys failed: %v", err)
	}
	authorizer, err := authz.NewScopedTokenAuthorizer(authz.ScopedTokenOptions{
		VerificationKeys: keys,
	})
	if err != nil {
		t.Fatalf("NewScopedTokenAuthorizer failed: %v", err)
	}

	target := authz.AuthorizationTarget{
		Namespace:   "u-ns",
		SandboxName: "box",
		SandboxUID:  "uid-1",
		Port:        8080,
		Method:      http.MethodGet,
		Path:        "/",
	}

	for _, tc := range []struct {
		name    string
		minter  *TokenMinter
		wantErr error
	}{
		{name: "old key accepted", minter: m1, wantErr: nil},
		{name: "new key accepted", minter: m2, wantErr: nil},
		{name: "unknown kid rejected", minter: mUnknown, wantErr: authz.ErrUnauthenticated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tok, _, err := tc.minter.MintSandboxToken(target.Namespace, target.SandboxName, target.SandboxUID)
			if err != nil {
				t.Fatalf("MintSandboxToken failed: %v", err)
			}
			req := httptest.NewRequest(http.MethodGet, "http://router.local/", nil)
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
}

func TestTokenMinter_ValidationAndDefensiveCopy(t *testing.T) {
	if _, err := GenerateTokenMinter("", DefaultTokenTTL); err == nil {
		t.Fatal("expected error for empty kid")
	}
	if _, err := GenerateTokenMinter("bad kid!", DefaultTokenTTL); err == nil {
		t.Fatal("expected error for invalid kid characters")
	}
	if _, err := GenerateTokenMinter("kid-1", 500*time.Millisecond); err == nil {
		t.Fatal("expected error for ttl < 1s")
	}
	if _, err := GenerateTokenMinter("kid-1", -time.Minute); err == nil {
		t.Fatal("expected error for negative ttl")
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}
	if _, err := NewTokenMinter(priv[:16], "kid-1", DefaultTokenTTL); err == nil {
		t.Fatal("expected error for short private key")
	}

	// Verify defensive copy: mutating caller's slice must not affect minter.
	privCopy := append(ed25519.PrivateKey(nil), priv...)
	minter, err := NewTokenMinter(privCopy, "kid-copy", 0)
	if err != nil {
		t.Fatalf("NewTokenMinter failed: %v", err)
	}
	for i := range privCopy {
		privCopy[i] = 0
	}
	if !minter.PublicKey().Equal(priv.Public()) {
		t.Fatal("mutating caller privateKey slice mutated minter key")
	}
	// Mutating returned PublicKey slice must not affect minter.
	pub := minter.PublicKey()
	pub[0] ^= 0xff
	if !minter.PublicKey().Equal(priv.Public()) {
		t.Fatal("mutating returned PublicKey slice mutated minter key")
	}

	// extractTokenExpiry rejects missing or non-positive exp claims.
	zeroPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"exp":0}`))
	if _, err := extractTokenExpiry("v2.kid." + zeroPayload + ".sig"); err == nil {
		t.Fatal("expected error for zero exp claim")
	}
	missingPayload := base64.RawURLEncoding.EncodeToString([]byte(`{}`))
	if _, err := extractTokenExpiry("v2.kid." + missingPayload + ".sig"); err == nil {
		t.Fatal("expected error for missing exp claim")
	}
}

func TestLoadTokenMinterFromFile(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey failed: %v", err)
	}
	seedB64 := base64.RawURLEncoding.EncodeToString(priv.Seed())
	fullB64 := base64.RawURLEncoding.EncodeToString(priv)

	t.Run("valid 32-byte seed", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "seed.json")
		if err := os.WriteFile(p, []byte(`{"kid":"seed-k1","privateKey":"`+seedB64+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		m, err := LoadTokenMinterFromFile(p, time.Hour)
		if err != nil {
			t.Fatalf("LoadTokenMinterFromFile failed: %v", err)
		}
		if !m.PublicKey().Equal(priv.Public()) {
			t.Fatal("public key mismatch for 32-byte seed")
		}
	})

	t.Run("valid 64-byte private key", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "full.json")
		if err := os.WriteFile(p, []byte(`{"kid":"full-k1","privateKey":"`+fullB64+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		m, err := LoadTokenMinterFromFile(p, time.Hour)
		if err != nil {
			t.Fatalf("LoadTokenMinterFromFile failed: %v", err)
		}
		if !m.PublicKey().Equal(priv.Public()) {
			t.Fatal("public key mismatch for 64-byte key")
		}
	})

	t.Run("mismatched 64-byte public half rejected without leaking key", func(t *testing.T) {
		bad := append([]byte(nil), priv...)
		bad[len(bad)-1] ^= 0xff
		badB64 := base64.RawURLEncoding.EncodeToString(bad)
		p := filepath.Join(t.TempDir(), "mismatch.json")
		if err := os.WriteFile(p, []byte(`{"kid":"bad-k1","privateKey":"`+badB64+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadTokenMinterFromFile(p, time.Hour)
		if err == nil {
			t.Fatal("expected error for mismatched public half")
		}
		if strings.Contains(err.Error(), badB64) || strings.Contains(err.Error(), seedB64) {
			t.Fatalf("error leaked private key material: %v", err)
		}
	})

	t.Run("invalid base64 does not leak secret", func(t *testing.T) {
		secret := "not-valid-base64-super-secret-value!!!"
		p := filepath.Join(t.TempDir(), "badb64.json")
		if err := os.WriteFile(p, []byte(`{"kid":"bad-k2","privateKey":"`+secret+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadTokenMinterFromFile(p, time.Hour)
		if err == nil {
			t.Fatal("expected error for invalid base64")
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked private key string: %v", err)
		}
	})

	t.Run("unknown field rejected", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "unknown.json")
		if err := os.WriteFile(p, []byte(`{"kid":"k1","privateKey":"`+seedB64+`","extra":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTokenMinterFromFile(p, time.Hour); err == nil {
			t.Fatal("expected error for unknown field")
		}
	})

	t.Run("trailing data rejected", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "trailing.json")
		if err := os.WriteFile(p, []byte(`{"kid":"k1","privateKey":"`+seedB64+`"} {"trailing":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadTokenMinterFromFile(p, time.Hour); err == nil {
			t.Fatal("expected error for trailing JSON data")
		}
	})

	t.Run("missing file rejected", func(t *testing.T) {
		if _, err := LoadTokenMinterFromFile(filepath.Join(t.TempDir(), "missing.json"), time.Hour); err == nil {
			t.Fatal("expected error for missing file")
		}
	})
}
