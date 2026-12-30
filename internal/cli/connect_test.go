package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/agent-farm/agent-farm/internal/controlplane"
	"github.com/agent-farm/agent-farm/internal/identity"
)

func TestConnectSandboxAndRouteScoped(t *testing.T) {
	const bearerToken = "okta-connect-bearer"
	const mintedToken = "sbr-connect-router-tok"
	subject := "okta|bob@example.com"
	expectedNS := identity.NamespaceForSubject(subject)

	var gotReq controlplane.MintTokenRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/tokens/mint" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+bearerToken {
			t.Errorf("unexpected auth header")
		}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(controlplane.MintTokenResponse{
			Token:         mintedToken,
			ExpiresAtUnix: 1767229200,
		})
	}))
	defer srv.Close()

	env := map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            bearerToken,
	}

	// Positional arg BEFORE flags + --token-only (shell substitution UX)
	appTok, stdoutTok, stderrTok := newTestApp(env, srv.Client())
	code := appTok.Run(context.Background(), []string{"connect", "my-box", "--subject", subject, "--token-only"})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderrTok.String())
	}
	if stdoutTok.String() != mintedToken+"\n" {
		t.Fatalf("expected raw token only, got %q", stdoutTok.String())
	}
	if gotReq.Namespace != expectedNS || gotReq.KennelName != "my-box" || gotReq.Port != 0 {
		t.Fatalf("unexpected sandbox-scoped MintTokenRequest: %+v", gotReq)
	}

	// Route-scoped human output
	appHuman, stdoutHuman, stderrHuman := newTestApp(env, srv.Client())
	code = appHuman.Run(context.Background(), []string{
		"connect", "my-box",
		"-n", expectedNS,
		"--port", "8080",
		"--method", "GET",
		"--path", "/api/v1/health",
	})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderrHuman.String())
	}
	if gotReq.Port != 8080 || gotReq.Method != "GET" || gotReq.Path != "/api/v1/health" {
		t.Fatalf("unexpected route-scoped MintTokenRequest: %+v", gotReq)
	}
	out := stdoutHuman.String()
	for _, want := range []string{expectedNS, "my-box", mintedToken, "2026-01-01T01:00:00Z"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in output:\n%s", want, out)
		}
	}

	// JSON output
	appJSON, stdoutJSON, stderrJSON := newTestApp(env, srv.Client())
	code = appJSON.Run(context.Background(), []string{"connect", "my-box", "-n", expectedNS, "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0 for --json, got %d; stderr=%q", code, stderrJSON.String())
	}
	var decoded connectOutput
	if err := json.Unmarshal(stdoutJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdoutJSON.String())
	}
	if decoded.Namespace != expectedNS || decoded.KennelName != "my-box" || decoded.Token != mintedToken || decoded.ExpiresAtUnix != 1767229200 {
		t.Fatalf("unexpected JSON output: %+v", decoded)
	}

	// Explicit --show-token=false redacts token in human output
	appRedact, stdoutRedact, stderrRedact := newTestApp(env, srv.Client())
	code = appRedact.Run(context.Background(), []string{"connect", "my-box", "-n", expectedNS, "--show-token=false"})
	if code != 0 {
		t.Fatalf("expected exit 0 with --show-token=false, got %d; stderr=%q", code, stderrRedact.String())
	}
	if strings.Contains(stdoutRedact.String(), mintedToken) || !strings.Contains(stdoutRedact.String(), "[REDACTED]") {
		t.Fatalf("expected redacted token output, got:\n%s", stdoutRedact.String())
	}
}

func TestConnectValidationAndHTTPErrors(t *testing.T) {
	env := map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": "http://127.0.0.1:8080",
		"AGENTFARM_TOKEN":            "bearer-connect-secret",
	}

	// Missing kennel name
	app, _, _ := newTestApp(env, nil)
	if code := app.Run(context.Background(), []string{"connect", "-n", "u-alice"}); code != 2 {
		t.Fatalf("expected exit 2 when kennel name missing, got %d", code)
	}

	// Missing namespace/subject
	app2, _, _ := newTestApp(env, nil)
	if code := app2.Run(context.Background(), []string{"connect", "my-box"}); code != 2 {
		t.Fatalf("expected exit 2 when namespace/subject missing, got %d", code)
	}

	// Partial route flags (--port without --method/--path)
	app3, _, _ := newTestApp(env, nil)
	if code := app3.Run(context.Background(), []string{"connect", "my-box", "-n", "u-alice", "--port", "8080"}); code != 2 {
		t.Fatalf("expected exit 2 for incomplete route flags, got %d", code)
	}

	// Conflicting --token-only and --json
	app4, _, _ := newTestApp(env, nil)
	if code := app4.Run(context.Background(), []string{"connect", "my-box", "-n", "u-alice", "--token-only", "--json"}); code != 2 {
		t.Fatalf("expected exit 2 when both --token-only and --json are set, got %d", code)
	}

	// HTTP 404 never leaks bearer token
	const secret = "bearer-404-secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "kennel not found " + secret})
	}))
	defer srv.Close()

	app5, stdout5, stderr5 := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            secret,
	}, srv.Client())
	if code := app5.Run(context.Background(), []string{"connect", "missing-box", "-n", "u-alice"}); code != 1 {
		t.Fatalf("expected exit 1 on 404, got %d", code)
	}
	if strings.Contains(stdout5.String(), secret) || strings.Contains(stderr5.String(), secret) {
		t.Fatalf("bearer token leaked on 404")
	}
}
