package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	internalauth "github.com/agent-farm/agent-farm/internal/auth"
	"github.com/agent-farm/agent-farm/internal/controlplane"
	"github.com/agent-farm/agent-farm/internal/identity"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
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
	if err := extensionsv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme extensionsv1beta1: %v", err)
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
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("POST /v1/sandboxes Cache-Control = %q, want no-store", got)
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
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("POST /v1/sandboxes/resume Cache-Control = %q, want no-store", got)
	}

	// 4. MintToken happy path.
	rec = doPost("/v1/tokens/mint", `{"namespace":"`+aliceNS+`","kennelName":"box-1","port":8080,"method":"GET","path":"/"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/tokens/mint status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("POST /v1/tokens/mint Cache-Control = %q, want no-store", got)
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

type stubChatStreamer struct {
	fn func(ctx context.Context, req controlplane.ChatStreamRequest, onChunk func(string) error) error
}

func (s *stubChatStreamer) Stream(ctx context.Context, req controlplane.ChatStreamRequest, onChunk func(string) error) error {
	return s.fn(ctx, req, onChunk)
}

type stubSecretsWriter struct {
	lastPath    string
	lastPayload map[string]string
	err         error
}

func (s *stubSecretsWriter) WriteMCPCredentials(_ context.Context, backendPath string, payload map[string]string) error {
	if s.err != nil {
		return s.err
	}
	s.lastPath = backendPath
	s.lastPayload = make(map[string]string, len(payload))
	for k, v := range payload {
		s.lastPayload[k] = v
	}
	return nil
}

func findResponseCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

type mutableTokenAuthenticator struct {
	mu     sync.RWMutex
	tokens map[string]controlplane.Caller
}

func (a *mutableTokenAuthenticator) Authenticate(_ context.Context, token string) (controlplane.Caller, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	caller, ok := a.tokens[token]
	if !ok {
		return controlplane.Caller{}, errors.New("invalid token")
	}
	return caller, nil
}

func (a *mutableTokenAuthenticator) set(token string, caller controlplane.Caller) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.tokens == nil {
		a.tokens = make(map[string]controlplane.Caller)
	}
	a.tokens[token] = caller
}

func testMainMockJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	h, err := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	p, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(h) + "." +
		base64.RawURLEncoding.EncodeToString(p) + ".mock-sig"
}

func TestBFFSessionAuthAndCSRF_EndToEnd(t *testing.T) {
	alice := controlplane.Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "core", DisplayName: "Alice"}
	const (
		clientID     = "agentfarm-ui"
		clientSecret = "oidc-client-secret-value"
		redirectURL  = "http://127.0.0.1:8080/auth/callback"
	)

	var (
		idpSrv            *httptest.Server
		recordedChallenge string
		idToken           string
	)
	idpMux := http.NewServeMux()
	idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 idpSrv.URL,
			"authorization_endpoint": idpSrv.URL + "/authorize",
			"token_endpoint":         idpSrv.URL + "/token",
		})
	})
	idpMux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != recordedChallenge {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}
		if r.FormValue("client_secret") != clientSecret {
			http.Error(w, "bad secret", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id_token":   idToken,
			"token_type": "Bearer",
		})
	})
	idpSrv = httptest.NewServer(idpMux)
	defer idpSrv.Close()

	auth := &mutableTokenAuthenticator{}

	now := time.Date(2026, 12, 30, 15, 0, 0, 0, time.UTC)
	secret := bytes.Repeat([]byte("k"), 32)
	sessions, err := controlplane.NewSessionManager(secret, 15*time.Minute, true)
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	sessions.Now = func() time.Time { return now }

	bff, err := controlplane.NewBFFHandler(controlplane.BFFConfig{
		Issuer:            idpSrv.URL,
		ClientID:          clientID,
		ClientSecret:      clientSecret,
		RedirectURL:       redirectURL,
		Sessions:          sessions,
		Verifier:          auth,
		HTTPClient:        idpSrv.Client(),
		AllowInsecureHTTP: true,
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewBFFHandler: %v", err)
	}

	svc := newTestControlPlaneService(t)
	h := NewHandlerWithOptions(svc, auth, HandlerOptions{
		Sessions:   sessions,
		BFFHandler: bff,
	})

	// 1. GET /auth/login redirects to mock IdP with PKCE S256.
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "/auth/login?returnTo=/sandboxes", nil))
	if loginRec.Code != http.StatusFound {
		t.Fatalf("GET /auth/login = %d, want 302", loginRec.Code)
	}
	loc, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse login Location: %v", err)
	}
	state := loc.Query().Get("state")
	nonce := loc.Query().Get("nonce")
	recordedChallenge = loc.Query().Get("code_challenge")
	stateCookie := findResponseCookie(loginRec.Result().Cookies(), controlplane.StateCookieName)
	if state == "" || nonce == "" || recordedChallenge == "" || stateCookie == nil {
		t.Fatalf("missing OIDC login state/nonce/challenge/cookie")
	}
	idToken = testMainMockJWT(t, map[string]any{"sub": alice.Subject, "nonce": nonce})
	auth.set(idToken, alice)

	// 2. GET /auth/callback exchanges code and issues HttpOnly session + CSRF cookies.
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=code-abc&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(stateCookie)
	cbRec := httptest.NewRecorder()
	h.ServeHTTP(cbRec, cbReq)
	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "/sandboxes" {
		t.Fatalf("GET /auth/callback = %d Location=%q, want 302 /sandboxes (body=%s)", cbRec.Code, cbRec.Header().Get("Location"), cbRec.Body.String())
	}
	sessCookie := findResponseCookie(cbRec.Result().Cookies(), controlplane.SessionCookieName)
	csrfCookie := findResponseCookie(cbRec.Result().Cookies(), controlplane.CSRFCookieName)
	if sessCookie == nil || csrfCookie == nil {
		t.Fatalf("expected session + csrf cookies, got %+v", cbRec.Result().Cookies())
	}

	// 3. GET /v1/sandboxes succeeds with session cookie (no CSRF needed for GET).
	listReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
	listReq.AddCookie(sessCookie)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sandboxes with session cookie = %d (%s), want 200", listRec.Code, listRec.Body.String())
	}

	// 4. POST /v1/sandboxes without CSRF header returns 403.
	noCSRFReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/v1/sandboxes", bytes.NewBufferString(`{"profile":"go","name":"box-cookie"}`))
	noCSRFReq.Host = "127.0.0.1:8080"
	noCSRFReq.AddCookie(sessCookie)
	noCSRFReq.AddCookie(csrfCookie)
	noCSRFRec := httptest.NewRecorder()
	h.ServeHTTP(noCSRFRec, noCSRFReq)
	if noCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/sandboxes without CSRF = %d, want 403", noCSRFRec.Code)
	}

	// 5. POST /v1/sandboxes with valid CSRF header + cookie + same-origin Origin returns 200.
	okPostReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/v1/sandboxes", bytes.NewBufferString(`{"profile":"go","name":"box-cookie"}`))
	okPostReq.Host = "127.0.0.1:8080"
	okPostReq.Header.Set("Origin", "http://127.0.0.1:8080")
	okPostReq.Header.Set(controlplane.CSRFHeaderName, csrfCookie.Value)
	okPostReq.AddCookie(sessCookie)
	okPostReq.AddCookie(csrfCookie)
	okPostRec := httptest.NewRecorder()
	h.ServeHTTP(okPostRec, okPostReq)
	if okPostRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/sandboxes with valid CSRF = %d (%s), want 200", okPostRec.Code, okPostRec.Body.String())
	}

	// 6. POST /v1/sandboxes with cross-origin Origin returns 403.
	crossReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/v1/sandboxes", bytes.NewBufferString(`{"profile":"go","name":"box-evil"}`))
	crossReq.Host = "127.0.0.1:8080"
	crossReq.Header.Set("Origin", "https://evil.example.com")
	crossReq.Header.Set(controlplane.CSRFHeaderName, csrfCookie.Value)
	crossReq.AddCookie(sessCookie)
	crossReq.AddCookie(csrfCookie)
	crossRec := httptest.NewRecorder()
	h.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("POST /v1/sandboxes cross-origin = %d, want 403", crossRec.Code)
	}

	// 7. Invalid Bearer header fails closed (401) even when valid session cookie is present.
	badAuthReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
	badAuthReq.Header.Set("Authorization", "Bearer invalid-token")
	badAuthReq.AddCookie(sessCookie)
	badAuthRec := httptest.NewRecorder()
	h.ServeHTTP(badAuthRec, badAuthReq)
	if badAuthRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /v1/sandboxes invalid bearer + valid cookie = %d, want 401", badAuthRec.Code)
	}

	// 8. Expired session returns 401.
	sessions.Now = func() time.Time { return now.Add(16 * time.Minute) }
	expReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
	expReq.AddCookie(sessCookie)
	expRec := httptest.NewRecorder()
	h.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /v1/sandboxes expired session = %d, want 401", expRec.Code)
	}

	// 9. POST /auth/logout clears session cookies.
	sessions.Now = func() time.Time { return now }
	logoutReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/auth/logout", nil)
	logoutReq.Host = "127.0.0.1:8080"
	logoutReq.Header.Set("Origin", "http://127.0.0.1:8080")
	logoutReq.Header.Set(controlplane.CSRFHeaderName, csrfCookie.Value)
	logoutReq.AddCookie(sessCookie)
	logoutReq.AddCookie(csrfCookie)
	logoutRec := httptest.NewRecorder()
	h.ServeHTTP(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusOK {
		t.Fatalf("POST /auth/logout = %d (%s), want 200", logoutRec.Code, logoutRec.Body.String())
	}
	if cleared := findResponseCookie(logoutRec.Result().Cookies(), controlplane.SessionCookieName); cleared == nil || cleared.MaxAge != -1 {
		t.Fatalf("logout did not clear session cookie: %+v", cleared)
	}
}

func TestStep2HTTPWiring_UsersProfilesDryRunKeysChatAndCredentials(t *testing.T) {
	alice := controlplane.Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "core", DisplayName: "Alice"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	gvisor := "gvisor"
	runc := "runc"

	readyKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "dev-box", Namespace: aliceNS, UID: "uid-dev-box"},
		Spec: agentfarmv1alpha1.KennelSpec{
			Profile:       "terminal",
			Owner:         alice.Subject,
			OperatingMode: agentfarmv1alpha1.OperatingModeRunning,
			Presets:       []string{"openui"},
		},
		Status: agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseReady},
	}
	pendingKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "booting-box", Namespace: aliceNS, UID: "uid-booting"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhasePending},
	}
	validTemplate := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "terminal",
			Namespace:   controlplane.TemplateNamespace,
			Annotations: map[string]string{"agentfarm.dev/description": "Terminal sandbox"},
		},
		Spec: extensionsv1beta1.SandboxTemplateSpec{
			SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
				PodTemplate: sandboxv1beta1.PodTemplate{
					Spec: corev1.PodSpec{
						RuntimeClassName: &gvisor,
						Containers: []corev1.Container{{
							Name:  "agent",
							Ports: []corev1.ContainerPort{{ContainerPort: 7681}},
							Resources: corev1.ResourceRequirements{
								Limits: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("4"),
									corev1.ResourceMemory: resource.MustParse("8Gi"),
								},
							},
						}},
					},
				},
			},
		},
	}
	invalidTemplate := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "unsafe", Namespace: controlplane.TemplateNamespace},
		Spec: extensionsv1beta1.SandboxTemplateSpec{
			SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
				PodTemplate: sandboxv1beta1.PodTemplate{
					Spec: corev1.PodSpec{
						RuntimeClassName: &runc,
						Containers:       []corev1.Container{{Name: "agent"}},
					},
				},
			},
		},
	}

	convStore := controlplane.NewMemoryConversationStore()
	secretsWriter := &stubSecretsWriter{}
	svc := newTestControlPlaneService(t, readyKennel, pendingKennel, validTemplate, invalidTemplate)
	svc.ConversationStore = convStore
	svc.SecretsWriter = secretsWriter

	auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{"alice-tok": alice})
	if err != nil {
		t.Fatalf("NewStaticTokenAuthenticator: %v", err)
	}
	authz := &stubAuthorizer{}
	h := NewHandlerWithOptions(svc, auth, HandlerOptions{Authorizer: authz})

	doReq := func(method, target, body string) *httptest.ResponseRecorder {
		var rdr *bytes.Buffer
		if body != "" {
			rdr = bytes.NewBufferString(body)
		} else {
			rdr = &bytes.Buffer{}
		}
		req := httptest.NewRequest(method, target, rdr)
		req.Header.Set("Authorization", "Bearer alice-tok")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. GET /v1/users/me -> 404 before onboard, 200 after onboard.
	if rec := doReq(http.MethodGet, "/v1/users/me", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /v1/users/me before onboard = %d, want 404", rec.Code)
	}
	if rec := doReq(http.MethodPost, "/v1/users/onboard", ""); rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/users/onboard = %d, want 200", rec.Code)
	}
	meRec := doReq(http.MethodGet, "/v1/users/me", "")
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/users/me = %d (%s), want 200", meRec.Code, meRec.Body.String())
	}
	var meResp controlplane.GetUserResponse
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("decode GetUserResponse: %v", err)
	}
	if meResp.Subject != alice.Subject || meResp.Namespace != aliceNS {
		t.Fatalf("unexpected GetUserResponse: %+v", meResp)
	}

	// 2. GET /v1/profiles returns only valid gvisor/kata SandboxTemplates.
	profRec := doReq(http.MethodGet, "/v1/profiles", "")
	if profRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/profiles = %d (%s), want 200", profRec.Code, profRec.Body.String())
	}
	var profResp struct {
		Profiles []controlplane.ProfileSummary `json:"profiles"`
	}
	if err := json.Unmarshal(profRec.Body.Bytes(), &profResp); err != nil {
		t.Fatalf("decode profiles: %v", err)
	}
	if len(profResp.Profiles) != 1 || profResp.Profiles[0].Name != "terminal" || profResp.Profiles[0].DefaultPort != 7681 {
		t.Fatalf("unexpected profiles: %+v", profResp.Profiles)
	}

	// 3. GET/POST/DELETE /v1/keys.
	listKeysRec := doReq(http.MethodGet, "/v1/keys", "")
	if listKeysRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/keys = %d, want 200", listKeysRec.Code)
	}
	createKeyRec := doReq(http.MethodPost, "/v1/keys", `{"name":"zed-laptop"}`)
	if createKeyRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/keys = %d (%s), want 200", createKeyRec.Code, createKeyRec.Body.String())
	}
	if createKeyRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("POST /v1/keys Cache-Control = %q, want no-store", createKeyRec.Header().Get("Cache-Control"))
	}
	var createdKey controlplane.CreateAPIKeyResult
	if err := json.Unmarshal(createKeyRec.Body.Bytes(), &createdKey); err != nil {
		t.Fatalf("decode CreateAPIKeyResult: %v", err)
	}
	if !strings.HasPrefix(createdKey.Secret, controlplane.APIKeyPrefix) || createdKey.Key.ID == "" {
		t.Fatalf("unexpected CreateAPIKeyResult: %+v", createdKey)
	}
	listKeysRec = doReq(http.MethodGet, "/v1/keys", "")
	if strings.Contains(listKeysRec.Body.String(), createdKey.Secret) {
		t.Fatal("GET /v1/keys leaked plaintext API key secret")
	}
	delKeyRec := doReq(http.MethodDelete, "/v1/keys/"+createdKey.Key.ID, "")
	if delKeyRec.Code != http.StatusOK {
		t.Fatalf("DELETE /v1/keys/{id} = %d (%s), want 200", delKeyRec.Code, delKeyRec.Body.String())
	}
	if dupDel := doReq(http.MethodDelete, "/v1/keys/"+createdKey.Key.ID, ""); dupDel.Code != http.StatusNotFound {
		t.Fatalf("second DELETE /v1/keys/{id} = %d, want 404", dupDel.Code)
	}

	// 4. POST /v1/sandboxes/{name}/chat SSE streaming + cancellation persistence invariant.
	svc.ChatStreamer = &stubChatStreamer{
		fn: func(_ context.Context, _ controlplane.ChatStreamRequest, onChunk func(string) error) error {
			if err := onChunk("Hello "); err != nil {
				return err
			}
			return onChunk("OpenUI!")
		},
	}
	chatRec := doReq(http.MethodPost, "/v1/sandboxes/dev-box/chat", `{"message":"hi"}`)
	if chatRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/sandboxes/dev-box/chat = %d (%s), want 200", chatRec.Code, chatRec.Body.String())
	}
	if ct := chatRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("chat Content-Type = %q, want text/event-stream", ct)
	}
	if chatRec.Header().Get("Cache-Control") != "no-cache" || chatRec.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("unexpected SSE headers: Cache-Control=%q X-Accel-Buffering=%q", chatRec.Header().Get("Cache-Control"), chatRec.Header().Get("X-Accel-Buffering"))
	}
	sseBody := chatRec.Body.String()
	wantEvents := []string{
		"event: chunk\ndata: {\"text\":\"Hello \"}\n\n",
		"event: chunk\ndata: {\"text\":\"OpenUI!\"}\n\n",
		"event: done\ndata: {\"done\":true}\n\n",
	}
	for _, ev := range wantEvents {
		if !strings.Contains(sseBody, ev) {
			t.Fatalf("SSE body missing %q\ngot:\n%s", ev, sseBody)
		}
	}
	hist, err := convStore.History(context.Background(), string(readyKennel.UID))
	if err != nil || len(hist) != 2 {
		t.Fatalf("expected 2 persisted turns after completed stream, got (%d, %v)", len(hist), err)
	}

	// Client cancel mid-stream must NOT persist a partial turn.
	cancelCtx, cancel := context.WithCancel(context.Background())
	svc.ChatStreamer = &stubChatStreamer{
		fn: func(ctx context.Context, _ controlplane.ChatStreamRequest, onChunk func(string) error) error {
			_ = onChunk("partial")
			cancel()
			return ctx.Err()
		},
	}
	cancelReq := httptest.NewRequest(http.MethodPost, "/v1/sandboxes/dev-box/chat", bytes.NewBufferString(`{"message":"cancel me"}`)).WithContext(cancelCtx)
	cancelReq.Header.Set("Authorization", "Bearer alice-tok")
	cancelRec := httptest.NewRecorder()
	h.ServeHTTP(cancelRec, cancelReq)
	histAfterCancel, _ := convStore.History(context.Background(), string(readyKennel.UID))
	if len(histAfterCancel) != 2 {
		t.Fatalf("cancelled chat turn was persisted: got %d turns, want 2", len(histAfterCancel))
	}

	// Mid-stream backend error emits SSE event: error and does not persist.
	svc.ChatStreamer = &stubChatStreamer{
		fn: func(_ context.Context, _ controlplane.ChatStreamRequest, onChunk func(string) error) error {
			_ = onChunk("before-fail")
			return errors.New("upstream gateway 502 secret-internal")
		},
	}
	errChatRec := doReq(http.MethodPost, "/v1/sandboxes/dev-box/chat", `{"message":"boom"}`)
	if !strings.Contains(errChatRec.Body.String(), "event: error\n") {
		t.Fatalf("expected SSE error event on mid-stream failure, got: %s", errChatRec.Body.String())
	}
	if strings.Contains(errChatRec.Body.String(), "secret-internal") {
		t.Fatalf("SSE error event leaked internal details: %s", errChatRec.Body.String())
	}

	// Non-Ready kennel returns 412 before starting SSE.
	if rec := doReq(http.MethodPost, "/v1/sandboxes/booting-box/chat", `{"message":"hi"}`); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("chat on Pending kennel = %d, want 412", rec.Code)
	}

	// Whitespace-padded req.Namespace is trimmed consistently with DELETE.
	svc.ChatStreamer = &stubChatStreamer{
		fn: func(_ context.Context, _ controlplane.ChatStreamRequest, onChunk func(string) error) error {
			return onChunk("trimmed-ok")
		},
	}
	trimmedChatRec := doReq(http.MethodPost, "/v1/sandboxes/dev-box/chat", fmt.Sprintf(`{"namespace":"  %s  ","message":"trimmed"}`, aliceNS))
	if trimmedChatRec.Code != http.StatusOK || !strings.Contains(trimmedChatRec.Body.String(), "trimmed-ok") {
		t.Fatalf("POST /v1/sandboxes/dev-box/chat with trimmed namespace = %d (%s), want 200 with trimmed-ok", trimmedChatRec.Code, trimmedChatRec.Body.String())
	}

	// GET /v1/sandboxes/{name}/chat/history returns persisted turns, checks namespace & SAR.
	authz.calls = nil
	histRec := doReq(http.MethodGet, "/v1/sandboxes/dev-box/chat/history", "")
	if histRec.Code != http.StatusOK {
		t.Fatalf("GET /v1/sandboxes/dev-box/chat/history = %d (%s), want 200", histRec.Code, histRec.Body.String())
	}
	if cc := histRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /v1/sandboxes/dev-box/chat/history Cache-Control = %q, want no-store", cc)
	}
	var histResp struct {
		Turns []controlplane.ChatTurn `json:"turns"`
	}
	if err := json.Unmarshal(histRec.Body.Bytes(), &histResp); err != nil {
		t.Fatalf("decode chat history: %v", err)
	}
	if len(histResp.Turns) != 4 || histResp.Turns[2].Content != "trimmed" || histResp.Turns[3].Content != "trimmed-ok" {
		t.Fatalf("unexpected chat history turns: %+v", histResp.Turns)
	}
	if len(authz.calls) != 1 || authz.calls[0].attrs.Verb != "get" || authz.calls[0].attrs.Resource != "kennels" {
		t.Fatalf("chat history SAR call = %+v, want get kennels", authz.calls)
	}
	if badHist := doReq(http.MethodGet, "/v1/sandboxes/dev-box/chat/history?namespace=u-other", ""); badHist.Code != http.StatusForbidden {
		t.Fatalf("GET chat history wrong namespace = %d, want 403", badHist.Code)
	}

	// 5. POST /v1/users/credentials & POST /v1/users/credentials/mcp.
	credRec := doReq(http.MethodPost, "/v1/users/credentials", `{"projectID":"proj-123","credentialsJSON":{"type":"service_account","private_key":"super-secret-cred"}}`)
	if credRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/users/credentials = %d (%s), want 200", credRec.Code, credRec.Body.String())
	}
	if strings.Contains(credRec.Body.String(), "super-secret-cred") {
		t.Fatal("POST /v1/users/credentials echoed credential material")
	}
	var sec corev1.Secret
	if err := svc.Client.Get(context.Background(), types.NamespacedName{Namespace: aliceNS, Name: controlplane.UserCredentialsSecretName}, &sec); err != nil {
		t.Fatalf("expected user-credentials secret: %v", err)
	}
	if string(sec.Data[controlplane.UserCredentialsProjectIDKey]) != "proj-123" {
		t.Fatalf("projectID = %q, want proj-123", string(sec.Data[controlplane.UserCredentialsProjectIDKey]))
	}
	// Also accepts stringified JSON object.
	credStrRec := doReq(http.MethodPost, "/v1/users/credentials", `{"projectID":"proj-456","credentialsJSON":"{\"type\":\"authorized_user\"}"}`)
	if credStrRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/users/credentials (stringified) = %d (%s), want 200", credStrRec.Code, credStrRec.Body.String())
	}
	if badCred := doReq(http.MethodPost, "/v1/users/credentials", `{"projectID":"proj-1","credentialsJSON":"not-json"}`); badCred.Code != http.StatusBadRequest {
		t.Fatalf("invalid credentialsJSON = %d, want 400", badCred.Code)
	}

	mcpRec := doReq(http.MethodPost, "/v1/users/credentials/mcp", `{"credentials":{"GITHUB_TOKEN":"ghp_secret_value"}}`)
	if mcpRec.Code != http.StatusOK {
		t.Fatalf("POST /v1/users/credentials/mcp = %d (%s), want 200", mcpRec.Code, mcpRec.Body.String())
	}
	if strings.Contains(mcpRec.Body.String(), "ghp_secret_value") {
		t.Fatal("POST /v1/users/credentials/mcp echoed MCP secret")
	}
	if !strings.HasPrefix(secretsWriter.lastPath, "teams/core/users/") || secretsWriter.lastPayload["GITHUB_TOKEN"] != "ghp_secret_value" {
		t.Fatalf("unexpected SecretsWriter call: path=%q payload=%+v", secretsWriter.lastPath, secretsWriter.lastPayload)
	}

	// 6. DELETE /v1/sandboxes/{name}?dryRun=true previews without deleting and checks SAR "get".
	authz.calls = nil
	if badDry := doReq(http.MethodDelete, "/v1/sandboxes/dev-box?dryRun=maybe", ""); badDry.Code != http.StatusBadRequest {
		t.Fatalf("DELETE with invalid dryRun = %d, want 400", badDry.Code)
	}
	dryRec := doReq(http.MethodDelete, "/v1/sandboxes/dev-box?dryRun=true", "")
	if dryRec.Code != http.StatusOK {
		t.Fatalf("DELETE dryRun=true = %d (%s), want 200", dryRec.Code, dryRec.Body.String())
	}
	var dryResp controlplane.DeleteSandboxResponse
	if err := json.Unmarshal(dryRec.Body.Bytes(), &dryResp); err != nil {
		t.Fatalf("decode DeleteSandboxResponse: %v", err)
	}
	if dryResp.Status != "dry-run" || len(dryResp.ImpactedResources) < 4 {
		t.Fatalf("unexpected dry-run response: %+v", dryResp)
	}
	if len(authz.calls) != 1 || authz.calls[0].attrs.Verb != "get" {
		t.Fatalf("dryRun SAR verb = %+v, want get", authz.calls)
	}
	// Kennel still exists after dryRun.
	var stillThere agentfarmv1alpha1.Kennel
	if err := svc.Client.Get(context.Background(), types.NamespacedName{Namespace: aliceNS, Name: "dev-box"}, &stillThere); err != nil {
		t.Fatalf("Kennel was deleted during dryRun=true: %v", err)
	}

	// Real DELETE checks SAR "delete" and removes the Kennel.
	authz.calls = nil
	realDelRec := doReq(http.MethodDelete, "/v1/sandboxes/dev-box", "")
	if realDelRec.Code != http.StatusOK {
		t.Fatalf("DELETE dev-box = %d (%s), want 200", realDelRec.Code, realDelRec.Body.String())
	}
	if len(authz.calls) != 1 || authz.calls[0].attrs.Verb != "delete" {
		t.Fatalf("delete SAR verb = %+v, want delete", authz.calls)
	}
}

func TestBuildBFF(t *testing.T) {
	t.Run("disabled when no BFF flags set", func(t *testing.T) {
		sessions, bff, err := buildBFF(bffOptions{}, nil)
		if err != nil || sessions != nil || bff != nil {
			t.Fatalf("buildBFF empty = (%v, %v, %v), want (nil, nil, nil)", sessions, bff, err)
		}
	})

	t.Run("rejects partial configuration", func(t *testing.T) {
		if _, _, err := buildBFF(bffOptions{clientID: "web"}, nil); err == nil {
			t.Fatal("expected error for partial BFF options")
		}
	})

	t.Run("builds session manager and BFFHandler with valid files", func(t *testing.T) {
		var srv *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 srv.URL,
				"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint":         srv.URL + "/token",
			})
		})
		srv = httptest.NewServer(mux)
		defer srv.Close()

		dir := t.TempDir()
		sessFile := filepath.Join(dir, "session.key")
		secFile := filepath.Join(dir, "client.secret")
		if err := os.WriteFile(sessFile, append(bytes.Repeat([]byte("s"), 32), '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(secFile, []byte("my-client-secret\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
			"tok": {Subject: "okta|alice"},
		})
		if err != nil {
			t.Fatal(err)
		}

		sessions, bff, err := buildBFF(bffOptions{
			oktaIssuer:           srv.URL,
			clientID:             "web-client",
			clientSecretFile:     secFile,
			redirectURL:          "http://127.0.0.1:8080/auth/callback",
			sessionSecretFile:    sessFile,
			allowInsecureCookies: true,
			allowInsecureHTTP:    true,
			httpClient:           srv.Client(),
		}, auth)
		if err != nil || sessions == nil || bff == nil {
			t.Fatalf("buildBFF valid = (%v, %v, %v), want non-nil without error", sessions, bff, err)
		}
	})

	t.Run("wires allowInsecureCookies to AllowInsecureLoopbackRedirect with https issuer", func(t *testing.T) {
		var tlsSrv *httptest.Server
		mux := http.NewServeMux()
		mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 tlsSrv.URL,
				"authorization_endpoint": tlsSrv.URL + "/authorize",
				"token_endpoint":         tlsSrv.URL + "/token",
			})
		})
		tlsSrv = httptest.NewTLSServer(mux)
		defer tlsSrv.Close()

		dir := t.TempDir()
		sessFile := filepath.Join(dir, "session.key")
		if err := os.WriteFile(sessFile, bytes.Repeat([]byte("k"), 32), 0o600); err != nil {
			t.Fatal(err)
		}
		auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
			"tok": {Subject: "okta|alice"},
		})
		if err != nil {
			t.Fatal(err)
		}

		// Loopback http:// redirect succeeds when allowInsecureCookies is true (even with allowInsecureHTTP=false).
		sessions, bff, err := buildBFF(bffOptions{
			oktaIssuer:           tlsSrv.URL,
			clientID:             "web-client",
			redirectURL:          "http://127.0.0.1:8080/auth/callback",
			sessionSecretFile:    sessFile,
			allowInsecureCookies: true,
			allowInsecureHTTP:    false,
			httpClient:           tlsSrv.Client(),
		}, auth)
		if err != nil || sessions == nil || bff == nil {
			t.Fatalf("buildBFF loopback redirect with allowInsecureCookies=true = (%v, %v, %v), want success", sessions, bff, err)
		}

		// Non-loopback http:// redirect still fails even when allowInsecureCookies=true.
		if _, _, err := buildBFF(bffOptions{
			oktaIssuer:           tlsSrv.URL,
			clientID:             "web-client",
			redirectURL:          "http://example.com/auth/callback",
			sessionSecretFile:    sessFile,
			allowInsecureCookies: true,
			allowInsecureHTTP:    false,
			httpClient:           tlsSrv.Client(),
		}, auth); err == nil {
			t.Fatal("expected error for non-loopback http:// redirect URL")
		}

		// Loopback http:// redirect fails when allowInsecureCookies=false and allowInsecureHTTP=false.
		if _, _, err := buildBFF(bffOptions{
			oktaIssuer:           tlsSrv.URL,
			clientID:             "web-client",
			redirectURL:          "http://127.0.0.1:8080/auth/callback",
			sessionSecretFile:    sessFile,
			allowInsecureCookies: false,
			allowInsecureHTTP:    false,
			httpClient:           tlsSrv.Client(),
		}, auth); err == nil {
			t.Fatal("expected error for loopback http:// redirect URL when allowInsecureCookies=false")
		}
	})
}

func TestBuildBFF_OktaSplitAudience(t *testing.T) {
	const (
		bffClientID = "okta-bff-web-client"
		apiAudience = "api://default"
		keyID       = "okta-test-key-1"
	)

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}

	signJWT := func(claims map[string]any) string {
		t.Helper()
		headerJSON, err := json.Marshal(map[string]string{
			"alg": "EdDSA",
			"typ": "JWT",
			"kid": keyID,
		})
		if err != nil {
			t.Fatalf("marshal header: %v", err)
		}
		claimsJSON, err := json.Marshal(claims)
		if err != nil {
			t.Fatalf("marshal claims: %v", err)
		}
		signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
		sig := ed25519.Sign(priv, []byte(signingInput))
		return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
	}

	runCase := func(t *testing.T, oktaGroupsClaim, idTokenGroupsKey string) {
		t.Helper()
		now := time.Now().UTC()
		var (
			srv         *httptest.Server
			idToken     string
			accessToken string
		)

		mux := http.NewServeMux()
		mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 srv.URL,
				"jwks_uri":               srv.URL + "/jwks",
				"authorization_endpoint": srv.URL + "/authorize",
				"token_endpoint":         srv.URL + "/token",
			})
		})
		mux.HandleFunc("GET /jwks", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]string{{
					"kty": "OKP",
					"crv": "Ed25519",
					"kid": keyID,
					"use": "sig",
					"alg": "EdDSA",
					"x":   base64.RawURLEncoding.EncodeToString(pub),
				}},
			})
		})
		mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("code") != "code-split" {
				http.Error(w, "invalid grant", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"id_token":     idToken,
				"access_token": accessToken,
				"token_type":   "Bearer",
			})
		})
		srv = httptest.NewServer(mux)
		defer srv.Close()

		// id_token: aud == clientID, carries email/name/groups, NO cid.
		idClaims := map[string]any{
			"iss":            srv.URL,
			"sub":            "okta|alice",
			"aud":            bffClientID,
			"iat":            now.Unix(),
			"exp":            now.Add(15 * time.Minute).Unix(),
			"email":          "alice@example.com",
			"name":           "Alice Example",
			idTokenGroupsKey: []string{"eng", "platform"},
		}
		idToken = signJWT(idClaims)

		// access_token: aud == "api://default", carries cid, NO email/name.
		accessToken = signJWT(map[string]any{
			"iss": srv.URL,
			"sub": "okta|alice",
			"aud": apiAudience,
			"cid": bffClientID,
			"iat": now.Unix(),
			"exp": now.Add(15 * time.Minute).Unix(),
		})

		dir := t.TempDir()
		sessFile := filepath.Join(dir, "session.key")
		secFile := filepath.Join(dir, "client.secret")
		if err := os.WriteFile(sessFile, bytes.Repeat([]byte("k"), 32), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(secFile, []byte("bff-secret"), 0o600); err != nil {
			t.Fatal(err)
		}

		apiAuth, err := internalauth.NewOktaAuthenticator(internalauth.OktaConfig{
			Issuer:            srv.URL,
			Audience:          apiAudience,
			ClientID:          bffClientID,
			GroupsClaim:       oktaGroupsClaim,
			HTTPClient:        srv.Client(),
			AllowInsecureHTTP: true,
		})
		if err != nil {
			t.Fatalf("NewOktaAuthenticator: %v", err)
		}

		sessions, bff, err := buildBFF(bffOptions{
			oktaIssuer:           srv.URL,
			oktaGroupsClaim:      oktaGroupsClaim,
			clientID:             bffClientID,
			clientSecretFile:     secFile,
			redirectURL:          "http://127.0.0.1:8080/auth/callback",
			sessionSecretFile:    sessFile,
			allowInsecureCookies: true,
			allowInsecureHTTP:    true,
			httpClient:           srv.Client(),
		}, apiAuth)
		if err != nil {
			t.Fatalf("buildBFF: %v", err)
		}

		svc := newTestControlPlaneService(t)
		h := NewHandlerWithOptions(svc, apiAuth, HandlerOptions{
			Sessions:   sessions,
			BFFHandler: bff,
		})

		// 1. BFF login + callback verifies id_token and preserves email, name, and groups.
		loginRec := httptest.NewRecorder()
		h.ServeHTTP(loginRec, httptest.NewRequest(http.MethodGet, "/auth/login?returnTo=/sandboxes", nil))
		if loginRec.Code != http.StatusFound {
			t.Fatalf("GET /auth/login = %d, want 302", loginRec.Code)
		}
		loc, err := url.Parse(loginRec.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse Location: %v", err)
		}
		stateCookie := findResponseCookie(loginRec.Result().Cookies(), controlplane.StateCookieName)
		if stateCookie == nil {
			t.Fatal("missing OIDC state cookie")
		}
		idClaims["nonce"] = loc.Query().Get("nonce")
		idToken = signJWT(idClaims)

		cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=code-split&state="+url.QueryEscape(loc.Query().Get("state")), nil)
		cbReq.AddCookie(stateCookie)
		cbRec := httptest.NewRecorder()
		h.ServeHTTP(cbRec, cbReq)
		if cbRec.Code != http.StatusFound {
			t.Fatalf("GET /auth/callback = %d (%s), want 302", cbRec.Code, cbRec.Body.String())
		}
		sessCookie := findResponseCookie(cbRec.Result().Cookies(), controlplane.SessionCookieName)
		if sessCookie == nil {
			t.Fatalf("expected session cookie, got %+v", cbRec.Result().Cookies())
		}

		meReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
		meReq.AddCookie(sessCookie)
		meRec := httptest.NewRecorder()
		h.ServeHTTP(meRec, meReq)
		if meRec.Code != http.StatusOK {
			t.Fatalf("GET /auth/me = %d (%s), want 200", meRec.Code, meRec.Body.String())
		}
		var meResp struct {
			Authenticated bool                `json:"authenticated"`
			Caller        controlplane.Caller `json:"caller"`
		}
		if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
			t.Fatalf("decode /auth/me: %v", err)
		}
		if !meResp.Authenticated ||
			meResp.Caller.Subject != "okta|alice" ||
			meResp.Caller.Email != "alice@example.com" ||
			meResp.Caller.DisplayName != "Alice Example" ||
			len(meResp.Caller.Groups) != 2 ||
			meResp.Caller.Groups[0] != "eng" ||
			meResp.Caller.Groups[1] != "platform" {
			t.Fatalf("unexpected /auth/me response: %+v", meResp)
		}

		// 2. Bearer API request with access_token (aud == api://default, cid == clientID) succeeds.
		atReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
		atReq.Header.Set("Authorization", "Bearer "+accessToken)
		atRec := httptest.NewRecorder()
		h.ServeHTTP(atRec, atReq)
		if atRec.Code != http.StatusOK {
			t.Fatalf("GET /v1/sandboxes with access_token = %d (%s), want 200", atRec.Code, atRec.Body.String())
		}

		// 3. Bearer API request with id_token (aud == clientID, no cid) is rejected with 401.
		idReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
		idReq.Header.Set("Authorization", "Bearer "+idToken)
		idRec := httptest.NewRecorder()
		h.ServeHTTP(idRec, idReq)
		if idRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET /v1/sandboxes with id_token = %d (%s), want 401", idRec.Code, idRec.Body.String())
		}

		// 4. GET /auth/me with Bearer access_token succeeds using the API verifier.
		meATReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
		meATReq.Header.Set("Authorization", "Bearer "+accessToken)
		meATRec := httptest.NewRecorder()
		h.ServeHTTP(meATRec, meATReq)
		if meATRec.Code != http.StatusOK {
			t.Fatalf("GET /auth/me with access_token = %d (%s), want 200", meATRec.Code, meATRec.Body.String())
		}
		var meATResp struct {
			Authenticated bool                `json:"authenticated"`
			Caller        controlplane.Caller `json:"caller"`
		}
		if err := json.Unmarshal(meATRec.Body.Bytes(), &meATResp); err != nil {
			t.Fatalf("decode /auth/me (access_token): %v", err)
		}
		if !meATResp.Authenticated ||
			meATResp.Caller.Subject != "okta|alice" ||
			meATResp.Caller.Email != "" ||
			meATResp.Caller.DisplayName != "" {
			t.Fatalf("unexpected /auth/me (access_token) response: %+v", meATResp)
		}

		// 5. GET /auth/me with Bearer id_token is rejected with 401 (matches /v1/sandboxes).
		meIDReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
		meIDReq.Header.Set("Authorization", "Bearer "+idToken)
		meIDRec := httptest.NewRecorder()
		h.ServeHTTP(meIDRec, meIDReq)
		if meIDRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET /auth/me with id_token = %d (%s), want 401", meIDRec.Code, meIDRec.Body.String())
		}
	}

	t.Run("default groups claim fallback", func(t *testing.T) {
		runCase(t, "", "groups")
	})

	t.Run("custom okta groups claim", func(t *testing.T) {
		runCase(t, "agentfarm_groups", "agentfarm_groups")
	})
}

func TestPresetsHealthAndAdminRoutes_HTTP(t *testing.T) {
	alice := controlplane.Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "platform"}
	admin := controlplane.Caller{Subject: "okta|admin", Email: "admin@example.com", Team: "platform", Groups: []string{"platform-admins"}}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	adminNS := identity.NamespaceForSubject(admin.Subject)

	teamCM := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "team-platform",
			Namespace: controlplane.AdminSystemNamespace,
			Labels:    map[string]string{controlplane.TeamResourceLabelKey: controlplane.TeamResourceLabelValue},
		},
		Data: map[string]string{
			"name":        "platform",
			"members":     `["alice@example.com"]`,
			"leadGroups":  `["team-leads:platform"]`,
			"budgetNotes": "5 sandboxes/user",
		},
	}
	userAlice := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: aliceNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: alice.Subject, Email: alice.Email, Team: "platform"},
		Status:     agentfarmv1alpha1.UserStatus{Namespace: aliceNS},
	}
	userAdmin := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: adminNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: admin.Subject, Email: admin.Email, Team: "platform"},
		Status:     agentfarmv1alpha1.UserStatus{Namespace: adminNS},
	}
	kennelAlice := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "payments-api", Namespace: aliceNS},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject, RequestID: "req_http_1"},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseReady,
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "SandboxReady", Message: "ready", LastTransitionTime: metav1.Now()},
			},
		},
	}

	svc := newTestControlPlaneService(t, teamCM, userAlice, userAdmin, kennelAlice)
	svc.PresetStore = controlplane.NewMemoryPresetStore("OpenUI prompt")
	svc.OTelTraceURLTemplate = "https://otel.example.com/traces/{requestID}"

	auth, err := NewStaticTokenAuthenticator(map[string]controlplane.Caller{
		"alice-tok": alice,
		"admin-tok": admin,
	})
	if err != nil {
		t.Fatalf("NewStaticTokenAuthenticator: %v", err)
	}

	// 1. Fail closed when AdminGroups is empty even for a caller carrying platform-admins group.
	hEmptyAdmin := NewHandler(svc, auth)
	req := httptest.NewRequest(http.MethodGet, "/v1/admin/teams", nil)
	req.Header.Set("Authorization", "Bearer admin-tok")
	rec := httptest.NewRecorder()
	hEmptyAdmin.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET /v1/admin/teams with empty AdminGroups = %d, want 403", rec.Code)
	}

	// Configure AdminGroups and test full surface.
	svc.AdminGroups = []string{"platform-admins"}
	h := NewHandler(svc, auth)

	// 2. GET /v1/users/me reports isAdmin accurately.
	meAlice := httptest.NewRequest(http.MethodGet, "/v1/users/me", nil)
	meAlice.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, meAlice)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"isAdmin":false`) {
		t.Fatalf("alice /v1/users/me = %d %s, want 200 with isAdmin:false", rec.Code, rec.Body.String())
	}

	meAdmin := httptest.NewRequest(http.MethodGet, "/v1/users/me", nil)
	meAdmin.Header.Set("Authorization", "Bearer admin-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, meAdmin)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"isAdmin":true`) {
		t.Fatalf("admin /v1/users/me = %d %s, want 200 with isAdmin:true", rec.Code, rec.Body.String())
	}

	// 3. Presets CRUD + read-only built-in rejection.
	createPresetReq := httptest.NewRequest(http.MethodPost, "/v1/presets", strings.NewReader(`{"kind":"skill","name":"Go Tests","description":"Run go test -race","scope":"personal","content":"Always run go test -race"}`))
	createPresetReq.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, createPresetReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /v1/presets = %d %s", rec.Code, rec.Body.String())
	}
	var createdPreset struct {
		Preset controlplane.PresetDetail `json:"preset"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdPreset); err != nil {
		t.Fatalf("decode created preset: %v", err)
	}
	if createdPreset.Preset.ID == "" {
		t.Fatalf("expected non-empty preset ID")
	}

	delBuiltin := httptest.NewRequest(http.MethodDelete, "/v1/presets/"+controlplane.BuiltinOpenUIPresetID, nil)
	delBuiltin.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delBuiltin)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("DELETE builtin preset = %d, want 403", rec.Code)
	}

	updatePreset := httptest.NewRequest(http.MethodPut, "/v1/presets/"+createdPreset.Preset.ID, strings.NewReader(`{"kind":"skill","name":"Go Race Tests","description":"Updated","scope":"personal","content":"Run go test -race -count=1"}`))
	updatePreset.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, updatePreset)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /v1/presets/{id} = %d %s", rec.Code, rec.Body.String())
	}

	delPreset := httptest.NewRequest(http.MethodDelete, "/v1/presets/"+createdPreset.Preset.ID, nil)
	delPreset.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, delPreset)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE /v1/presets/{id} = %d %s", rec.Code, rec.Body.String())
	}

	// 4. Health activity + requestID lookup.
	actReq := httptest.NewRequest(http.MethodGet, "/v1/health/activity", nil)
	actReq.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, actReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"scope":"namespace"`) {
		t.Fatalf("GET /v1/health/activity = %d %s", rec.Code, rec.Body.String())
	}

	lookupReq := httptest.NewRequest(http.MethodGet, "/v1/health/requests/req_http_1", nil)
	lookupReq.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, lookupReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `https://otel.example.com/traces/req_http_1`) {
		t.Fatalf("GET /v1/health/requests/req_http_1 = %d %s", rec.Code, rec.Body.String())
	}

	badLookup := httptest.NewRequest(http.MethodGet, "/v1/health/requests/bad%20id", nil)
	badLookup.Header.Set("Authorization", "Bearer alice-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, badLookup)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad requestID lookup = %d, want 400", rec.Code)
	}

	// 5. Admin routes: non-admin denied (403), admin allowed.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/admin/teams", ""},
		{http.MethodPut, "/v1/admin/teams/platform", `{"members":[],"leadGroups":[]}`},
		{http.MethodGet, "/v1/admin/users", ""},
		{http.MethodDelete, "/v1/admin/users/" + aliceNS + "?dryRun=true", ""},
		{http.MethodPost, "/v1/admin/users/" + aliceNS + "/force-delete", `{"acknowledgeOrphans":true}`},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer alice-tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-admin %s %s = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Admin happy paths.
	putTeam := httptest.NewRequest(http.MethodPut, "/v1/admin/teams/platform", strings.NewReader(`{"members":["alice@example.com","bob@example.com"],"leadGroups":["team-leads:platform"],"budgetNotes":"updated"}`))
	putTeam.Header.Set("Authorization", "Bearer admin-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, putTeam)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /v1/admin/teams/platform = %d %s", rec.Code, rec.Body.String())
	}

	listUsers := httptest.NewRequest(http.MethodGet, "/v1/admin/users", nil)
	listUsers.Header.Set("Authorization", "Bearer admin-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, listUsers)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), alice.Email) {
		t.Fatalf("GET /v1/admin/users = %d %s", rec.Code, rec.Body.String())
	}

	dryDel := httptest.NewRequest(http.MethodDelete, "/v1/admin/users/"+aliceNS+"?dryRun=true", nil)
	dryDel.Header.Set("Authorization", "Bearer admin-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, dryDel)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"dry-run"`) {
		t.Fatalf("DELETE dryRun /v1/admin/users = %d %s", rec.Code, rec.Body.String())
	}

	forceNoAck := httptest.NewRequest(http.MethodPost, "/v1/admin/users/"+aliceNS+"/force-delete", strings.NewReader(`{"acknowledgeOrphans":false}`))
	forceNoAck.Header.Set("Authorization", "Bearer admin-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, forceNoAck)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("force-delete without ack = %d, want 400", rec.Code)
	}

	forceAck := httptest.NewRequest(http.MethodPost, "/v1/admin/users/"+aliceNS+"/force-delete", strings.NewReader(`{"acknowledgeOrphans":true}`))
	forceAck.Header.Set("Authorization", "Bearer admin-tok")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, forceAck)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"force-deleting"`) {
		t.Fatalf("force-delete with ack = %d %s", rec.Code, rec.Body.String())
	}
}

func TestBuildConversationStore(t *testing.T) {
	// Empty dsnFile defaults to MemoryConversationStore with nil closer.
	store, closer, err := buildConversationStore("pgx", "")
	if err != nil {
		t.Fatalf("buildConversationStore default: %v", err)
	}
	if closer != nil {
		t.Fatal("expected nil closer for default memory conversation store")
	}
	if _, ok := store.(*controlplane.MemoryConversationStore); !ok {
		t.Fatalf("expected *controlplane.MemoryConversationStore, got %T", store)
	}

	// Missing DSN file returns error.
	if _, _, err := buildConversationStore("pgx", filepath.Join(t.TempDir(), "missing.dsn")); err == nil {
		t.Fatal("expected error for missing DSN file")
	}

	// Empty DSN file returns error.
	emptyFile := filepath.Join(t.TempDir(), "empty.dsn")
	if err := os.WriteFile(emptyFile, []byte("   \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := buildConversationStore("pgx", emptyFile); err == nil {
		t.Fatal("expected error for empty DSN file")
	}

	// Unknown driver error never leaks DSN password.
	const secretPass = "SuperSecretConvPassword!"
	dsnFile := filepath.Join(t.TempDir(), "conv.dsn")
	if err := os.WriteFile(dsnFile, []byte("postgres://af:"+secretPass+"@db.internal:5432/af"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = buildConversationStore("nonexistent-driver", dsnFile)
	if err == nil {
		t.Fatal("expected error for unregistered driver")
	}
	if strings.Contains(err.Error(), secretPass) {
		t.Fatalf("CRITICAL: DSN password leaked in buildConversationStore error: %v", err)
	}
}

func TestBuildSecretsWriter(t *testing.T) {
	svc := newTestControlPlaneService(t)

	// Unconfigured backend returns nil, nil.
	w, err := buildSecretsWriter(mcpSecretsOptions{}, svc.Client)
	if err != nil || w != nil {
		t.Fatalf("buildSecretsWriter empty = (%v, %v), want (nil, nil)", w, err)
	}

	// Rejects leftover flags when backend is empty.
	if _, err := buildSecretsWriter(mcpSecretsOptions{endpoint: "https://secrets.example.com"}, svc.Client); err == nil {
		t.Fatal("expected error when --mcp-secrets-endpoint is set without --mcp-secrets-backend")
	}
	if _, err := buildSecretsWriter(mcpSecretsOptions{backend: "vault"}, svc.Client); err == nil {
		t.Fatal("expected error for unsupported backend")
	}

	// Kube backend works with empty or explicit namespace and rejects HTTP-only flags.
	kw, err := buildSecretsWriter(mcpSecretsOptions{backend: "kube", namespace: "mcp-central"}, svc.Client)
	if err != nil {
		t.Fatalf("buildSecretsWriter kube: %v", err)
	}
	kubeWriter, ok := kw.(*controlplane.KubeSecretSecretsWriter)
	if !ok || kubeWriter.Namespace != "mcp-central" {
		t.Fatalf("unexpected kube secrets writer: %#v", kw)
	}
	if _, err := buildSecretsWriter(mcpSecretsOptions{backend: "kube", endpoint: "https://secrets.example.com"}, svc.Client); err == nil {
		t.Fatal("expected error for kube backend with --mcp-secrets-endpoint")
	}

	// HTTP backend validates endpoint, loads token file, and rejects kube-only flags.
	if _, err := buildSecretsWriter(mcpSecretsOptions{backend: "http"}, svc.Client); err == nil {
		t.Fatal("expected error for http backend without endpoint")
	}
	if _, err := buildSecretsWriter(mcpSecretsOptions{backend: "http", endpoint: "http://secrets.example.com"}, svc.Client); err == nil {
		t.Fatal("expected error for non-HTTPS endpoint")
	}
	if _, err := buildSecretsWriter(mcpSecretsOptions{backend: "http", endpoint: "https://secrets.example.com", namespace: "ns"}, svc.Client); err == nil {
		t.Fatal("expected error for http backend with --mcp-secrets-namespace")
	}

	dir := t.TempDir()
	emptyTokFile := filepath.Join(dir, "empty.tok")
	if err := os.WriteFile(emptyTokFile, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := buildSecretsWriter(mcpSecretsOptions{backend: "http", endpoint: "https://secrets.example.com", tokenFile: emptyTokFile}, svc.Client); err == nil {
		t.Fatal("expected error for empty token file")
	}

	tokFile := filepath.Join(dir, "bridge.tok")
	if err := os.WriteFile(tokFile, []byte("  bridge-token-123 \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hw, err := buildSecretsWriter(mcpSecretsOptions{
		backend:   "http",
		endpoint:  "https://secrets.example.com/v1/mcp",
		tokenFile: tokFile,
	}, svc.Client)
	if err != nil {
		t.Fatalf("buildSecretsWriter http: %v", err)
	}
	httpWriter, ok := hw.(*controlplane.HTTPSecretsWriter)
	if !ok || httpWriter.Endpoint != "https://secrets.example.com/v1/mcp" || httpWriter.BearerToken != "bridge-token-123" {
		t.Fatalf("unexpected http secrets writer: %#v", hw)
	}
}
