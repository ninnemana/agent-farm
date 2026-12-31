package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	internalauth "github.com/agent-farm/agent-farm/internal/auth"
	"github.com/agent-farm/agent-farm/internal/controlplane"
	"github.com/agent-farm/agent-farm/internal/identity"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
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

type stubAuthorizer struct {
	err   error
	calls []struct {
		caller controlplane.Caller
		attrs  internalauth.ResourceAttributes
	}
}

func (s *stubAuthorizer) Authorize(_ context.Context, caller controlplane.Caller, attrs internalauth.ResourceAttributes) error {
	s.calls = append(s.calls, struct {
		caller controlplane.Caller
		attrs  internalauth.ResourceAttributes
	}{caller: caller, attrs: attrs})
	return s.err
}

func TestNewHandlerWithAuthorizer(t *testing.T) {
	alice := controlplane.Caller{
		Subject:     "okta|alice",
		Email:       "alice@example.com",
		Team:        "core",
		DisplayName: "Alice",
		Groups:      []string{"devs"},
	}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
		"alice-tok": alice,
	})
	if err != nil {
		t.Fatalf("NewStaticTokenAuthenticator: %v", err)
	}

	doPost := func(h http.Handler, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer alice-tok")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("SAR allow lets sandboxes, resume, and mint succeed with exact attributes", func(t *testing.T) {
		svc := newTestControlPlaneService(t)
		authz := &stubAuthorizer{}
		h := NewHandlerWithAuthorizer(svc, auth, authz)

		rec := doPost(h, "/v1/sandboxes", `{"profile":"go-1.27","name":"box-1"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /v1/sandboxes = %d (%s), want 200", rec.Code, rec.Body.String())
		}
		rec = doPost(h, "/v1/sandboxes/resume", `{"namespace":"`+aliceNS+`","kennelName":"box-1"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /v1/sandboxes/resume = %d (%s), want 200", rec.Code, rec.Body.String())
		}
		rec = doPost(h, "/v1/tokens/mint", `{"namespace":"`+aliceNS+`","kennelName":"box-1"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /v1/tokens/mint = %d (%s), want 200", rec.Code, rec.Body.String())
		}

		want := []internalauth.ResourceAttributes{
			{Namespace: aliceNS, Group: "control-plane.agentfarm.dev", Resource: "kennels", Verb: "create", Name: "box-1"},
			{Namespace: aliceNS, Group: "control-plane.agentfarm.dev", Resource: "kennels", Verb: "patch", Name: "box-1"},
			{Namespace: aliceNS, Group: "control-plane.agentfarm.dev", Resource: "kennels", Verb: "get", Name: "box-1"},
		}
		if len(authz.calls) != len(want) {
			t.Fatalf("authz calls = %d, want %d", len(authz.calls), len(want))
		}
		for i, w := range want {
			if authz.calls[i].attrs != w {
				t.Errorf("call[%d] attrs = %+v, want %+v", i, authz.calls[i].attrs, w)
			}
			if authz.calls[i].caller.Subject != alice.Subject {
				t.Errorf("call[%d] subject = %q, want %q", i, authz.calls[i].caller.Subject, alice.Subject)
			}
		}
	})

	t.Run("SAR deny blocks mutations with 403 and still allows onboard", func(t *testing.T) {
		suspended := &agentfarmv1alpha1.Kennel{
			ObjectMeta: metav1.ObjectMeta{Name: "sleeping", Namespace: aliceNS, UID: "uid-sleeping"},
			Spec: agentfarmv1alpha1.KennelSpec{
				Profile:       "go-1.27",
				Owner:         alice.Subject,
				OperatingMode: agentfarmv1alpha1.OperatingModeSuspended,
			},
		}
		svc := newTestControlPlaneService(t, suspended)
		authz := &stubAuthorizer{err: fmt.Errorf("%w: sar denied", controlplane.ErrPermissionDenied)}
		h := NewHandlerWithAuthorizer(svc, auth, authz)

		// Onboard does NOT require SAR.
		rec := doPost(h, "/v1/users/onboard", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /v1/users/onboard with SAR deny = %d (%s), want 200", rec.Code, rec.Body.String())
		}
		if len(authz.calls) != 0 {
			t.Fatalf("onboard invoked authorizer %d times, want 0", len(authz.calls))
		}

		// CreateSandbox blocked before Kennel creation.
		rec = doPost(h, "/v1/sandboxes", `{"profile":"go-1.27","name":"blocked-box"}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /v1/sandboxes = %d, want 403", rec.Code)
		}
		var created agentfarmv1alpha1.Kennel
		if err := svc.Client.Get(context.Background(), types.NamespacedName{Namespace: aliceNS, Name: "blocked-box"}, &created); err == nil {
			t.Fatal("Kennel was created despite SAR denial")
		}

		// ResumeSandbox blocked before Kennel mutation.
		rec = doPost(h, "/v1/sandboxes/resume", `{"namespace":"`+aliceNS+`","kennelName":"sleeping"}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /v1/sandboxes/resume = %d, want 403", rec.Code)
		}
		var afterResume agentfarmv1alpha1.Kennel
		if err := svc.Client.Get(context.Background(), types.NamespacedName{Namespace: aliceNS, Name: "sleeping"}, &afterResume); err != nil {
			t.Fatalf("get sleeping kennel: %v", err)
		}
		if afterResume.Spec.OperatingMode != agentfarmv1alpha1.OperatingModeSuspended {
			t.Fatalf("Kennel OperatingMode = %q, want Suspended (mutated despite SAR denial)", afterResume.Spec.OperatingMode)
		}

		// MintToken blocked with 403.
		rec = doPost(h, "/v1/tokens/mint", `{"namespace":"`+aliceNS+`","kennelName":"sleeping"}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST /v1/tokens/mint = %d, want 403", rec.Code)
		}
	})

	t.Run("SAR internal error returns 500 without leaking details", func(t *testing.T) {
		svc := newTestControlPlaneService(t)
		authz := &stubAuthorizer{err: errors.New("secret-backend-failure")}
		h := NewHandlerWithAuthorizer(svc, auth, authz)
		rec := doPost(h, "/v1/sandboxes", `{"profile":"go-1.27","name":"box-1"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("POST /v1/sandboxes = %d, want 500", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret-backend-failure") {
			t.Fatalf("500 response leaked SAR error details: %s", rec.Body.String())
		}
	})

	t.Run("SAR EvaluationError returns 500 with generic message without leaking evaluation error", func(t *testing.T) {
		svc := newTestControlPlaneService(t)
		cs := k8sfake.NewSimpleClientset()
		cs.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
			sar := action.(k8stesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview).DeepCopy()
			sar.Status = authorizationv1.SubjectAccessReviewStatus{
				Allowed:         false,
				Denied:          false,
				Reason:          "",
				EvaluationError: "internal-webhook-policy-crash: dial tcp 10.96.0.42:8443: i/o timeout",
			}
			return true, sar, nil
		})
		sarAuthorizer, err := internalauth.NewSARAuthorizer(cs.AuthorizationV1().SubjectAccessReviews())
		if err != nil {
			t.Fatalf("NewSARAuthorizer: %v", err)
		}
		h := NewHandlerWithAuthorizer(svc, auth, sarAuthorizer)
		rec := doPost(h, "/v1/sandboxes", `{"profile":"go-1.27","name":"box-1"}`)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("POST /v1/sandboxes = %d (%s), want 500", rec.Code, rec.Body.String())
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error body: %v (%s)", err, rec.Body.String())
		}
		if body["error"] != "internal server error" {
			t.Fatalf("error body = %q, want %q", body["error"], "internal server error")
		}
		if strings.Contains(rec.Body.String(), "internal-webhook-policy-crash") || strings.Contains(rec.Body.String(), "10.96.0.42") {
			t.Fatalf("500 response leaked SAR EvaluationError: %s", rec.Body.String())
		}
	})

	t.Run("validates inputs and caller namespace binding before invoking SAR", func(t *testing.T) {
		bobNS := identity.NamespaceForSubject("okta|bob")
		svc := newTestControlPlaneService(t)
		authz := &stubAuthorizer{err: fmt.Errorf("%w: should not be called", controlplane.ErrPermissionDenied)}
		h := NewHandlerWithAuthorizer(svc, auth, authz)

		cases := []struct {
			name       string
			path       string
			body       string
			wantStatus int
		}{
			{name: "sandboxes empty body", path: "/v1/sandboxes", body: `{}`, wantStatus: http.StatusBadRequest},
			{name: "sandboxes invalid name", path: "/v1/sandboxes", body: `{"profile":"go-1.27","name":"BAD_NAME"}`, wantStatus: http.StatusBadRequest},
			{name: "resume empty object", path: "/v1/sandboxes/resume", body: `{}`, wantStatus: http.StatusBadRequest},
			{name: "resume missing kennelName", path: "/v1/sandboxes/resume", body: `{"namespace":"` + aliceNS + `"}`, wantStatus: http.StatusBadRequest},
			{name: "resume missing namespace", path: "/v1/sandboxes/resume", body: `{"kennelName":"box-1"}`, wantStatus: http.StatusBadRequest},
			{name: "resume foreign namespace kube-system", path: "/v1/sandboxes/resume", body: `{"namespace":"kube-system","kennelName":"box-1"}`, wantStatus: http.StatusForbidden},
			{name: "resume another user namespace", path: "/v1/sandboxes/resume", body: `{"namespace":"` + bobNS + `","kennelName":"box-1"}`, wantStatus: http.StatusForbidden},
			{name: "mint empty object", path: "/v1/tokens/mint", body: `{}`, wantStatus: http.StatusBadRequest},
			{name: "mint missing kennelName", path: "/v1/tokens/mint", body: `{"namespace":"` + aliceNS + `"}`, wantStatus: http.StatusBadRequest},
			{name: "mint missing namespace", path: "/v1/tokens/mint", body: `{"kennelName":"box-1"}`, wantStatus: http.StatusBadRequest},
			{name: "mint foreign namespace kube-system", path: "/v1/tokens/mint", body: `{"namespace":"kube-system","kennelName":"box-1"}`, wantStatus: http.StatusForbidden},
			{name: "mint another user namespace", path: "/v1/tokens/mint", body: `{"namespace":"` + bobNS + `","kennelName":"box-1"}`, wantStatus: http.StatusForbidden},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				before := len(authz.calls)
				rec := doPost(h, tc.path, tc.body)
				if rec.Code != tc.wantStatus {
					t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
				}
				if len(authz.calls) != before {
					t.Fatalf("SAR was invoked %d times, want 0", len(authz.calls)-before)
				}
			})
		}
	})
}

func TestBuildAuthenticator(t *testing.T) {
	t.Run("returns nil fail-closed when neither configured", func(t *testing.T) {
		auth, err := buildAuthenticator(authOptions{})
		if err != nil {
			t.Fatalf("buildAuthenticator empty: %v", err)
		}
		if auth != nil {
			t.Fatalf("expected nil authenticator when neither configured, got %T", auth)
		}
	})

	t.Run("rejects configuring both okta-issuer and bearer-tokens-file", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "tokens.json")
		if err := os.WriteFile(p, []byte(`{"tok-1":{"subject":"okta|alice"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := buildAuthenticator(authOptions{
			bearerTokensFile: p,
			oktaIssuer:       "https://issuer.example.com",
			oktaAudience:     "api://default",
		}); err == nil {
			t.Fatal("expected error when both okta-issuer and bearer-tokens-file are set")
		}
	})

	t.Run("rejects okta-issuer without okta-audience", func(t *testing.T) {
		if _, err := buildAuthenticator(authOptions{
			oktaIssuer: "https://issuer.example.com",
		}); err == nil {
			t.Fatal("expected error when okta-issuer set without okta-audience")
		}
	})

	t.Run("builds OktaAuthenticator when okta-issuer and okta-audience set", func(t *testing.T) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		var srv *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":   srv.URL,
				"jwks_uri": srv.URL + "/keys",
			})
		})
		mux.HandleFunc("/keys", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "OKP",
					"crv": "Ed25519",
					"kid": "k1",
					"use": "sig",
					"alg": "EdDSA",
					"x":   base64.RawURLEncoding.EncodeToString(pub),
				}},
			})
		})
		srv = httptest.NewTLSServer(mux)
		defer srv.Close()

		auth, err := buildAuthenticator(authOptions{
			oktaIssuer:      srv.URL,
			oktaAudience:    "api://sandbox",
			oktaClientID:    "cli-1",
			oktaGroupsClaim: "groups",
			oktaHTTPClient:  srv.Client(),
		})
		if err != nil {
			t.Fatalf("buildAuthenticator okta: %v", err)
		}
		if _, ok := auth.(*internalauth.OktaAuthenticator); !ok {
			t.Fatalf("expected *internalauth.OktaAuthenticator, got %T", auth)
		}

		hdr, _ := json.Marshal(map[string]any{"alg": "EdDSA", "kid": "k1", "typ": "JWT"})
		pay, _ := json.Marshal(map[string]any{
			"iss": srv.URL,
			"aud": "api://sandbox",
			"cid": "cli-1",
			"sub": "okta|alice",
			"exp": time.Now().Add(5 * time.Minute).Unix(),
		})
		input := base64.RawURLEncoding.EncodeToString(hdr) + "." + base64.RawURLEncoding.EncodeToString(pay)
		tok := input + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, []byte(input)))
		caller, err := auth.Authenticate(context.Background(), tok)
		if err != nil || caller.Subject != "okta|alice" {
			t.Fatalf("Authenticate = (%+v, %v), want okta|alice", caller, err)
		}
	})
}

func TestMetricsHandlerAndServer(t *testing.T) {
	handler := newMetricsHandler()
	controlplane.RecordTokenMint(controlplane.TokenMintResultSuccess)

	// GET /metrics returns 200 OK with Prometheus exposition format.
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/plain") && !strings.Contains(ct, "openmetrics") {
		t.Fatalf("GET /metrics Content-Type = %q, want Prometheus exposition type", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "# HELP") || !strings.Contains(body, "# TYPE") {
		t.Fatalf("GET /metrics body does not look like Prometheus exposition format: %q", body[:min(len(body), 200)])
	}
	if !strings.Contains(body, "agentfarm_token_mint_total") || !strings.Contains(body, `agentfarm_token_mint_total{result="success"}`) {
		t.Fatalf("GET /metrics body missing agentfarm_token_mint_total series: %q", body)
	}

	// POST /metrics is rejected with 405 Method Not Allowed.
	postRec := httptest.NewRecorder()
	handler.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics status = %d, want 405", postRec.Code)
	}

	// Unrelated path returns 404.
	notFoundRec := httptest.NewRecorder()
	handler.ServeHTTP(notFoundRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if notFoundRec.Code != http.StatusNotFound {
		t.Fatalf("GET /healthz on metrics mux status = %d, want 404", notFoundRec.Code)
	}

	// newMetricsServer enforces explicit HTTP timeouts.
	srv := newMetricsServer(":9090")
	if srv.Addr != ":9090" {
		t.Fatalf("metrics server Addr = %q, want :9090", srv.Addr)
	}
	if srv.ReadHeaderTimeout != 10*time.Second ||
		srv.ReadTimeout != 30*time.Second ||
		srv.WriteTimeout != 30*time.Second ||
		srv.IdleTimeout != 60*time.Second {
		t.Fatalf("unexpected metrics server timeouts: %+v", srv)
	}
	if srv.Handler == nil {
		t.Fatal("metrics server Handler is nil")
	}

	// Main API handler must NOT expose /metrics.
	svc := newTestControlPlaneService(t)
	apiHandler := NewHandlerWithAuthorizer(svc, nil, nil)
	apiRec := httptest.NewRecorder()
	apiHandler.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if apiRec.Code != http.StatusNotFound {
		t.Fatalf("GET /metrics on API handler status = %d, want 404", apiRec.Code)
	}
}

func TestPublishRouterKeys_StartupHelper(t *testing.T) {
	svc := newTestControlPlaneService(t)
	cmName, err := publishRouterKeys(
		context.Background(),
		svc.Client,
		svc.Minter,
		controlplane.DefaultRouterKeysNamespace,
		controlplane.DefaultRouterKeysPrefix,
		"",
	)
	if err != nil {
		t.Fatalf("publishRouterKeys failed: %v", err)
	}
	if !strings.HasPrefix(cmName, controlplane.DefaultRouterKeysPrefix) {
		t.Fatalf("cmName = %q, want prefix %q", cmName, controlplane.DefaultRouterKeysPrefix)
	}
	var cm corev1.ConfigMap
	if err := svc.Client.Get(context.Background(), types.NamespacedName{
		Namespace: controlplane.DefaultRouterKeysNamespace,
		Name:      cmName,
	}, &cm); err != nil {
		t.Fatalf("Get published ConfigMap: %v", err)
	}
	if cm.Data[controlplane.DefaultRouterKeysDataKey] == "" {
		t.Fatal("published ConfigMap missing keys.json")
	}
}

func TestValidateOrphanSweeperConfig(t *testing.T) {
	cases := []struct {
		name        string
		interval    time.Duration
		gracePeriod time.Duration
		wantErr     string
	}{
		{
			name:        "zero grace period rejected",
			interval:    15 * time.Minute,
			gracePeriod: 0,
			wantErr:     "--orphan-grace-period must be positive",
		},
		{
			name:        "negative grace period rejected",
			interval:    15 * time.Minute,
			gracePeriod: -1 * time.Second,
			wantErr:     "--orphan-grace-period must be positive",
		},
		{
			name:        "zero interval rejected",
			interval:    0,
			gracePeriod: time.Hour,
			wantErr:     "--orphan-sweep-interval must be positive",
		},
		{
			name:        "negative interval rejected",
			interval:    -5 * time.Second,
			gracePeriod: time.Hour,
			wantErr:     "--orphan-sweep-interval must be positive",
		},
		{
			name:        "positive values accepted",
			interval:    time.Second,
			gracePeriod: time.Second,
		},
		{
			name:        "defaults accepted",
			interval:    controlplane.DefaultOrphanSweepInterval,
			gracePeriod: controlplane.DefaultOrphanGracePeriod,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateOrphanSweeperConfig(tc.interval, tc.gracePeriod)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("validateOrphanSweeperConfig(%v, %v) unexpected error: %v", tc.interval, tc.gracePeriod, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("validateOrphanSweeperConfig(%v, %v) error = %v, want substring %q", tc.interval, tc.gracePeriod, err, tc.wantErr)
			}
		})
	}
}

func TestSandboxLifecycleAndEmbeddedWebUI(t *testing.T) {
	aliceNS := identity.NamespaceForSubject("okta|alice")
	auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
		"alice-tok": {Subject: "okta|alice", Email: "alice@example.com", Team: "eng"},
	})
	if err != nil {
		t.Fatalf("NewStaticTokenAuthenticator: %v", err)
	}

	svc := newTestControlPlaneService(t, &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "payments-api",
			Namespace: aliceNS,
			UID:       types.UID("uid-payments"),
		},
		Spec: agentfarmv1alpha1.KennelSpec{
			Profile:       "terminal",
			Owner:         "okta|alice",
			OperatingMode: agentfarmv1alpha1.OperatingModeRunning,
		},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseReady,
		},
	})
	h := NewHandler(svc, auth)

	// 1. Embedded Web UI serves at / with strict CSP.
	uiReq := httptest.NewRequest(http.MethodGet, "/", nil)
	uiRec := httptest.NewRecorder()
	h.ServeHTTP(uiRec, uiReq)
	if uiRec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", uiRec.Code)
	}
	if !strings.Contains(uiRec.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("missing strict CSP on GET /: %q", uiRec.Header().Get("Content-Security-Policy"))
	}

	// 2. GET /v1/sandboxes lists caller's Kennels.
	listReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
	listReq.Header.Set("Authorization", "Bearer alice-tok")
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sandboxes = %d (%s), want 200", listRec.Code, listRec.Body.String())
	}
	var listBody struct {
		Sandboxes []controlplane.SandboxSummary `json:"sandboxes"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listBody.Sandboxes) != 1 || listBody.Sandboxes[0].Name != "payments-api" {
		t.Fatalf("unexpected sandboxes list: %+v", listBody.Sandboxes)
	}

	// 3. GET /v1/sandboxes/{name} returns single sandbox.
	getReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes/payments-api", nil)
	getReq.Header.Set("Authorization", "Bearer alice-tok")
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sandboxes/payments-api = %d (%s), want 200", getRec.Code, getRec.Body.String())
	}

	// 4. POST /v1/sandboxes/suspend patches OperatingMode to Suspended.
	suspReq := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/suspend", bytes.NewBufferString(fmt.Sprintf(`{"namespace":%q,"kennelName":"payments-api"}`, aliceNS)))
	suspReq.Header.Set("Authorization", "Bearer alice-tok")
	suspRec := httptest.NewRecorder()
	h.ServeHTTP(suspRec, suspReq)
	if suspRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/sandboxes/suspend = %d (%s), want 200", suspRec.Code, suspRec.Body.String())
	}

	// 5. DELETE /v1/sandboxes/{name} deletes owned Kennel.
	delReq := httptest.NewRequest(http.MethodDelete, "/v1/sandboxes/payments-api", nil)
	delReq.Header.Set("Authorization", "Bearer alice-tok")
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /v1/sandboxes/payments-api = %d (%s), want 200", delRec.Code, delRec.Body.String())
	}
}
