package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testOIDCKey struct {
	kid     string
	alg     string
	use     string
	jwkAlg  string // overrides alg in JWK when non-empty; "-" omits alg from JWK
	rsaPriv *rsa.PrivateKey
	ecPriv  *ecdsa.PrivateKey
	edPriv  ed25519.PrivateKey
}

func newTestRSAKey(t *testing.T, kid string) testOIDCKey {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	return testOIDCKey{kid: kid, alg: "RS256", use: "sig", rsaPriv: priv}
}

func newTestECKey(t *testing.T, kid string) testOIDCKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("ecdsa.GenerateKey: %v", err)
	}
	return testOIDCKey{kid: kid, alg: "ES256", use: "sig", ecPriv: priv}
}

func newTestEdKey(t *testing.T, kid string) testOIDCKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	return testOIDCKey{kid: kid, alg: "EdDSA", use: "sig", edPriv: priv}
}

func (k testOIDCKey) toJWK() map[string]any {
	m := map[string]any{
		"kid": k.kid,
	}
	if k.use != "" {
		m["use"] = k.use
	}
	if k.jwkAlg == "-" {
		// omit alg
	} else if k.jwkAlg != "" {
		m["alg"] = k.jwkAlg
	} else if k.alg != "" {
		m["alg"] = k.alg
	}
	switch {
	case k.rsaPriv != nil:
		m["kty"] = "RSA"
		m["n"] = base64.RawURLEncoding.EncodeToString(k.rsaPriv.PublicKey.N.Bytes())
		m["e"] = base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.rsaPriv.PublicKey.E)).Bytes())
	case k.ecPriv != nil:
		m["kty"] = "EC"
		m["crv"] = "P-256"
		xBytes := k.ecPriv.PublicKey.X.FillBytes(make([]byte, 32))
		yBytes := k.ecPriv.PublicKey.Y.FillBytes(make([]byte, 32))
		m["x"] = base64.RawURLEncoding.EncodeToString(xBytes)
		m["y"] = base64.RawURLEncoding.EncodeToString(yBytes)
	case k.edPriv != nil:
		m["kty"] = "OKP"
		m["crv"] = "Ed25519"
		pub := k.edPriv.Public().(ed25519.PublicKey)
		m["x"] = base64.RawURLEncoding.EncodeToString(pub)
	}
	return m
}

func signJWT(t *testing.T, k testOIDCKey, headerOverrides map[string]any, claims map[string]any) string {
	t.Helper()
	hdr := map[string]any{
		"alg": k.alg,
		"kid": k.kid,
		"typ": "JWT",
	}
	for hk, hv := range headerOverrides {
		if hv == nil {
			delete(hdr, hk)
		} else {
			hdr[hk] = hv
		}
	}
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)

	var sig []byte
	switch {
	case k.rsaPriv != nil:
		sum := sha256.Sum256([]byte(signingInput))
		sig, err = rsa.SignPKCS1v15(rand.Reader, k.rsaPriv, crypto.SHA256, sum[:])
		if err != nil {
			t.Fatalf("rsa.SignPKCS1v15: %v", err)
		}
	case k.ecPriv != nil:
		sum := sha256.Sum256([]byte(signingInput))
		r, s, signErr := ecdsa.Sign(rand.Reader, k.ecPriv, sum[:])
		if signErr != nil {
			t.Fatalf("ecdsa.Sign: %v", signErr)
		}
		sig = make([]byte, 64)
		r.FillBytes(sig[:32])
		s.FillBytes(sig[32:])
	case k.edPriv != nil:
		sig = ed25519.Sign(k.edPriv, []byte(signingInput))
	default:
		t.Fatal("testOIDCKey has no private key")
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

type mockOIDCServer struct {
	server           *httptest.Server
	mu               sync.RWMutex
	keys             []testOIDCKey
	issuerOverride   string
	jwksURIOverride  string
	jwksStatus       int
	discoveryStatus  int
	jwksFetches      atomic.Int64
	discoveryFetches atomic.Int64
}

func newMockOIDCServer(t *testing.T, tls bool, initialKeys ...testOIDCKey) *mockOIDCServer {
	t.Helper()
	m := &mockOIDCServer{
		keys:            append([]testOIDCKey(nil), initialKeys...),
		jwksStatus:      http.StatusOK,
		discoveryStatus: http.StatusOK,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		m.discoveryFetches.Add(1)
		m.mu.RLock()
		status := m.discoveryStatus
		iss := m.issuerOverride
		jwksURI := m.jwksURIOverride
		m.mu.RUnlock()
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		if iss == "" {
			iss = m.server.URL
		}
		if jwksURI == "" {
			jwksURI = m.server.URL + "/oauth2/v1/keys"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   iss,
			"jwks_uri": jwksURI,
		})
	})
	mux.HandleFunc("/oauth2/v1/keys", func(w http.ResponseWriter, r *http.Request) {
		m.jwksFetches.Add(1)
		m.mu.RLock()
		status := m.jwksStatus
		keys := append([]testOIDCKey(nil), m.keys...)
		m.mu.RUnlock()
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		jwks := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			jwks = append(jwks, k.toJWK())
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": jwks})
	})

	if tls {
		m.server = httptest.NewTLSServer(mux)
	} else {
		m.server = httptest.NewServer(mux)
	}
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOIDCServer) setKeys(keys ...testOIDCKey) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.keys = append([]testOIDCKey(nil), keys...)
}

func (m *mockOIDCServer) setJWKSStatus(status int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jwksStatus = status
}

func assertNoTokenLeak(t *testing.T, err error, token string) {
	t.Helper()
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	msg := err.Error()
	if token != "" && strings.Contains(msg, token) {
		t.Fatalf("error leaked raw token: %q", msg)
	}
	for _, part := range strings.Split(token, ".") {
		if len(part) >= 12 && strings.Contains(msg, part) {
			t.Fatalf("error leaked JWT segment %q in %q", part, msg)
		}
	}
}

func TestOktaAuthenticator_HappyPaths_RS256_ES256_EdDSA(t *testing.T) {
	rsaKey := newTestRSAKey(t, "rsa-1")
	ecKey := newTestECKey(t, "ec-1")
	edKey := newTestEdKey(t, "ed-1")
	srv := newMockOIDCServer(t, true, rsaKey, ecKey, edKey)

	fixedNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	auth, err := NewOktaAuthenticator(OktaConfig{
		Issuer:     srv.server.URL,
		Audience:   "api://sandbox-controlplane",
		HTTPClient: srv.server.Client(),
		Now:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewOktaAuthenticator: %v", err)
	}

	cases := []struct {
		name   string
		key    testOIDCKey
		claims map[string]any
	}{
		{
			name: "RS256 with string aud",
			key:  rsaKey,
			claims: map[string]any{
				"iss":    srv.server.URL,
				"aud":    "api://sandbox-controlplane",
				"sub":    "okta|alice",
				"email":  "alice@example.com",
				"team":   "platform",
				"name":   "Alice Example",
				"groups": []string{"devs", "platform"},
				"iat":    fixedNow.Add(-1 * time.Minute).Unix(),
				"nbf":    fixedNow.Add(-1 * time.Minute).Unix(),
				"exp":    fixedNow.Add(10 * time.Minute).Unix(),
			},
		},
		{
			name: "ES256 with array aud",
			key:  ecKey,
			claims: map[string]any{
				"iss":    srv.server.URL,
				"aud":    []string{"other-api", "api://sandbox-controlplane"},
				"sub":    "okta|bob",
				"email":  "bob@example.com",
				"team":   "infra",
				"name":   "Bob Builder",
				"groups": []string{"sre"},
				"exp":    fixedNow.Add(5 * time.Minute).Unix(),
			},
		},
		{
			name: "EdDSA",
			key:  edKey,
			claims: map[string]any{
				"iss":    srv.server.URL,
				"aud":    "api://sandbox-controlplane",
				"sub":    "okta|carol",
				"email":  "carol@example.com",
				"team":   "sec",
				"name":   "Carol Sec",
				"groups": []string{"security", "admins"},
				"exp":    fixedNow.Add(5 * time.Minute).Unix(),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tok := signJWT(t, tc.key, nil, tc.claims)
			caller, err := auth.Authenticate(context.Background(), tok)
			if err != nil {
				t.Fatalf("Authenticate: %v", err)
			}
			if caller.Subject != tc.claims["sub"] {
				t.Errorf("Subject = %q, want %q", caller.Subject, tc.claims["sub"])
			}
			if caller.Email != tc.claims["email"] {
				t.Errorf("Email = %q, want %q", caller.Email, tc.claims["email"])
			}
			if caller.Team != tc.claims["team"] {
				t.Errorf("Team = %q, want %q", caller.Team, tc.claims["team"])
			}
			if caller.DisplayName != tc.claims["name"] {
				t.Errorf("DisplayName = %q, want %q", caller.DisplayName, tc.claims["name"])
			}
			wantGroups := tc.claims["groups"].([]string)
			if len(caller.Groups) != len(wantGroups) {
				t.Fatalf("Groups = %v, want %v", caller.Groups, wantGroups)
			}
			for i := range wantGroups {
				if caller.Groups[i] != wantGroups[i] {
					t.Errorf("Groups[%d] = %q, want %q", i, caller.Groups[i], wantGroups[i])
				}
			}
		})
	}
	if got := srv.jwksFetches.Load(); got != 1 {
		t.Fatalf("jwksFetches = %d, want 1 (cached across calls)", got)
	}
}

func TestOktaAuthenticator_CustomClaimsAndClientID(t *testing.T) {
	edKey := newTestEdKey(t, "ed-1")
	srv := newMockOIDCServer(t, false, edKey)
	fixedNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	auth, err := NewOktaAuthenticator(OktaConfig{
		Issuer:            srv.server.URL,
		Audience:          "api://default",
		ClientID:          "cli-client-123",
		GroupsClaim:       "okta_groups",
		TeamClaim:         "org_team",
		AllowInsecureHTTP: true,
		Now:               func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewOktaAuthenticator: %v", err)
	}

	baseClaims := func() map[string]any {
		return map[string]any{
			"iss":         srv.server.URL,
			"aud":         "api://default",
			"sub":         "okta|alice",
			"email":       "alice@example.com",
			"org_team":    "ai-infra",
			"okta_groups": []string{"team-a", "team-b"},
			"exp":         fixedNow.Add(5 * time.Minute).Unix(),
		}
	}

	t.Run("cid matches ClientID", func(t *testing.T) {
		c := baseClaims()
		c["cid"] = "cli-client-123"
		caller, err := auth.Authenticate(context.Background(), signJWT(t, edKey, nil, c))
		if err != nil {
			t.Fatalf("Authenticate: %v", err)
		}
		if caller.Team != "ai-infra" || len(caller.Groups) != 2 {
			t.Fatalf("unexpected custom claims extraction: %+v", caller)
		}
	})

	t.Run("azp matches ClientID", func(t *testing.T) {
		c := baseClaims()
		c["azp"] = "cli-client-123"
		if _, err := auth.Authenticate(context.Background(), signJWT(t, edKey, nil, c)); err != nil {
			t.Fatalf("Authenticate with azp: %v", err)
		}
	})

	t.Run("mismatched cid and azp rejected", func(t *testing.T) {
		c := baseClaims()
		c["cid"] = "other-client"
		c["azp"] = "another-client"
		tok := signJWT(t, edKey, nil, c)
		_, err := auth.Authenticate(context.Background(), tok)
		assertNoTokenLeak(t, err, tok)
	})

	t.Run("missing cid and azp rejected when ClientID configured", func(t *testing.T) {
		tok := signJWT(t, edKey, nil, baseClaims())
		_, err := auth.Authenticate(context.Background(), tok)
		assertNoTokenLeak(t, err, tok)
	})
}

func TestOktaAuthenticator_SecurityRejections(t *testing.T) {
	rsaKey := newTestRSAKey(t, "rsa-1")
	ecKey := newTestECKey(t, "ec-1")
	edKey := newTestEdKey(t, "ed-1")
	encKey := newTestRSAKey(t, "enc-only")
	encKey.use = "enc"
	mismatchAlgKey := newTestRSAKey(t, "alg-mismatch")
	mismatchAlgKey.jwkAlg = "ES256"
	noAlgECKey := newTestECKey(t, "ec-no-alg")
	noAlgECKey.jwkAlg = "-"

	srv := newMockOIDCServer(t, true, rsaKey, ecKey, edKey, encKey, mismatchAlgKey, noAlgECKey)
	fixedNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	auth, err := NewOktaAuthenticator(OktaConfig{
		Issuer:     srv.server.URL,
		Audience:   "api://sandbox",
		ClockSkew:  30 * time.Second,
		HTTPClient: srv.server.Client(),
		Now:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewOktaAuthenticator: %v", err)
	}

	validClaims := func() map[string]any {
		return map[string]any{
			"iss": srv.server.URL,
			"aud": "api://sandbox",
			"sub": "okta|alice",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		}
	}

	// Alg: none token.
	algNoneHdr, _ := json.Marshal(map[string]any{"alg": "none", "kid": rsaKey.kid})
	algNonePay, _ := json.Marshal(validClaims())
	algNoneTok := base64.RawURLEncoding.EncodeToString(algNoneHdr) + "." + base64.RawURLEncoding.EncodeToString(algNonePay) + "."

	// HS256 confusion token signed using Ed25519 public key bytes as HMAC secret.
	hsHdr, _ := json.Marshal(map[string]any{"alg": "HS256", "kid": edKey.kid})
	hsPay, _ := json.Marshal(validClaims())
	hsInput := base64.RawURLEncoding.EncodeToString(hsHdr) + "." + base64.RawURLEncoding.EncodeToString(hsPay)
	mac := hmac.New(sha256.New, edKey.edPriv.Public().(ed25519.PublicKey))
	mac.Write([]byte(hsInput))
	hsTok := hsInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	// Tampered payload token.
	goodTok := signJWT(t, rsaKey, nil, validClaims())
	parts := strings.Split(goodTok, ".")
	tamperedClaims := validClaims()
	tamperedClaims["sub"] = "okta|admin"
	tamperedPay, _ := json.Marshal(tamperedClaims)
	tamperedPayloadTok := parts[0] + "." + base64.RawURLEncoding.EncodeToString(tamperedPay) + "." + parts[2]

	// Tampered signature token.
	sigBytes, _ := base64.RawURLEncoding.DecodeString(parts[2])
	sigBytes[0] ^= 0xff
	tamperedSigTok := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sigBytes)

	// Algorithm/key-type confusion: JWT says RS256 with EC key's kid (where JWK omits alg).
	keyTypeConfuseTok := signJWT(t, rsaKey, map[string]any{"alg": "RS256", "kid": noAlgECKey.kid}, validClaims())

	cases := []struct {
		name  string
		token string
	}{
		{name: "alg none", token: algNoneTok},
		{name: "HS256 confusion", token: hsTok},
		{name: "unsupported alg RS384", token: signJWT(t, rsaKey, map[string]any{"alg": "RS384"}, validClaims())},
		{name: "missing kid", token: signJWT(t, rsaKey, map[string]any{"kid": nil}, validClaims())},
		{name: "tampered payload", token: tamperedPayloadTok},
		{name: "tampered signature", token: tamperedSigTok},
		{name: "two segments", token: parts[0] + "." + parts[1]},
		{name: "four segments", token: goodTok + ".extra"},
		{name: "expired beyond clock skew", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": "api://sandbox", "sub": "okta|alice",
			"exp": fixedNow.Add(-31 * time.Second).Unix(),
		})},
		{name: "missing exp", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": "api://sandbox", "sub": "okta|alice",
		})},
		{name: "future nbf beyond clock skew", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": "api://sandbox", "sub": "okta|alice",
			"nbf": fixedNow.Add(31 * time.Second).Unix(),
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})},
		{name: "future iat beyond clock skew", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": "api://sandbox", "sub": "okta|alice",
			"iat": fixedNow.Add(31 * time.Second).Unix(),
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})},
		{name: "wrong iss", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": "https://evil.example.com", "aud": "api://sandbox", "sub": "okta|alice",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})},
		{name: "wrong aud string", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": "api://other", "sub": "okta|alice",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})},
		{name: "wrong aud array", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": []string{"api://one", "api://two"}, "sub": "okta|alice",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})},
		{name: "missing sub", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": "api://sandbox",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})},
		{name: "empty sub", token: signJWT(t, rsaKey, nil, map[string]any{
			"iss": srv.server.URL, "aud": "api://sandbox", "sub": "   ",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})},
		{name: "mismatched jwk alg", token: signJWT(t, mismatchAlgKey, nil, validClaims())},
		{name: "non-sig jwk use", token: signJWT(t, encKey, nil, validClaims())},
		{name: "key type confusion", token: keyTypeConfuseTok},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := auth.Authenticate(context.Background(), tc.token)
			assertNoTokenLeak(t, err, tc.token)
		})
	}

	// Verify alg:none and HS256 did NOT trigger any JWKS lookup if tested on a fresh authenticator.
	freshSrv := newMockOIDCServer(t, true, rsaKey)
	freshAuth, err := NewOktaAuthenticator(OktaConfig{
		Issuer:     freshSrv.server.URL,
		Audience:   "api://sandbox",
		HTTPClient: freshSrv.server.Client(),
		Now:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewOktaAuthenticator fresh: %v", err)
	}
	_, _ = freshAuth.Authenticate(context.Background(), algNoneTok)
	_, _ = freshAuth.Authenticate(context.Background(), hsTok)
	if got := freshSrv.jwksFetches.Load(); got != 0 {
		t.Fatalf("jwksFetches after disallowed alg = %d, want 0", got)
	}
}

func TestOktaAuthenticator_ConfigAndDiscoveryValidation(t *testing.T) {
	edKey := newTestEdKey(t, "ed-1")

	t.Run("rejects non-HTTPS issuer by default", func(t *testing.T) {
		srv := newMockOIDCServer(t, false, edKey)
		if _, err := NewOktaAuthenticator(OktaConfig{
			Issuer:   srv.server.URL,
			Audience: "api://sandbox",
		}); err == nil {
			t.Fatal("expected error for http:// issuer when AllowInsecureHTTP is false")
		}
	})

	t.Run("rejects non-loopback HTTP even when AllowInsecureHTTP is true", func(t *testing.T) {
		if _, err := NewOktaAuthenticator(OktaConfig{
			Issuer:            "http://okta.example.com/oauth2/default",
			Audience:          "api://sandbox",
			AllowInsecureHTTP: true,
		}); err == nil {
			t.Fatal("expected error for non-loopback http:// issuer")
		}
	})

	t.Run("rejects missing audience", func(t *testing.T) {
		srv := newMockOIDCServer(t, true, edKey)
		if _, err := NewOktaAuthenticator(OktaConfig{
			Issuer:     srv.server.URL,
			HTTPClient: srv.server.Client(),
		}); err == nil {
			t.Fatal("expected error for empty audience")
		}
	})

	t.Run("rejects mismatched discovered issuer", func(t *testing.T) {
		srv := newMockOIDCServer(t, true, edKey)
		srv.issuerOverride = "https://other.okta.com/oauth2/default"
		if _, err := NewOktaAuthenticator(OktaConfig{
			Issuer:     srv.server.URL,
			Audience:   "api://sandbox",
			HTTPClient: srv.server.Client(),
		}); err == nil {
			t.Fatal("expected error for discovered issuer mismatch")
		}
	})

	t.Run("rejects non-HTTPS jwks_uri when AllowInsecureHTTP is false", func(t *testing.T) {
		srv := newMockOIDCServer(t, true, edKey)
		srv.jwksURIOverride = "http://127.0.0.1:9999/keys"
		if _, err := NewOktaAuthenticator(OktaConfig{
			Issuer:     srv.server.URL,
			Audience:   "api://sandbox",
			HTTPClient: srv.server.Client(),
		}); err == nil {
			t.Fatal("expected error for http:// jwks_uri when AllowInsecureHTTP is false")
		}
	})

	t.Run("rejects HTTP redirect on discovery", func(t *testing.T) {
		redirSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://127.0.0.1/internal", http.StatusFound)
		}))
		defer redirSrv.Close()
		if _, err := NewOktaAuthenticator(OktaConfig{
			Issuer:     redirSrv.URL,
			Audience:   "api://sandbox",
			HTTPClient: redirSrv.Client(),
		}); err == nil {
			t.Fatal("expected error when discovery endpoint redirects")
		}
	})
}

func TestOktaAuthenticator_KeyRotationAndRefreshCooldown(t *testing.T) {
	key1 := newTestEdKey(t, "kid-1")
	key2 := newTestEdKey(t, "kid-2")
	srv := newMockOIDCServer(t, true, key1)

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	auth, err := NewOktaAuthenticator(OktaConfig{
		Issuer:          srv.server.URL,
		Audience:        "api://sandbox",
		CacheTTL:        15 * time.Minute,
		RefreshCooldown: 10 * time.Second,
		HTTPClient:      srv.server.Client(),
		Now:             getNow,
	})
	if err != nil {
		t.Fatalf("NewOktaAuthenticator: %v", err)
	}

	claims := func() map[string]any {
		return map[string]any{
			"iss": srv.server.URL,
			"aud": "api://sandbox",
			"sub": "okta|alice",
			"exp": getNow().Add(30 * time.Minute).Unix(),
		}
	}

	// 1. Initial auth populates cache with kid-1.
	if _, err := auth.Authenticate(context.Background(), signJWT(t, key1, nil, claims())); err != nil {
		t.Fatalf("initial Authenticate kid-1: %v", err)
	}
	if got := srv.jwksFetches.Load(); got != 1 {
		t.Fatalf("jwksFetches = %d, want 1", got)
	}

	// 2. Rotate server to key2.
	srv.setKeys(key2)

	// 3. Before RefreshCooldown elapses, unknown kid-2 is rate-limited (no JWKS fetch).
	advance(5 * time.Second)
	tok2 := signJWT(t, key2, nil, claims())
	if _, err := auth.Authenticate(context.Background(), tok2); err == nil {
		t.Fatal("expected unknown kid-2 to fail before RefreshCooldown")
	}
	if got := srv.jwksFetches.Load(); got != 1 {
		t.Fatalf("jwksFetches during cooldown = %d, want 1", got)
	}

	// 4. Advance past RefreshCooldown: kid-2 triggers refresh and succeeds!
	advance(6 * time.Second)
	caller, err := auth.Authenticate(context.Background(), tok2)
	if err != nil {
		t.Fatalf("Authenticate after cooldown with rotated kid-2: %v", err)
	}
	if caller.Subject != "okta|alice" {
		t.Fatalf("Subject = %q, want okta|alice", caller.Subject)
	}
	if got := srv.jwksFetches.Load(); got != 2 {
		t.Fatalf("jwksFetches after rotation = %d, want 2", got)
	}

	// 5. Rapid unknown-kid spam within RefreshCooldown triggers 0 additional JWKS fetches.
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			bogus := signJWT(t, key2, map[string]any{"kid": "bogus-" + string(rune('a'+idx))}, claims())
			_, _ = auth.Authenticate(context.Background(), bogus)
		}(i)
	}
	wg.Wait()
	if got := srv.jwksFetches.Load(); got != 2 {
		t.Fatalf("jwksFetches after unknown-kid spam = %d, want 2", got)
	}

	// 6. Cache TTL expiration refreshes JWKS and fails closed if JWKS endpoint is down.
	advance(16 * time.Minute)
	srv.setJWKSStatus(http.StatusInternalServerError)
	if _, err := auth.Authenticate(context.Background(), signJWT(t, key2, nil, claims())); err == nil {
		t.Fatal("expected fail-closed error when cache is expired and JWKS endpoint fails")
	}
	if got := srv.jwksFetches.Load(); got != 3 {
		t.Fatalf("jwksFetches after TTL expiry = %d, want 3", got)
	}
}

func TestOktaAuthenticator_EdgeCases(t *testing.T) {
	ecKey := newTestECKey(t, "ec-1")
	edKey := newTestEdKey(t, "ed-1")
	srv := newMockOIDCServer(t, true, ecKey, edKey)
	fixedNow := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	auth, err := NewOktaAuthenticator(OktaConfig{
		Issuer:     srv.server.URL,
		Audience:   "api://sandbox",
		ClockSkew:  30 * time.Second,
		HTTPClient: srv.server.Client(),
		Now:        func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("NewOktaAuthenticator: %v", err)
	}

	t.Run("clock skew boundary allows exp/nbf/iat within leeway", func(t *testing.T) {
		tok := signJWT(t, edKey, nil, map[string]any{
			"iss": srv.server.URL,
			"aud": "api://sandbox",
			"sub": "okta|alice",
			"exp": fixedNow.Add(-29 * time.Second).Unix(),
			"nbf": fixedNow.Add(29 * time.Second).Unix(),
			"iat": fixedNow.Add(29 * time.Second).Unix(),
		})
		if _, err := auth.Authenticate(context.Background(), tok); err != nil {
			t.Fatalf("expected token within clock skew to succeed: %v", err)
		}
	})

	t.Run("rejects non-64-byte ES256 signature", func(t *testing.T) {
		tok := signJWT(t, ecKey, nil, map[string]any{
			"iss": srv.server.URL,
			"aud": "api://sandbox",
			"sub": "okta|alice",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		})
		parts := strings.Split(tok, ".")
		shortSig := base64.RawURLEncoding.EncodeToString(make([]byte, 63))
		badTok := parts[0] + "." + parts[1] + "." + shortSig
		_, err := auth.Authenticate(context.Background(), badTok)
		assertNoTokenLeak(t, err, badTok)
	})

	t.Run("rejects weak RSA key, off-curve EC key, and duplicate kid in JWKS", func(t *testing.T) {
		weakRSA, err := rsa.GenerateKey(rand.Reader, 1024)
		if err != nil {
			t.Fatalf("rsa.GenerateKey 1024: %v", err)
		}
		dup1 := newTestEdKey(t, "dup-kid")
		dup2 := newTestEdKey(t, "dup-kid")

		var customSrv *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":   customSrv.URL,
				"jwks_uri": customSrv.URL + "/keys",
			})
		})
		mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{
					{
						"kty": "RSA", "kid": "weak-rsa", "use": "sig", "alg": "RS256",
						"n": base64.RawURLEncoding.EncodeToString(weakRSA.PublicKey.N.Bytes()),
						"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(weakRSA.PublicKey.E)).Bytes()),
					},
					{
						"kty": "EC", "crv": "P-256", "kid": "off-curve", "use": "sig", "alg": "ES256",
						"x": base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
						"y": base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
					},
					dup1.toJWK(),
					dup2.toJWK(),
				},
			})
		})
		customSrv = httptest.NewTLSServer(mux)
		defer customSrv.Close()

		a, err := NewOktaAuthenticator(OktaConfig{
			Issuer:     customSrv.URL,
			Audience:   "api://sandbox",
			HTTPClient: customSrv.Client(),
			Now:        func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("NewOktaAuthenticator: %v", err)
		}

		claims := map[string]any{
			"iss": customSrv.URL,
			"aud": "api://sandbox",
			"sub": "okta|alice",
			"exp": fixedNow.Add(5 * time.Minute).Unix(),
		}
		weakTok := signJWT(t, testOIDCKey{kid: "weak-rsa", alg: "RS256", rsaPriv: weakRSA}, nil, claims)
		if _, err := a.Authenticate(context.Background(), weakTok); err == nil {
			t.Fatal("expected weak 1024-bit RSA key to be rejected")
		}
		dupTok := signJWT(t, dup1, nil, claims)
		if _, err := a.Authenticate(context.Background(), dupTok); err == nil {
			t.Fatal("expected duplicate kid to be rejected as ambiguous")
		}
	})

	t.Run("rejects JWKS HTTP redirect and oversized discovery body", func(t *testing.T) {
		var redirSrv *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":   redirSrv.URL,
				"jwks_uri": redirSrv.URL + "/keys",
			})
		})
		mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, redirSrv.URL+"/other", http.StatusFound)
		})
		redirSrv = httptest.NewTLSServer(mux)
		defer redirSrv.Close()

		a, err := NewOktaAuthenticator(OktaConfig{
			Issuer:     redirSrv.URL,
			Audience:   "api://sandbox",
			HTTPClient: redirSrv.Client(),
		})
		if err != nil {
			t.Fatalf("NewOktaAuthenticator: %v", err)
		}
		tok := signJWT(t, edKey, nil, map[string]any{
			"iss": redirSrv.URL,
			"aud": "api://sandbox",
			"sub": "okta|alice",
			"exp": time.Now().Add(5 * time.Minute).Unix(),
		})
		if _, err := a.Authenticate(context.Background(), tok); err == nil {
			t.Fatal("expected JWKS redirect to fail")
		}

		bigSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat(" ", maxOIDCResponseBytes+64)))
		}))
		defer bigSrv.Close()
		if _, err := NewOktaAuthenticator(OktaConfig{
			Issuer:     bigSrv.URL,
			Audience:   "api://sandbox",
			HTTPClient: bigSrv.Client(),
		}); err == nil {
			t.Fatal("expected oversized discovery body to fail")
		}
	})
}

func TestOktaAuthenticator_CallerCancellationDoesNotPoisonCooldown(t *testing.T) {
	key := newTestEdKey(t, "kid-1")

	var (
		clockMu sync.Mutex
		now     = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	jwksStarted := make(chan struct{}, 2)
	jwksRelease := make(chan struct{})
	var blockJWKS atomic.Bool
	blockJWKS.Store(true)

	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":   srv.URL,
			"jwks_uri": srv.URL + "/oauth2/v1/keys",
		})
	})
	mux.HandleFunc("/oauth2/v1/keys", func(w http.ResponseWriter, _ *http.Request) {
		if blockJWKS.Load() {
			jwksStarted <- struct{}{}
			<-jwksRelease
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]any{key.toJWK()},
		})
	})
	srv = httptest.NewTLSServer(mux)
	defer srv.Close()

	auth, err := NewOktaAuthenticator(OktaConfig{
		Issuer:          srv.URL,
		Audience:        "api://sandbox",
		CacheTTL:        15 * time.Minute,
		RefreshCooldown: 10 * time.Second,
		HTTPClient:      srv.Client(),
		Now:             getNow,
	})
	if err != nil {
		t.Fatalf("NewOktaAuthenticator: %v", err)
	}

	makeTok := func(kid string) string {
		return signJWT(t, key, map[string]any{"kid": kid}, map[string]any{
			"iss": srv.URL,
			"aud": "api://sandbox",
			"sub": "okta|alice",
			"exp": getNow().Add(30 * time.Minute).Unix(),
		})
	}

	// 1. Cold start: attacker sends dummy JWS and cancels caller context mid-fetch.
	cancelCtx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		_, authErr := auth.Authenticate(cancelCtx, makeTok("dummy-kid"))
		errCh <- authErr
	}()

	<-jwksStarted
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("expected canceled caller Authenticate to fail")
	}

	// Release JWKS fetch; legitimate request arriving immediately within RefreshCooldown must succeed.
	close(jwksRelease)
	caller, err := auth.Authenticate(context.Background(), makeTok("kid-1"))
	if err != nil {
		t.Fatalf("legitimate Authenticate after cold-start caller cancellation failed: %v", err)
	}
	if caller.Subject != "okta|alice" {
		t.Fatalf("Subject = %q, want okta|alice", caller.Subject)
	}

	// 2. Expired cache: caller cancellation mid-refresh must also not poison RefreshCooldown.
	advance(16 * time.Minute)
	jwksRelease = make(chan struct{})
	cancelCtx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		_, authErr := auth.Authenticate(cancelCtx2, makeTok("dummy-kid"))
		errCh <- authErr
	}()

	<-jwksStarted
	cancel2()
	if err := <-errCh; err == nil {
		t.Fatal("expected canceled caller Authenticate on expired cache to fail")
	}

	blockJWKS.Store(false)
	close(jwksRelease)
	caller, err = auth.Authenticate(context.Background(), makeTok("kid-1"))
	if err != nil {
		t.Fatalf("legitimate Authenticate after expired-cache caller cancellation failed: %v", err)
	}
	if caller.Subject != "okta|alice" {
		t.Fatalf("Subject = %q, want okta|alice", caller.Subject)
	}
}
