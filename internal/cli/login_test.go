package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestApp(env map[string]string, httpClient *http.Client) (*App, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	app := &App{
		Stdout:     &stdout,
		Stderr:     &stderr,
		HTTPClient: httpClient,
		Getenv: func(key string) string {
			if env == nil {
				return ""
			}
			return env[key]
		},
	}
	return app, &stdout, &stderr
}

func TestLoginSuccessAndJSON(t *testing.T) {
	const bearerToken = "okta-secret-jwt-token-xyz"
	var gotAuth, gotMethod, gotPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotMethod = r.Method
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"name":        "u-0123456789abcdef0123456789abcdef",
			"namespace":   "u-0123456789abcdef0123456789abcdef",
			"subject":     "okta|alice",
			"email":       "alice@example.com",
			"team":        "platform",
			"displayName": "Alice",
		})
	}))
	defer srv.Close()

	app, stdout, stderr := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            bearerToken,
	}, srv.Client())

	code := app.Run(context.Background(), []string{"login"})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderr.String())
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/users/onboard" {
		t.Fatalf("unexpected request %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer "+bearerToken {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	out := stdout.String()
	for _, want := range []string{"u-0123456789abcdef0123456789abcdef", "okta|alice", "alice@example.com", "platform"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected output to contain %q, got:\n%s", want, out)
		}
	}
	if strings.Contains(out, bearerToken) || strings.Contains(stderr.String(), bearerToken) {
		t.Fatalf("bearer token leaked in output")
	}

	// JSON output via global flag before subcommand
	appJSON, stdoutJSON, stderrJSON := newTestApp(nil, srv.Client())
	code = appJSON.Run(context.Background(), []string{"--controlplane-url", srv.URL, "--token", bearerToken, "--json", "login"})
	if code != 0 {
		t.Fatalf("expected exit 0 for --json, got %d; stderr=%q", code, stderrJSON.String())
	}
	var decoded OnboardUserResponse
	if err := json.Unmarshal(stdoutJSON.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid json output: %v\n%s", err, stdoutJSON.String())
	}
	if decoded.Namespace != "u-0123456789abcdef0123456789abcdef" || decoded.Email != "alice@example.com" || decoded.Team != "platform" {
		t.Fatalf("unexpected decoded response: %+v", decoded)
	}
}

func TestLoginMissingFlagsReturnsUsageError(t *testing.T) {
	app, _, stderr := newTestApp(nil, nil)
	if code := app.Run(context.Background(), []string{"login"}); code != 2 {
		t.Fatalf("expected exit 2 for missing url/token, got %d; stderr=%q", code, stderr.String())
	}

	app2, _, stderr2 := newTestApp(map[string]string{"AGENTFARM_CONTROLPLANE_URL": "https://cp.example.com"}, nil)
	if code := app2.Run(context.Background(), []string{"login"}); code != 2 {
		t.Fatalf("expected exit 2 for missing token, got %d; stderr=%q", code, stderr2.String())
	}
}

func TestLoginHTTPErrorDoesNotLeakToken(t *testing.T) {
	const secret = "super-secret-bearer-token-999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error": "invalid token: " + secret,
		})
	}))
	defer srv.Close()

	app, stdout, stderr := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            secret,
	}, srv.Client())

	code := app.Run(context.Background(), []string{"login"})
	if code != 1 {
		t.Fatalf("expected exit 1 on 401, got %d", code)
	}
	if strings.Contains(stdout.String(), secret) || strings.Contains(stderr.String(), secret) {
		t.Fatalf("bearer token leaked in error output! stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "401") {
		t.Fatalf("expected HTTP 401 in stderr, got %q", stderr.String())
	}
}

func TestRootHelpAndUnknownSubcommand(t *testing.T) {
	app, stdout, stderr := newTestApp(nil, nil)
	if code := app.Run(context.Background(), []string{"--help"}); code != 0 {
		t.Fatalf("expected exit 0 for --help, got %d; stderr=%q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "login") || !strings.Contains(stdout.String(), "doctor") {
		t.Fatalf("expected help output to list subcommands, got:\n%s", stdout.String())
	}

	app2, _, stderr2 := newTestApp(nil, nil)
	if code := app2.Run(context.Background(), []string{"bogus"}); code != 2 {
		t.Fatalf("expected exit 2 for unknown command, got %d; stderr=%q", code, stderr2.String())
	}

	app3, _, _ := newTestApp(nil, nil)
	if code := app3.Run(context.Background(), nil); code != 2 {
		t.Fatalf("expected exit 2 for empty args, got %d", code)
	}

	app4, stdout4, stderr4 := newTestApp(nil, nil)
	if code := app4.Run(context.Background(), []string{"help", "create"}); code != 0 {
		t.Fatalf("expected exit 0 for help create, got %d; stderr=%q", code, stderr4.String())
	}
	if !strings.Contains(stdout4.String(), "-profile") || !strings.Contains(stdout4.String(), "-show-token") {
		t.Fatalf("expected create flags in help output:\n%s", stdout4.String())
	}
}

func TestClientOversizedBodyAndNonJSONError(t *testing.T) {
	srvBig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("a", maxResponseBodyBytes+16)))
	}))
	defer srvBig.Close()

	appBig, _, stderrBig := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srvBig.URL,
		"AGENTFARM_TOKEN":            "tok-big",
	}, srvBig.Client())
	if code := appBig.Run(context.Background(), []string{"login"}); code != 1 {
		t.Fatalf("expected exit 1 for oversized body, got %d", code)
	}
	if !strings.Contains(stderrBig.String(), "exceeded") {
		t.Fatalf("expected body limit error, got %q", stderrBig.String())
	}

	srvHTML := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>secret-internal-proxy-stacktrace</html>"))
	}))
	defer srvHTML.Close()

	appHTML, _, stderrHTML := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srvHTML.URL,
		"AGENTFARM_TOKEN":            "tok-html",
	}, srvHTML.Client())
	if code := appHTML.Run(context.Background(), []string{"login"}); code != 1 {
		t.Fatalf("expected exit 1 for 502, got %d", code)
	}
	if strings.Contains(stderrHTML.String(), "secret-internal-proxy-stacktrace") {
		t.Fatalf("raw HTML error body should not be echoed: %q", stderrHTML.String())
	}
	if !strings.Contains(stderrHTML.String(), "502") || !strings.Contains(stderrHTML.String(), "Bad Gateway") {
		t.Fatalf("expected HTTP 502 Bad Gateway in stderr, got %q", stderrHTML.String())
	}
}

func TestHelpNeverLeaksBearerToken(t *testing.T) {
	const envSecret = "env-bearer-secret-do-not-leak-123"
	const flagSecret = "flag-bearer-secret-do-not-leak-456"

	subcommands := []string{"login", "create", "list", "connect", "why", "doctor"}
	env := map[string]string{
		"AGENTFARM_TOKEN": envSecret,
	}

	cases := [][]string{
		{"--help"},
		{"-h"},
		{"help"},
		{"--token", flagSecret, "--help"},
	}
	for _, sub := range subcommands {
		cases = append(cases,
			[]string{sub, "--help"},
			[]string{sub, "-h"},
			[]string{"help", sub},
			[]string{"--token", flagSecret, sub, "--help"},
			[]string{"--token", flagSecret, "help", sub},
		)
	}

	for _, args := range cases {
		app, stdout, stderr := newTestApp(env, nil)
		code := app.Run(context.Background(), args)
		if code != 0 {
			t.Fatalf("args %v: expected exit 0, got %d; stderr=%q", args, code, stderr.String())
		}
		combined := stdout.String() + "\n" + stderr.String()
		if strings.Contains(combined, envSecret) {
			t.Fatalf("args %v: AGENTFARM_TOKEN leaked in help output:\n%s", args, combined)
		}
		if strings.Contains(combined, flagSecret) {
			t.Fatalf("args %v: --token flag value leaked in help output:\n%s", args, combined)
		}
	}
}

func TestTokenPrecedenceEnvGlobalSubcommand(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(OnboardUserResponse{
			Name:      "u-abc",
			Namespace: "u-abc",
			Subject:   "okta|alice",
			Email:     "alice@example.com",
		})
	}))
	defer srv.Close()

	env := map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            "env-tok",
	}

	// 1. Env var used when no --token flag passed
	app1, _, stderr1 := newTestApp(env, srv.Client())
	if code := app1.Run(context.Background(), []string{"login"}); code != 0 {
		t.Fatalf("env token: expected exit 0, got %d; stderr=%q", code, stderr1.String())
	}
	if gotAuth != "Bearer env-tok" {
		t.Fatalf("env token: got %q, want %q", gotAuth, "Bearer env-tok")
	}

	// 2. Global --token overrides env var
	app2, _, stderr2 := newTestApp(env, srv.Client())
	if code := app2.Run(context.Background(), []string{"--token", "global-tok", "login"}); code != 0 {
		t.Fatalf("global token: expected exit 0, got %d; stderr=%q", code, stderr2.String())
	}
	if gotAuth != "Bearer global-tok" {
		t.Fatalf("global token: got %q, want %q", gotAuth, "Bearer global-tok")
	}

	// 3. Subcommand --token overrides both global --token and env var
	app3, _, stderr3 := newTestApp(env, srv.Client())
	if code := app3.Run(context.Background(), []string{"--token", "global-tok", "login", "--token", "sub-tok"}); code != 0 {
		t.Fatalf("subcommand token: expected exit 0, got %d; stderr=%q", code, stderr3.String())
	}
	if gotAuth != "Bearer sub-tok" {
		t.Fatalf("subcommand token: got %q, want %q", gotAuth, "Bearer sub-tok")
	}
}
