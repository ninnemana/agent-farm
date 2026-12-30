package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/agent-farm/agent-farm/internal/controlplane"
)

func TestCreateRedactsTokenByDefaultAndRevealsWithFlag(t *testing.T) {
	const bearerToken = "okta-bearer-secret"
	const routerToken = "sbr-minted-router-token-12345"

	var gotReq controlplane.CreateSandboxRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandboxes" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer "+bearerToken {
			t.Errorf("unexpected auth header: %q", r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(controlplane.CreateSandboxResponse{
			Namespace:     "u-alice",
			KennelName:    gotReq.Name,
			Token:         routerToken,
			ExpiresAtUnix: 1767225600,
		})
	}))
	defer srv.Close()

	env := map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            bearerToken,
	}

	// Default: token MUST be redacted in human output.
	app, stdout, stderr := newTestApp(env, srv.Client())
	code := app.Run(context.Background(), []string{
		"create",
		"--profile", "claude-default",
		"--name", "dev-box",
		"--repo", "https://github.com/org/repo",
		"--git-ref", "main",
		"--mcp", "github,slack",
		"--mcp", "linear",
		"--preset", "go-dev",
		"--preset", "k8s,rust",
	})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderr.String())
	}
	if gotReq.Profile != "claude-default" || gotReq.Name != "dev-box" || gotReq.RepoURL != "https://github.com/org/repo" || gotReq.GitRef != "main" {
		t.Fatalf("unexpected CreateSandboxRequest: %+v", gotReq)
	}
	if !reflect.DeepEqual(gotReq.MCPServerNames, []string{"github", "slack", "linear"}) {
		t.Fatalf("unexpected MCPServerNames: %v", gotReq.MCPServerNames)
	}
	if !reflect.DeepEqual(gotReq.Presets, []string{"go-dev", "k8s", "rust"}) {
		t.Fatalf("unexpected Presets: %v", gotReq.Presets)
	}
	out := stdout.String()
	if strings.Contains(out, routerToken) {
		t.Fatalf("minted router token must be redacted by default, got:\n%s", out)
	}
	if !strings.Contains(out, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder in output, got:\n%s", out)
	}
	if !strings.Contains(out, "u-alice") || !strings.Contains(out, "dev-box") || !strings.Contains(out, "2026-01-01T00:00:00Z") {
		t.Fatalf("expected namespace, kennel, and formatted ExpiresAt in output, got:\n%s", out)
	}

	// With --show-token: reveals token.
	appShow, stdoutShow, stderrShow := newTestApp(env, srv.Client())
	code = appShow.Run(context.Background(), []string{"create", "--profile", "claude-default", "--name", "dev-box", "--show-token"})
	if code != 0 {
		t.Fatalf("expected exit 0 with --show-token, got %d; stderr=%q", code, stderrShow.String())
	}
	if !strings.Contains(stdoutShow.String(), routerToken) {
		t.Fatalf("expected router token with --show-token, got:\n%s", stdoutShow.String())
	}

	// With --json: outputs full JSON including token.
	appJSON, stdoutJSON, stderrJSON := newTestApp(env, srv.Client())
	code = appJSON.Run(context.Background(), []string{"create", "--profile", "claude-default", "--name", "dev-box", "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0 with --json, got %d; stderr=%q", code, stderrJSON.String())
	}
	var decoded controlplane.CreateSandboxResponse
	if err := json.Unmarshal(stdoutJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdoutJSON.String())
	}
	if decoded.Token != routerToken || decoded.KennelName != "dev-box" || decoded.ExpiresAtUnix != 1767225600 {
		t.Fatalf("unexpected JSON response: %+v", decoded)
	}
}

func TestCreateValidationAndErrors(t *testing.T) {
	env := map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": "http://127.0.0.1:8080",
		"AGENTFARM_TOKEN":            "bearer-tok",
	}

	// Missing --profile
	app, _, _ := newTestApp(env, nil)
	if code := app.Run(context.Background(), []string{"create", "--name", "box"}); code != 2 {
		t.Fatalf("expected exit 2 when --profile is missing, got %d", code)
	}

	// Missing --name
	app2, _, _ := newTestApp(env, nil)
	if code := app2.Run(context.Background(), []string{"create", "--profile", "p1"}); code != 2 {
		t.Fatalf("expected exit 2 when --name is missing, got %d", code)
	}

	// --git-ref without --repo
	app3, _, _ := newTestApp(env, nil)
	if code := app3.Run(context.Background(), []string{"create", "--profile", "p1", "--name", "box", "--git-ref", "main"}); code != 2 {
		t.Fatalf("expected exit 2 when --git-ref is set without --repo, got %d", code)
	}

	// HTTP 403 error never leaks bearer token
	const bearer = "top-secret-create-token"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "forbidden for " + bearer})
	}))
	defer srv.Close()

	app4, stdout4, stderr4 := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            bearer,
	}, srv.Client())
	if code := app4.Run(context.Background(), []string{"create", "--profile", "p1", "--name", "box"}); code != 1 {
		t.Fatalf("expected exit 1 on 403, got %d", code)
	}
	if strings.Contains(stdout4.String(), bearer) || strings.Contains(stderr4.String(), bearer) {
		t.Fatalf("bearer token leaked in 403 error")
	}
}
