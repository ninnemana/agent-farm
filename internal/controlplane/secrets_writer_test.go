package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newSecretsWriterFakeClient(t *testing.T, funcs interceptor.Funcs, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...)
	if funcs.Patch != nil || funcs.Create != nil || funcs.Get != nil {
		b = b.WithInterceptorFuncs(funcs)
	}
	return b.Build()
}

func TestValidateMCPBackendPath(t *testing.T) {
	valid := []string{
		"users/abcdef123456/mcp",
		"teams/platform/users/abcdef123456/mcp",
		"custom/path/item_1",
	}
	for _, p := range valid {
		if err := validateMCPBackendPath(p); err != nil {
			t.Errorf("validateMCPBackendPath(%q) unexpected error: %v", p, err)
		}
	}

	invalid := []string{
		"",
		"/users/abc/mcp",
		"users/abc/mcp/",
		"users//abc/mcp",
		"users/../etc/passwd",
		"../secret",
		"users/./mcp",
		"users/abc def/mcp",
		"users/abc\t/mcp",
		"users/abc\n/mcp",
		"users/abc\x00/mcp",
		`users\abc\mcp`,
	}
	for _, p := range invalid {
		if err := validateMCPBackendPath(p); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("validateMCPBackendPath(%q) err = %v, want ErrInvalidArgument", p, err)
		}
	}
}

func TestKubeSecretSecretsWriter_CreateUpdateAndCentralNamespace(t *testing.T) {
	ctx := context.Background()
	var patchCalled bool
	var sawResourceVersionInPatch bool

	cl := newSecretsWriterFakeClient(t, interceptor.Funcs{
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			patchCalled = true
			data, err := patch.Data(obj)
			if err != nil {
				return err
			}
			if strings.Contains(string(data), "resourceVersion") {
				sawResourceVersionInPatch = true
			}
			return c.Patch(ctx, obj, patch, opts...)
		},
	})

	// 1. Default user namespace derived from backendPath when Namespace == "".
	writer, err := NewKubeSecretSecretsWriter(cl, "")
	if err != nil {
		t.Fatalf("NewKubeSecretSecretsWriter: %v", err)
	}

	backendPath := "teams/platform/users/abcdef123456/mcp"
	wantName := kubeSecretNameForBackendPath(backendPath)
	if errs := validation.IsDNS1123Label(wantName); len(errs) > 0 {
		t.Fatalf("secret name %q is not a valid DNS-1123 label: %v", wantName, errs)
	}

	if err := writer.WriteMCPCredentials(ctx, backendPath, map[string]string{"GITHUB_TOKEN": "ghp_v1"}); err != nil {
		t.Fatalf("WriteMCPCredentials create: %v", err)
	}

	var sec corev1.Secret
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "u-abcdef123456", Name: wantName}, &sec); err != nil {
		t.Fatalf("Get created secret: %v", err)
	}
	if sec.Labels[managedByLabelKey] != managedByControlPlane {
		t.Fatalf("unexpected labels: %+v", sec.Labels)
	}
	if sec.Annotations[MCPBackendPathAnnotation] != backendPath {
		t.Fatalf("unexpected annotations: %+v", sec.Annotations)
	}
	if string(sec.Data["GITHUB_TOKEN"]) != "ghp_v1" {
		t.Fatalf("unexpected secret data: %q", string(sec.Data["GITHUB_TOKEN"]))
	}

	// 2. Second write patches existing secret with optimistic locking.
	if err := writer.WriteMCPCredentials(ctx, backendPath, map[string]string{"GITHUB_TOKEN": "ghp_v2", "LINEAR_KEY": "lin_2"}); err != nil {
		t.Fatalf("WriteMCPCredentials update: %v", err)
	}
	if !patchCalled || !sawResourceVersionInPatch {
		t.Fatalf("expected optimistic-lock patch (patchCalled=%v, sawRV=%v)", patchCalled, sawResourceVersionInPatch)
	}
	var updated corev1.Secret
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "u-abcdef123456", Name: wantName}, &updated); err != nil {
		t.Fatalf("Get updated secret: %v", err)
	}
	if string(updated.Data["GITHUB_TOKEN"]) != "ghp_v2" || string(updated.Data["LINEAR_KEY"]) != "lin_2" {
		t.Fatalf("updated secret data mismatch: %+v", updated.Data)
	}

	// 3. Central configured namespace overrides user namespace derivation.
	centralWriter, err := NewKubeSecretSecretsWriter(cl, "agent-secrets")
	if err != nil {
		t.Fatalf("NewKubeSecretSecretsWriter central: %v", err)
	}
	customPath := "custom/org/mcp"
	if err := centralWriter.WriteMCPCredentials(ctx, customPath, map[string]string{"TOKEN": "central-val"}); err != nil {
		t.Fatalf("central WriteMCPCredentials: %v", err)
	}
	var centralSec corev1.Secret
	if err := cl.Get(ctx, types.NamespacedName{Namespace: "agent-secrets", Name: kubeSecretNameForBackendPath(customPath)}, &centralSec); err != nil {
		t.Fatalf("Get central secret: %v", err)
	}
	if string(centralSec.Data["TOKEN"]) != "central-val" {
		t.Fatalf("central secret data mismatch")
	}
}

func TestKubeSecretSecretsWriter_ValidationAndErrorRedaction(t *testing.T) {
	const secretVal = "SUPER_SECRET_MCP_VALUE_999"
	cl := newSecretsWriterFakeClient(t, interceptor.Funcs{
		Create: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.CreateOption) error {
			return apierrors.NewInternalError(errors.New("simulated echo: " + secretVal))
		},
	})
	writer, err := NewKubeSecretSecretsWriter(cl, "mcp-ns")
	if err != nil {
		t.Fatalf("NewKubeSecretSecretsWriter: %v", err)
	}

	// Rejects invalid path, empty payload, invalid secret key.
	if err := writer.WriteMCPCredentials(context.Background(), "../bad", map[string]string{"K": "v"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("bad path err = %v, want ErrInvalidArgument", err)
	}
	if err := writer.WriteMCPCredentials(context.Background(), "users/abc/mcp", nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty payload err = %v, want ErrInvalidArgument", err)
	}
	if err := writer.WriteMCPCredentials(context.Background(), "users/abc/mcp", map[string]string{"bad/key": "v"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid secret key err = %v, want ErrInvalidArgument", err)
	}

	// Rejects non-user path when Namespace == "".
	noNSWriter, _ := NewKubeSecretSecretsWriter(cl, "")
	if err := noNSWriter.WriteMCPCredentials(context.Background(), "other/path", map[string]string{"K": "v"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("underivable namespace err = %v, want ErrInvalidArgument", err)
	}

	// Secret values are never leaked in error messages.
	createErr := writer.WriteMCPCredentials(context.Background(), "users/abc/mcp", map[string]string{"TOKEN": secretVal})
	if createErr == nil {
		t.Fatal("expected create error")
	}
	if strings.Contains(createErr.Error(), secretVal) {
		t.Fatalf("CRITICAL: secret value leaked in KubeSecretSecretsWriter error: %v", createErr)
	}

	// Deterministic collision-free naming for very long and near-identical paths.
	longPath := "teams/" + strings.Repeat("platform-", 12) + "/users/abcdef123456/mcp"
	longName := kubeSecretNameForBackendPath(longPath)
	if len(longName) > 63 || len(validation.IsDNS1123Label(longName)) > 0 {
		t.Fatalf("long secret name invalid: %q (len=%d)", longName, len(longName))
	}
	n1 := kubeSecretNameForBackendPath("users/a_b/mcp")
	n2 := kubeSecretNameForBackendPath("users/a-b/mcp")
	if n1 == n2 {
		t.Fatalf("expected distinct secret names for distinct paths, both got %q", n1)
	}

	// Optimistic lock conflict propagates cleanly without leaking secrets or mangling short payload values.
	conflictCl := newSecretsWriterFakeClient(t, interceptor.Funcs{
		Patch: func(_ context.Context, _ client.WithWatch, _ client.Object, _ client.Patch, _ ...client.PatchOption) error {
			return apierrors.NewConflict(schema.GroupResource{Resource: "secrets"}, "sec", errors.New("rv mismatch"))
		},
	}, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: "mcp-ns", Name: kubeSecretNameForBackendPath("users/abc/mcp")},
	})
	conflictWriter, _ := NewKubeSecretSecretsWriter(conflictCl, "mcp-ns")
	conflictErr := conflictWriter.WriteMCPCredentials(context.Background(), "users/abc/mcp", map[string]string{
		"K":      secretVal,
		"SHORT":  "v",
		"FLAG":   "1",
		"PREFIX": "rv",
	})
	if !apierrors.IsConflict(conflictErr) {
		t.Fatalf("expected conflict error to remain typed with short payload values, got %v", conflictErr)
	}
	if strings.Contains(conflictErr.Error(), "[REDACTED]") {
		t.Fatalf("short 1-2 char payload values should not mangle unrelated error text: %v", conflictErr)
	}

	// Substring ordering: longer secret is fully redacted even when a shorter prefix is also in payload.
	const (
		shortPrefix = "ghp_prefix"
		fullSecret  = "ghp_prefix_SUPER_SECRET_TAIL_9876"
	)
	subCl := newSecretsWriterFakeClient(t, interceptor.Funcs{
		Create: func(_ context.Context, _ client.WithWatch, _ client.Object, _ ...client.CreateOption) error {
			return apierrors.NewInternalError(errors.New("echo full=" + fullSecret + " prefix=" + shortPrefix))
		},
	})
	subWriter, _ := NewKubeSecretSecretsWriter(subCl, "mcp-ns")
	subErr := subWriter.WriteMCPCredentials(context.Background(), "users/sub/mcp", map[string]string{
		"A_PREFIX": shortPrefix,
		"B_FULL":   fullSecret,
	})
	if subErr == nil {
		t.Fatal("expected error from substring test")
	}
	if !apierrors.IsInternalError(subErr) {
		t.Fatalf("expected typed InternalError to be preserved after redaction, got %v", subErr)
	}
	if strings.Contains(subErr.Error(), "SUPER_SECRET_TAIL_9876") || strings.Contains(subErr.Error(), shortPrefix) {
		t.Fatalf("CRITICAL: substring ordering left secret fragment exposed: %v", subErr)
	}
}

func TestHTTPSecretsWriter_HappyPathRedirectsTLSAndRedaction(t *testing.T) {
	// URL scheme validation.
	if _, err := NewHTTPSecretsWriter("http://secrets.example.com/v1/mcp", "", false); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected https requirement error, got %v", err)
	}
	if _, err := NewHTTPSecretsWriter("http://secrets.example.com/v1/mcp", "", true); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected non-loopback http rejection even with AllowInsecureHTTP, got %v", err)
	}
	if _, err := NewHTTPSecretsWriter("http://127.0.0.1:8200/v1/mcp", "", false); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected loopback http rejection when AllowInsecureHTTP=false, got %v", err)
	}
	if _, err := NewHTTPSecretsWriter("https://user:pass@secrets.example.com/v1/mcp", "", false); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected rejection of URL-embedded credentials, got %v", err)
	}

	const (
		bearerToken = "bridge-bearer-token-secret"
		secretVal   = "mcp-secret-value-xyz"
	)

	var (
		mu         sync.Mutex
		gotMethod  string
		gotAuth    string
		gotPayload httpSecretsWriteRequest
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/mcp", func(w http.ResponseWriter, r *http.Request) {
		var body httpSecretsWriteRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		mu.Lock()
		gotMethod = r.Method
		gotAuth = r.Header.Get("Authorization")
		gotPayload = body
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/v1/mcp", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/echo-error", func(w http.ResponseWriter, _ *http.Request) {
		// Malicious/verbose server echoes secret and bearer token in 500 body.
		http.Error(w, "failed with token="+bearerToken+" secret="+secretVal, http.StatusInternalServerError)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	writer, err := NewHTTPSecretsWriter(srv.URL+"/v1/mcp", bearerToken, true)
	if err != nil {
		t.Fatalf("NewHTTPSecretsWriter loopback: %v", err)
	}
	writer.HTTPClient = srv.Client()

	// Happy path PUT.
	if err := writer.WriteMCPCredentials(context.Background(), "users/abc/mcp", map[string]string{"TOKEN": secretVal}); err != nil {
		t.Fatalf("WriteMCPCredentials PUT: %v", err)
	}
	mu.Lock()
	if gotMethod != http.MethodPut || gotAuth != "Bearer "+bearerToken || gotPayload.Path != "users/abc/mcp" || gotPayload.Data["TOKEN"] != secretVal {
		t.Fatalf("unexpected HTTP request: method=%q auth=%q payload=%+v", gotMethod, gotAuth, gotPayload)
	}
	mu.Unlock()

	// Happy path POST.
	writer.Method = http.MethodPost
	if err := writer.WriteMCPCredentials(context.Background(), "teams/core/users/abc/mcp", map[string]string{"TOKEN": "v2"}); err != nil {
		t.Fatalf("WriteMCPCredentials POST: %v", err)
	}
	mu.Lock()
	if gotMethod != http.MethodPost || gotPayload.Path != "teams/core/users/abc/mcp" {
		t.Fatalf("unexpected POST request: method=%q payload=%+v", gotMethod, gotPayload)
	}
	mu.Unlock()

	// Refuses redirects (307 fails instead of following and leaking Authorization header).
	redirectWriter, err := NewHTTPSecretsWriter(srv.URL+"/redirect", bearerToken, true)
	if err != nil {
		t.Fatalf("NewHTTPSecretsWriter redirect: %v", err)
	}
	redirectWriter.HTTPClient = srv.Client()
	if err := redirectWriter.WriteMCPCredentials(context.Background(), "users/abc/mcp", map[string]string{"K": "v"}); err == nil || !strings.Contains(err.Error(), "307") {
		t.Fatalf("expected HTTP 307 error on redirect, got %v", err)
	}

	// Non-2xx response never echoes body/token/secret.
	errWriter, err := NewHTTPSecretsWriter(srv.URL+"/echo-error", bearerToken, true)
	if err != nil {
		t.Fatalf("NewHTTPSecretsWriter echo-error: %v", err)
	}
	errWriter.HTTPClient = srv.Client()
	err = errWriter.WriteMCPCredentials(context.Background(), "users/abc/mcp", map[string]string{"K": secretVal})
	if err == nil {
		t.Fatal("expected error from /echo-error")
	}
	if strings.Contains(err.Error(), bearerToken) || strings.Contains(err.Error(), secretVal) {
		t.Fatalf("CRITICAL: secret or bearer token leaked in HTTPSecretsWriter error: %v", err)
	}

	// Rejects invalid backendPath before calling server.
	if err := writer.WriteMCPCredentials(context.Background(), "../escape", map[string]string{"K": "v"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad path, got %v", err)
	}

	// Transport error redacts longer BearerToken completely even when a shorter prefix is in payload.
	const (
		tokPrefix = "brg_tok"
		fullTok   = "brg_tok_FULL_BEARER_SECRET_4321"
	)
	rtWriter, err := NewHTTPSecretsWriter("https://secrets.example.com/v1/mcp", fullTok, false)
	if err != nil {
		t.Fatalf("NewHTTPSecretsWriter rt: %v", err)
	}
	rtWriter.HTTPClient = &http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial failed with auth=" + fullTok + " and short=" + tokPrefix)
		}),
	}
	rtErr := rtWriter.WriteMCPCredentials(context.Background(), "users/abc/mcp", map[string]string{
		"SHORT":  tokPrefix,
		"TINY":   "a",
		"SECRET": "another-secret",
	})
	if rtErr == nil {
		t.Fatal("expected transport error")
	}
	if strings.Contains(rtErr.Error(), "FULL_BEARER_SECRET_4321") || strings.Contains(rtErr.Error(), tokPrefix) {
		t.Fatalf("CRITICAL: substring ordering left bearer token fragment exposed: %v", rtErr)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
