package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/controlplane"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/agent-sandbox/sandbox-router/authz"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newTestControlPlaneService(t *testing.T, objs ...client.Object) *controlplane.Service {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}
	var seq atomic.Int64
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetUID() == "" {
					obj.SetUID(types.UID(fmt.Sprintf("uid-%d", seq.Add(1))))
				}
				return c.Create(ctx, obj, opts...)
			},
		}).
		Build()

	minter, err := controlplane.GenerateTokenMinter("http-test-kid", time.Hour)
	if err != nil {
		t.Fatalf("GenerateTokenMinter: %v", err)
	}
	return &controlplane.Service{Client: cl, Minter: minter}
}

func TestRequireAuth_FailClosed(t *testing.T) {
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok || caller.Subject == "" {
			t.Error("expected caller in request context")
		}
		w.WriteHeader(http.StatusOK)
	})

	auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
		"valid-token": {Subject: "okta|alice", Email: "alice@example.com"},
	})
	if err != nil {
		t.Fatalf("NewStaticTokenAuthenticator: %v", err)
	}

	tests := []struct {
		name       string
		auth       Authenticator
		authHeader string
		wantStatus int
	}{
		{name: "nil authenticator fails closed", auth: nil, authHeader: "Bearer valid-token", wantStatus: http.StatusUnauthorized},
		{name: "missing header", auth: auth, authHeader: "", wantStatus: http.StatusUnauthorized},
		{name: "wrong scheme", auth: auth, authHeader: "Basic dXNlcjpwYXNz", wantStatus: http.StatusUnauthorized},
		{name: "empty bearer token", auth: auth, authHeader: "Bearer ", wantStatus: http.StatusUnauthorized},
		{name: "whitespace bearer token", auth: auth, authHeader: "Bearer    ", wantStatus: http.StatusUnauthorized},
		{name: "invalid token", auth: auth, authHeader: "Bearer wrong-token", wantStatus: http.StatusUnauthorized},
		{name: "valid token", auth: auth, authHeader: "Bearer valid-token", wantStatus: http.StatusOK},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			RequireAuth(tc.auth, okHandler).ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
		})
	}
}

func TestLoadStaticTokenAuthenticator(t *testing.T) {
	t.Run("valid file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "tokens.json")
		data := `{"tok-1":{"subject":"okta|alice","email":"alice@example.com","team":"eng"}}`
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		auth, err := LoadStaticTokenAuthenticator(p)
		if err != nil {
			t.Fatalf("LoadStaticTokenAuthenticator: %v", err)
		}
		caller, err := auth.Authenticate(context.Background(), "tok-1")
		if err != nil || caller.Subject != "okta|alice" {
			t.Fatalf("Authenticate = (%+v, %v)", caller, err)
		}
	})

	t.Run("rejects empty key or empty subject", func(t *testing.T) {
		p1 := filepath.Join(t.TempDir(), "empty-key.json")
		if err := os.WriteFile(p1, []byte(`{"":{"subject":"okta|alice"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadStaticTokenAuthenticator(p1); err == nil {
			t.Fatal("expected error for empty token key")
		}

		p2 := filepath.Join(t.TempDir(), "empty-sub.json")
		if err := os.WriteFile(p2, []byte(`{"tok-1":{"email":"alice@example.com"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadStaticTokenAuthenticator(p2); err == nil {
			t.Fatal("expected error for empty subject")
		}
	})
}

func TestBuildMinter_FailClosedWithoutSigningKeyOrEphemeralFlag(t *testing.T) {
	if _, err := buildMinter("", "ephemeral-v2", false, time.Hour); err == nil {
		t.Fatal("expected error when neither signing-key-file nor allow-ephemeral-key is set")
	}
	m, err := buildMinter("", "ephemeral-v2", true, time.Hour)
	if err != nil {
		t.Fatalf("buildMinter ephemeral failed: %v", err)
	}
	if m.KeyID() != "ephemeral-v2" {
		t.Fatalf("KeyID = %q, want ephemeral-v2", m.KeyID())
	}
}

func TestHTTPHandler_EndToEndAndErrorMapping(t *testing.T) {
	alice := controlplane.Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "core", DisplayName: "Alice"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	bobNS := identity.NamespaceForSubject("okta|bob")
	now := metav1.Now()

	svc := newTestControlPlaneService(t,
		&agentfarmv1alpha1.Kennel{
			ObjectMeta: metav1.ObjectMeta{Name: "dying", Namespace: aliceNS, UID: "uid-dying", DeletionTimestamp: &now, Finalizers: []string{"test/fin"}},
			Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: alice.Subject},
		},
		&agentfarmv1alpha1.Kennel{
			ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: aliceNS, UID: "uid-foreign"},
			Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|bob"},
		},
	)
	auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
		"alice-tok": alice,
	})
	if err != nil {
		t.Fatalf("NewStaticTokenAuthenticator: %v", err)
	}
	handler := NewHandler(svc, auth)

	// Unauthenticated public endpoints.
	for _, path := range []string{"/healthz", "/readyz", "/.well-known/sandbox-router-keys.json"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
		}
		if path == "/.well-known/sandbox-router-keys.json" {
			if _, err := authz.ParseScopedTokenVerificationKeys(rec.Body.Bytes()); err != nil {
				t.Fatalf("key set endpoint returned invalid key set: %v", err)
			}
		}
	}

	// Mutation endpoints fail closed without auth (401).
	for _, path := range []string{"/v1/users/onboard", "/v1/sandboxes", "/v1/sandboxes/resume", "/v1/tokens/mint"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated POST %s status = %d, want 401", path, rec.Code)
		}
	}

	doPost := func(path string, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer alice-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Onboard user.
	rec := doPost("/v1/users/onboard", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/users/onboard status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 2. CreateSandbox happy path.
	rec = doPost("/v1/sandboxes", `{"profile":"go-1.27","name":"box-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/sandboxes status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var createResp controlplane.CreateSandboxResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatalf("unmarshal createResp: %v", err)
	}
	if createResp.Namespace != aliceNS || createResp.KennelName != "box-1" || createResp.Token == "" {
		t.Fatalf("unexpected createResp: %+v", createResp)
	}

	// 3. ResumeSandbox happy path.
	rec = doPost("/v1/sandboxes/resume", `{"namespace":"`+aliceNS+`","kennelName":"box-1"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/sandboxes/resume status = %d, body = %s", rec.Code, rec.Body.String())
	}

	// 4. MintToken happy path.
	rec = doPost("/v1/tokens/mint", `{"namespace":"`+aliceNS+`","kennelName":"box-1","port":8080,"method":"GET","path":"/"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/tokens/mint status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var mintResp controlplane.MintTokenResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &mintResp); err != nil {
		t.Fatalf("unmarshal mintResp: %v", err)
	}
	if !strings.HasPrefix(mintResp.Token, "v2.http-test-kid.") {
		t.Fatalf("unexpected minted token: %q", mintResp.Token)
	}

	// 5. Error status mappings: 400, 403, 404, 409, 412, unknown JSON field -> 400.
	errorCases := []struct {
		name       string
		path       string
		body       string
		wantStatus int
	}{
		{name: "400 invalid argument", path: "/v1/sandboxes", body: `{"profile":"go","name":"BAD_NAME"}`, wantStatus: http.StatusBadRequest},
		{name: "400 unknown JSON field", path: "/v1/sandboxes", body: `{"profile":"go","name":"ok","unknown":1}`, wantStatus: http.StatusBadRequest},
		{name: "403 permission denied", path: "/v1/tokens/mint", body: `{"namespace":"` + bobNS + `","kennelName":"box-1"}`, wantStatus: http.StatusForbidden},
		{name: "404 not found", path: "/v1/tokens/mint", body: `{"namespace":"` + aliceNS + `","kennelName":"does-not-exist"}`, wantStatus: http.StatusNotFound},
		{name: "409 already exists", path: "/v1/sandboxes", body: `{"profile":"go","name":"foreign"}`, wantStatus: http.StatusConflict},
		{name: "412 failed precondition", path: "/v1/sandboxes/resume", body: `{"namespace":"` + aliceNS + `","kennelName":"dying"}`, wantStatus: http.StatusPreconditionFailed},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			r := doPost(tc.path, tc.body)
			if r.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", r.Code, tc.wantStatus, r.Body.String())
			}
		})
	}

	// 6. Request body > 1 MiB rejected with 413.
	oversized := `{"profile":"go","name":"big","repoURL":"` + strings.Repeat("a", maxRequestBodyBytes+1024) + `"}`
	rec = doPost("/v1/sandboxes", oversized)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", rec.Code)
	}

	// 7. Nil authenticator keeps health/keys open while failing closed on all /v1/* endpoints.
	nilAuthHandler := NewHandler(svc, nil)
	for _, path := range []string{"/healthz", "/readyz", "/.well-known/sandbox-router-keys.json"} {
		r := httptest.NewRecorder()
		nilAuthHandler.ServeHTTP(r, httptest.NewRequest(http.MethodGet, path, nil))
		if r.Code != http.StatusOK {
			t.Fatalf("nil-auth GET %s status = %d, want 200", path, r.Code)
		}
	}
	for _, path := range []string{"/v1/users/onboard", "/v1/sandboxes", "/v1/sandboxes/resume", "/v1/tokens/mint"} {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer alice-tok")
		r := httptest.NewRecorder()
		nilAuthHandler.ServeHTTP(r, req)
		if r.Code != http.StatusUnauthorized {
			t.Fatalf("nil-auth POST %s status = %d, want 401", path, r.Code)
		}
	}

	// 8. Internal errors return 500 without leaking underlying error details.
	brokenSvc := &controlplane.Service{Client: nil, Minter: svc.Minter}
	brokenHandler := NewHandler(brokenSvc, auth)
	req := httptest.NewRequest(http.MethodPost, "/v1/users/onboard", nil)
	req.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	brokenHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("500 test status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "not initialized") {
		t.Fatalf("500 response leaked internal error details: %s", rec.Body.String())
	}
}

func TestNewServer_Timeouts(t *testing.T) {
	srv := newServer(":8080", http.NewServeMux())
	if srv.ReadHeaderTimeout != 10*time.Second ||
		srv.ReadTimeout != 30*time.Second ||
		srv.WriteTimeout != 30*time.Second ||
		srv.IdleTimeout != 60*time.Second {
		t.Fatalf("unexpected server timeouts: %+v", srv)
	}
}

func TestRequireAuth_RejectsDuplicateAuthorizationHeaders(t *testing.T) {
	auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
		"valid-token": {Subject: "okta|alice", Email: "alice@example.com"},
	})
	if err != nil {
		t.Fatalf("NewStaticTokenAuthenticator: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/sandboxes", nil)
	req.Header.Add("Authorization", "Bearer valid-token")
	req.Header.Add("Authorization", "Bearer second-token")
	rec := httptest.NewRecorder()
	RequireAuth(auth, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("duplicate Authorization headers status = %d, want 401", rec.Code)
	}
}

func TestDecodeJSONBody_NilBody(t *testing.T) {
	req := &http.Request{Method: http.MethodPost, Body: nil}
	rec := httptest.NewRecorder()
	var dst map[string]any
	if err := decodeJSONBody(rec, req, &dst); err == nil {
		t.Fatal("expected error for nil request body")
	}
}
