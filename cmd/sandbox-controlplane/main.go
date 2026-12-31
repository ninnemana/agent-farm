package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	internalauth "github.com/agent-farm/agent-farm/internal/auth"
	"github.com/agent-farm/agent-farm/internal/controlplane"
	webui "github.com/agent-farm/agent-farm/internal/controlplane/web"
	"github.com/agent-farm/agent-farm/internal/identity"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
)

const (
	maxRequestBodyBytes = 1 << 20 // 1 MiB
	shutdownTimeout     = 10 * time.Second
)

type callerContextKey struct{}

// Authenticator resolves an HTTP Bearer token into a verified control-plane Caller.
type Authenticator interface {
	Authenticate(ctx context.Context, bearerToken string) (controlplane.Caller, error)
}

type staticTokenEntry struct {
	token  []byte
	caller controlplane.Caller
}

// StaticTokenAuthenticator verifies static Bearer tokens using constant-time comparisons.
type StaticTokenAuthenticator struct {
	entries []staticTokenEntry
}

// NewStaticTokenAuthenticator builds a StaticTokenAuthenticator from a map of token -> Caller.
func NewStaticTokenAuthenticator(tokens map[string]controlplane.Caller) (*StaticTokenAuthenticator, error) {
	if len(tokens) == 0 {
		return nil, errors.New("bearer token map must not be empty")
	}
	entries := make([]staticTokenEntry, 0, len(tokens))
	for tok, caller := range tokens {
		if tok == "" || strings.TrimSpace(tok) != tok || strings.ContainsAny(tok, " \t\r\n") {
			return nil, errors.New("bearer token map contains an empty or malformed token key")
		}
		if strings.TrimSpace(caller.Subject) == "" {
			return nil, errors.New("bearer token entry missing caller subject")
		}
		entries = append(entries, staticTokenEntry{
			token:  []byte(tok),
			caller: caller,
		})
	}
	return &StaticTokenAuthenticator{entries: entries}, nil
}

// LoadStaticTokenAuthenticator loads a JSON map of bearer token -> Caller from path.
func LoadStaticTokenAuthenticator(path string) (*StaticTokenAuthenticator, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("bearer tokens file path must not be empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read bearer tokens file: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var raw map[string]controlplane.Caller
	if err := dec.Decode(&raw); err != nil {
		return nil, errors.New("decode bearer tokens file: invalid JSON or unknown field")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("bearer tokens file contains trailing data")
	}
	return NewStaticTokenAuthenticator(raw)
}

// Authenticate checks bearerToken against all configured entries using constant-time comparison.
func (a *StaticTokenAuthenticator) Authenticate(_ context.Context, bearerToken string) (controlplane.Caller, error) {
	if a == nil || bearerToken == "" {
		return controlplane.Caller{}, errors.New("unauthorized")
	}
	candidate := []byte(bearerToken)
	var (
		matched bool
		caller  controlplane.Caller
	)
	for i := range a.entries {
		if subtle.ConstantTimeCompare(a.entries[i].token, candidate) == 1 {
			matched = true
			caller = a.entries[i].caller
		}
	}
	if !matched {
		return controlplane.Caller{}, errors.New("unauthorized")
	}
	return caller, nil
}

// CallerFromContext retrieves the authenticated Caller stored by RequireAuth.
func CallerFromContext(ctx context.Context) (controlplane.Caller, bool) {
	caller, ok := ctx.Value(callerContextKey{}).(controlplane.Caller)
	return caller, ok
}

// RequireAuth wraps next with fail-closed Bearer authentication middleware.
func RequireAuth(auth Authenticator, next http.Handler) http.Handler {
	return RequireAuthWithSessions(auth, nil, next)
}

// RequireAuthWithSessions authenticates requests via either Authorization Bearer tokens or
// encrypted BFF session cookies (enforcing double-submit CSRF + Origin checks on cookie mutations).
func RequireAuthWithSessions(auth Authenticator, sessions *controlplane.SessionManager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vals := r.Header.Values("Authorization")
		if len(vals) > 0 {
			if auth == nil || len(vals) != 1 {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			header := vals[0]
			token, ok := strings.CutPrefix(header, "Bearer ")
			if !ok || token == "" || strings.TrimSpace(token) != token || strings.ContainsAny(token, " \t\r\n") {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			caller, err := auth.Authenticate(r.Context(), token)
			if err != nil || strings.TrimSpace(caller.Subject) == "" {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			ctx := context.WithValue(r.Context(), callerContextKey{}, caller)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		if sessions != nil && len(r.CookiesNamed(controlplane.SessionCookieName)) > 0 {
			caller, sessionCSRF, ok := sessions.AuthenticateRequest(r)
			if !ok {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if err := sessions.ValidateCSRF(r, sessionCSRF); err != nil {
				writeJSONError(w, http.StatusForbidden, "csrf validation failed")
				return
			}
			ctx := context.WithValue(r.Context(), callerContextKey{}, caller)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
	})
}

type onboardUserResponse struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Subject     string `json:"subject"`
	Email       string `json:"email"`
	Team        string `json:"team,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

type createAPIKeyRequest struct {
	Name string `json:"name"`
}

type sandboxChatRequest struct {
	Namespace string `json:"namespace,omitempty"`
	Message   string `json:"message"`
}

type setUserCredentialsRequest struct {
	ProjectID       string          `json:"projectID"`
	CredentialsJSON json.RawMessage `json:"credentialsJSON"`
}

type writeMCPCredentialsRequest struct {
	Credentials map[string]string `json:"credentials"`
}

// HandlerOptions configures optional authorization and browser BFF session auth on the HTTP handler.
type HandlerOptions struct {
	Authorizer internalauth.Authorizer
	Sessions   *controlplane.SessionManager
	BFFHandler *controlplane.BFFHandler
}

// NewHandler wires all control-plane HTTP routes, keeping health and public key discovery
// unauthenticated while protecting all mutation and token-minting endpoints with RequireAuth.
func NewHandler(svc *controlplane.Service, auth Authenticator) http.Handler {
	return NewHandlerWithOptions(svc, auth, HandlerOptions{})
}

// NewHandlerWithAuthorizer wires all control-plane HTTP routes with RequireAuth and optional
// SubjectAccessReview authorization on Kennel creation, resume, and token minting.
func NewHandlerWithAuthorizer(svc *controlplane.Service, auth Authenticator, authz internalauth.Authorizer) http.Handler {
	return NewHandlerWithOptions(svc, auth, HandlerOptions{Authorizer: authz})
}

// NewHandlerWithOptions wires all Step 2 control-plane HTTP routes, optional SAR authorization,
// BFF OIDC/session-cookie auth + CSRF protection, and the embedded Web UI SPA.
func NewHandlerWithOptions(svc *controlplane.Service, auth Authenticator, opts HandlerOptions) http.Handler {
	authz := opts.Authorizer
	sessions := opts.Sessions
	if sessions == nil && opts.BFFHandler != nil {
		sessions = opts.BFFHandler.Sessions()
	}
	protect := func(fn http.HandlerFunc) http.Handler {
		return RequireAuthWithSessions(auth, sessions, fn)
	}

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
		if svc == nil || svc.Client == nil || svc.Minter == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "not ready")
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})

	mux.HandleFunc("GET /.well-known/sandbox-router-keys.json", func(w http.ResponseWriter, _ *http.Request) {
		if svc == nil || svc.Minter == nil {
			writeJSONError(w, http.StatusServiceUnavailable, "signing key not ready")
			return
		}
		keySet, err := svc.Minter.KeySetJSON()
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(keySet)
	})

	mux.Handle("POST /v1/users/onboard", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var empty struct{}
		if err := decodeOptionalEmptyJSONBody(w, r, &empty); err != nil {
			writeDecodeError(w, err)
			return
		}
		user, err := svc.OnboardUser(r.Context(), caller)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		ns := user.Status.Namespace
		if ns == "" {
			ns = user.Name
		}
		writeJSON(w, http.StatusOK, onboardUserResponse{
			Name:        user.Name,
			Namespace:   ns,
			Subject:     user.Spec.Subject,
			Email:       user.Spec.Email,
			Team:        user.Spec.Team,
			DisplayName: user.Spec.DisplayName,
		})
	}))

	mux.Handle("GET /v1/users/me", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		resp, err := svc.GetUser(r.Context(), caller)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.Handle("POST /v1/users/credentials", protect(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req setUserCredentialsRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		credsBytes := bytes.TrimSpace(req.CredentialsJSON)
		if len(credsBytes) > 0 && credsBytes[0] == '"' {
			var asString string
			if err := json.Unmarshal(credsBytes, &asString); err != nil {
				writeServiceError(w, fmt.Errorf("%w: credentialsJSON must be a valid JSON object", controlplane.ErrInvalidArgument))
				return
			}
			credsBytes = []byte(asString)
		}
		if err := svc.SetUserCredentials(r.Context(), caller, req.ProjectID, credsBytes); err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
	}))

	mux.Handle("POST /v1/users/credentials/mcp", protect(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req writeMCPCredentialsRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		backendPath, err := svc.WriteMCPCredentials(r.Context(), caller, req.Credentials)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"status":      "saved",
			"backendPath": backendPath,
		})
	}))

	mux.Handle("GET /v1/profiles", protect(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := CallerFromContext(r.Context()); !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		profiles, err := svc.ListProfiles(r.Context())
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"profiles": profiles})
	}))

	mux.Handle("GET /v1/keys", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		keys, err := svc.ListAPIKeys(r.Context(), caller)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
	}))

	mux.Handle("POST /v1/keys", protect(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req createAPIKeyRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		res, err := svc.CreateAPIKey(r.Context(), caller, req.Name)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}))

	mux.Handle("DELETE /v1/keys/{id}", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		id := r.PathValue("id")
		if err := svc.DeleteAPIKey(r.Context(), caller, id); err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}))

	mux.Handle("POST /v1/sandboxes", protect(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req controlplane.CreateSandboxRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		if strings.TrimSpace(req.Profile) == "" {
			writeServiceError(w, fmt.Errorf("%w: profile is required", controlplane.ErrInvalidArgument))
			return
		}
		if req.Name == "" || len(validation.IsDNS1123Label(req.Name)) != 0 {
			writeServiceError(w, fmt.Errorf("%w: name must be a valid DNS-1123 label", controlplane.ErrInvalidArgument))
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: identity.NamespaceForSubject(caller.Subject),
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "create",
				Name:      req.Name,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		resp, err := svc.CreateSandbox(r.Context(), caller, req)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.Handle("POST /v1/sandboxes/resume", protect(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req controlplane.ResumeSandboxRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		if strings.TrimSpace(req.Namespace) == "" || strings.TrimSpace(req.KennelName) == "" {
			writeServiceError(w, fmt.Errorf("%w: namespace and kennelName are required", controlplane.ErrInvalidArgument))
			return
		}
		if req.Namespace != identity.NamespaceForSubject(caller.Subject) {
			writeServiceError(w, fmt.Errorf("%w: namespace does not match caller identity", controlplane.ErrPermissionDenied))
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: req.Namespace,
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "patch",
				Name:      req.KennelName,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		resp, err := svc.ResumeSandbox(r.Context(), caller, req)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.Handle("POST /v1/tokens/mint", protect(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req controlplane.MintTokenRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		if strings.TrimSpace(req.Namespace) == "" || strings.TrimSpace(req.KennelName) == "" {
			writeServiceError(w, fmt.Errorf("%w: namespace and kennelName are required", controlplane.ErrInvalidArgument))
			return
		}
		if req.Namespace != identity.NamespaceForSubject(caller.Subject) {
			writeServiceError(w, fmt.Errorf("%w: namespace does not match caller identity", controlplane.ErrPermissionDenied))
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: req.Namespace,
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "get",
				Name:      req.KennelName,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		resp, err := svc.MintToken(r.Context(), caller, req)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.Handle("GET /v1/sandboxes", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: identity.NamespaceForSubject(caller.Subject),
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "list",
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		items, err := svc.ListSandboxes(r.Context(), caller)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sandboxes": items})
	}))

	mux.Handle("GET /v1/sandboxes/{name}", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		name := r.PathValue("name")
		if name == "" || len(validation.IsDNS1123Label(name)) != 0 {
			writeServiceError(w, fmt.Errorf("%w: name must be a valid DNS-1123 label", controlplane.ErrInvalidArgument))
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: identity.NamespaceForSubject(caller.Subject),
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "get",
				Name:      name,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		item, err := svc.GetSandbox(r.Context(), caller, name)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"sandbox": item})
	}))

	mux.Handle("POST /v1/sandboxes/suspend", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req controlplane.SuspendSandboxRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		if strings.TrimSpace(req.Namespace) == "" || strings.TrimSpace(req.KennelName) == "" {
			writeServiceError(w, fmt.Errorf("%w: namespace and kennelName are required", controlplane.ErrInvalidArgument))
			return
		}
		if req.Namespace != identity.NamespaceForSubject(caller.Subject) {
			writeServiceError(w, fmt.Errorf("%w: namespace does not match caller identity", controlplane.ErrPermissionDenied))
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: req.Namespace,
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "patch",
				Name:      req.KennelName,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		if err := svc.SuspendSandbox(r.Context(), caller, req); err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "suspended"})
	}))

	mux.Handle("DELETE /v1/sandboxes/{name}", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		name := r.PathValue("name")
		if name == "" || len(validation.IsDNS1123Label(name)) != 0 {
			writeServiceError(w, fmt.Errorf("%w: name must be a valid DNS-1123 label", controlplane.ErrInvalidArgument))
			return
		}
		var dryRun bool
		switch strings.TrimSpace(r.URL.Query().Get("dryRun")) {
		case "", "false":
			dryRun = false
		case "true":
			dryRun = true
		default:
			writeServiceError(w, fmt.Errorf("%w: dryRun must be true or false", controlplane.ErrInvalidArgument))
			return
		}
		ns := identity.NamespaceForSubject(caller.Subject)
		if qns := strings.TrimSpace(r.URL.Query().Get("namespace")); qns != "" && qns != ns {
			writeServiceError(w, fmt.Errorf("%w: namespace does not match caller identity", controlplane.ErrPermissionDenied))
			return
		}
		if authz != nil {
			verb := "delete"
			if dryRun {
				verb = "get"
			}
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: ns,
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      verb,
				Name:      name,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		resp, err := svc.DeleteSandboxWithDryRun(r.Context(), caller, ns, name, dryRun)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.Handle("GET /v1/sandboxes/{name}/chat/history", protect(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		name := r.PathValue("name")
		if name == "" || len(validation.IsDNS1123Label(name)) != 0 {
			writeServiceError(w, fmt.Errorf("%w: name must be a valid DNS-1123 label", controlplane.ErrInvalidArgument))
			return
		}
		ns := identity.NamespaceForSubject(caller.Subject)
		if qns := strings.TrimSpace(r.URL.Query().Get("namespace")); qns != "" && qns != ns {
			writeServiceError(w, fmt.Errorf("%w: namespace does not match caller identity", controlplane.ErrPermissionDenied))
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: ns,
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "get",
				Name:      name,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}
		turns, err := svc.GetSandboxChatHistory(r.Context(), caller, ns, name)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		if turns == nil {
			turns = []controlplane.ChatTurn{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"turns": turns})
	}))

	mux.Handle("POST /v1/sandboxes/{name}/chat", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		name := r.PathValue("name")
		if name == "" || len(validation.IsDNS1123Label(name)) != 0 {
			writeServiceError(w, fmt.Errorf("%w: name must be a valid DNS-1123 label", controlplane.ErrInvalidArgument))
			return
		}
		var req sandboxChatRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		ns := identity.NamespaceForSubject(caller.Subject)
		if qns := strings.TrimSpace(req.Namespace); qns != "" && qns != ns {
			writeServiceError(w, fmt.Errorf("%w: namespace does not match caller identity", controlplane.ErrPermissionDenied))
			return
		}
		if strings.TrimSpace(req.Message) == "" {
			writeServiceError(w, fmt.Errorf("%w: message is required", controlplane.ErrInvalidArgument))
			return
		}
		if authz != nil {
			if err := authz.Authorize(r.Context(), caller, internalauth.ResourceAttributes{
				Namespace: ns,
				Group:     agentfarmv1alpha1.GroupVersion.Group,
				Resource:  "kennels",
				Verb:      "get",
				Name:      name,
			}); err != nil {
				writeServiceError(w, err)
				return
			}
		}

		rc := http.NewResponseController(w)

		startedSSE := false
		startSSE := func() {
			if startedSSE {
				return
			}
			startedSSE = true
			_ = rc.SetWriteDeadline(time.Time{})
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
		}

		err := svc.StreamSandboxChat(r.Context(), caller, ns, name, req.Message, func(chunk string) error {
			startSSE()
			data, marshalErr := json.Marshal(map[string]string{"text": chunk})
			if marshalErr != nil {
				return marshalErr
			}
			if _, writeErr := fmt.Fprintf(w, "event: chunk\ndata: %s\n\n", data); writeErr != nil {
				return writeErr
			}
			_ = rc.Flush()
			return nil
		})
		if err != nil {
			if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
				return
			}
			if !startedSSE {
				writeServiceError(w, err)
				return
			}
			ctrl.Log.WithName("sandbox-controlplane").Error(err, "sandbox chat stream failed")
			errData, _ := json.Marshal(map[string]string{"error": "chat stream failed"})
			_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", errData)
			_ = rc.Flush()
			return
		}

		startSSE()
		_, _ = fmt.Fprint(w, "event: done\ndata: {\"done\":true}\n\n")
		_ = rc.Flush()
	}))

	// v1.5 PresetService routes.
	mux.Handle("GET /v1/presets", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		presets, err := svc.ListPresets(r.Context(), caller, r.URL.Query().Get("kind"), r.URL.Query().Get("scope"))
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"presets": presets})
	}))

	mux.Handle("GET /v1/presets/{id}", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		preset, err := svc.GetPreset(r.Context(), caller, r.PathValue("id"))
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"preset": preset})
	}))

	mux.Handle("POST /v1/presets", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req controlplane.CreatePresetRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		preset, err := svc.CreatePreset(r.Context(), caller, req)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"preset": preset})
	}))

	mux.Handle("PUT /v1/presets/{id}", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		var req controlplane.UpdatePresetRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		preset, err := svc.UpdatePreset(r.Context(), caller, r.PathValue("id"), req)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"preset": preset})
	}))

	mux.Handle("DELETE /v1/presets/{id}", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if err := svc.DeletePreset(r.Context(), caller, r.PathValue("id")); err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
	}))

	// v1.5 HealthService routes.
	mux.Handle("GET /v1/health/activity", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		summary, err := svc.GetActivitySummary(r.Context(), caller)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, summary)
	}))

	mux.Handle("GET /v1/health/requests/{id}", protect(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := CallerFromContext(r.Context())
		if !ok {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		resp, err := svc.LookupRequestID(r.Context(), caller, r.PathValue("id"))
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	// v1.5 Admin routes (fail-closed behind auth + CSRF + Service.IsAdmin).
	protectAdmin := func(fn http.HandlerFunc) http.Handler {
		return protect(func(w http.ResponseWriter, r *http.Request) {
			caller, ok := CallerFromContext(r.Context())
			if !ok {
				writeJSONError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			if svc == nil || !svc.IsAdmin(caller) {
				writeJSONError(w, http.StatusForbidden, "permission denied: platform admin group membership required")
				return
			}
			fn(w, r)
		})
	}

	mux.Handle("GET /v1/admin/teams", protectAdmin(func(w http.ResponseWriter, r *http.Request) {
		caller, _ := CallerFromContext(r.Context())
		teams, err := svc.ListTeams(r.Context(), caller)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"teams": teams})
	}))

	mux.Handle("PUT /v1/admin/teams/{name}", protectAdmin(func(w http.ResponseWriter, r *http.Request) {
		caller, _ := CallerFromContext(r.Context())
		var req controlplane.UpdateTeamRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		team, err := svc.UpdateTeam(r.Context(), caller, r.PathValue("name"), req)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"team": team})
	}))

	mux.Handle("GET /v1/admin/users", protectAdmin(func(w http.ResponseWriter, r *http.Request) {
		caller, _ := CallerFromContext(r.Context())
		users, err := svc.ListUsers(r.Context(), caller)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": users})
	}))

	mux.Handle("DELETE /v1/admin/users/{namespace}", protectAdmin(func(w http.ResponseWriter, r *http.Request) {
		caller, _ := CallerFromContext(r.Context())
		var dryRun bool
		switch strings.TrimSpace(r.URL.Query().Get("dryRun")) {
		case "", "false":
			dryRun = false
		case "true":
			dryRun = true
		default:
			writeServiceError(w, fmt.Errorf("%w: dryRun must be true or false", controlplane.ErrInvalidArgument))
			return
		}
		resp, err := svc.DeleteUser(r.Context(), caller, r.PathValue("namespace"), dryRun)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.Handle("POST /v1/admin/users/{namespace}/force-delete", protectAdmin(func(w http.ResponseWriter, r *http.Request) {
		caller, _ := CallerFromContext(r.Context())
		var req controlplane.ForceDeleteUserRequest
		if err := decodeJSONBody(w, r, &req); err != nil {
			writeDecodeError(w, err)
			return
		}
		resp, err := svc.ForceDeleteUser(r.Context(), caller, r.PathValue("namespace"), req.AcknowledgeOrphans)
		if err != nil {
			writeServiceError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	if opts.BFFHandler != nil {
		mux.HandleFunc("GET /auth/login", opts.BFFHandler.HandleLogin)
		mux.HandleFunc("GET /auth/callback", opts.BFFHandler.HandleCallback)
		mux.HandleFunc("POST /auth/logout", opts.BFFHandler.HandleLogout)
		mux.HandleFunc("GET /auth/me", opts.BFFHandler.HandleMe)
	}

	// Serve embedded self-hosted Web UI SPA on non-API paths.
	mux.Handle("GET /", webui.Handler())

	return mux
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("request body is empty")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("request body must contain a single JSON object")
		}
		return err
	}
	return nil
}

func decodeOptionalEmptyJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("request body must contain a single JSON object")
		}
		return err
	}
	return nil
}

func writeDecodeError(w http.ResponseWriter, err error) {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return
	}
	writeJSONError(w, http.StatusBadRequest, "invalid JSON request body")
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, controlplane.ErrInvalidArgument):
		writeJSONError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, controlplane.ErrPermissionDenied):
		writeJSONError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, controlplane.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, controlplane.ErrAlreadyExists):
		writeJSONError(w, http.StatusConflict, err.Error())
	case errors.Is(err, controlplane.ErrFailedPrecondition):
		writeJSONError(w, http.StatusPreconditionFailed, err.Error())
	default:
		ctrl.Log.WithName("sandbox-controlplane").Error(err, "controlplane request failed")
		writeJSONError(w, http.StatusInternalServerError, "internal server error")
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal server error"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

type authOptions struct {
	bearerTokensFile string
	oktaIssuer       string
	oktaAudience     string
	oktaClientID     string
	oktaGroupsClaim  string
	oktaHTTPClient   *http.Client
}

func buildAuthenticator(opts authOptions) (Authenticator, error) {
	hasStatic := strings.TrimSpace(opts.bearerTokensFile) != ""
	hasOkta := strings.TrimSpace(opts.oktaIssuer) != ""

	if hasStatic && hasOkta {
		return nil, errors.New("cannot configure both --okta-issuer and --bearer-tokens-file")
	}
	if hasStatic {
		if strings.TrimSpace(opts.oktaAudience) != "" || strings.TrimSpace(opts.oktaClientID) != "" {
			return nil, errors.New("cannot combine Okta flags with --bearer-tokens-file")
		}
		return LoadStaticTokenAuthenticator(opts.bearerTokensFile)
	}
	if hasOkta {
		if strings.TrimSpace(opts.oktaAudience) == "" {
			return nil, errors.New("--okta-audience is required when --okta-issuer is set")
		}
		return internalauth.NewOktaAuthenticator(internalauth.OktaConfig{
			Issuer:      opts.oktaIssuer,
			Audience:    opts.oktaAudience,
			ClientID:    opts.oktaClientID,
			GroupsClaim: opts.oktaGroupsClaim,
			HTTPClient:  opts.oktaHTTPClient,
		})
	}
	if strings.TrimSpace(opts.oktaAudience) != "" || strings.TrimSpace(opts.oktaClientID) != "" {
		return nil, errors.New("--okta-issuer is required when --okta-audience or --okta-client-id is set")
	}
	return nil, nil
}

type bffOptions struct {
	oktaIssuer           string
	oktaGroupsClaim      string
	clientID             string
	clientSecretFile     string
	redirectURL          string
	sessionSecretFile    string
	allowInsecureCookies bool
	allowInsecureHTTP    bool
	httpClient           *http.Client
	isAdmin              func(controlplane.Caller) bool
}

func buildBFF(opts bffOptions, auth Authenticator) (*controlplane.SessionManager, *controlplane.BFFHandler, error) {
	hasAny := strings.TrimSpace(opts.clientID) != "" ||
		strings.TrimSpace(opts.clientSecretFile) != "" ||
		strings.TrimSpace(opts.redirectURL) != "" ||
		strings.TrimSpace(opts.sessionSecretFile) != ""
	if !hasAny {
		return nil, nil, nil
	}
	if strings.TrimSpace(opts.oktaIssuer) == "" {
		return nil, nil, errors.New("--okta-issuer is required when BFF OIDC flags are set")
	}
	if strings.TrimSpace(opts.clientID) == "" {
		return nil, nil, errors.New("--bff-oidc-client-id is required when BFF OIDC flags are set")
	}
	if strings.TrimSpace(opts.redirectURL) == "" {
		return nil, nil, errors.New("--bff-redirect-url is required when BFF OIDC flags are set")
	}
	if strings.TrimSpace(opts.sessionSecretFile) == "" {
		return nil, nil, errors.New("--bff-session-secret-file is required when BFF OIDC flags are set")
	}
	if auth == nil {
		return nil, nil, errors.New("an authenticator is required when BFF OIDC flags are set")
	}

	rawSessionSecret, err := os.ReadFile(opts.sessionSecretFile)
	if err != nil {
		return nil, nil, fmt.Errorf("read --bff-session-secret-file: %w", err)
	}
	sessionSecret := bytes.TrimRight(rawSessionSecret, "\r\n")
	sessions, err := controlplane.NewSessionManager(sessionSecret, controlplane.DefaultSessionTTL, opts.allowInsecureCookies)
	if err != nil {
		return nil, nil, err
	}

	var clientSecret string
	if strings.TrimSpace(opts.clientSecretFile) != "" {
		rawClientSecret, err := os.ReadFile(opts.clientSecretFile)
		if err != nil {
			return nil, nil, fmt.Errorf("read --bff-oidc-client-secret-file: %w", err)
		}
		clientSecret = string(bytes.TrimRight(rawClientSecret, "\r\n"))
	}

	var idTokenVerifier controlplane.TokenVerifier
	if _, ok := auth.(*internalauth.OktaAuthenticator); ok {
		// Okta ID tokens carry aud == client_id (and no cid), whereas API Bearer access
		// tokens carry aud == auth server audience (e.g. api://default) and typically omit
		// email/name. Use a dedicated ID-token verifier for BFF callbacks while keeping
		// Verifier set to the API authenticator for Bearer requests (including /auth/me).
		v, err := internalauth.NewOktaAuthenticator(internalauth.OktaConfig{
			Issuer:            opts.oktaIssuer,
			Audience:          opts.clientID,
			ClientID:          "",
			GroupsClaim:       opts.oktaGroupsClaim,
			HTTPClient:        opts.httpClient,
			AllowInsecureHTTP: opts.allowInsecureHTTP,
		})
		if err != nil {
			return nil, nil, fmt.Errorf("initialize BFF ID-token verifier: %w", err)
		}
		idTokenVerifier = v
	}

	bff, err := controlplane.NewBFFHandler(controlplane.BFFConfig{
		Issuer:                        opts.oktaIssuer,
		ClientID:                      opts.clientID,
		ClientSecret:                  clientSecret,
		RedirectURL:                   opts.redirectURL,
		Sessions:                      sessions,
		Verifier:                      auth,
		IDTokenVerifier:               idTokenVerifier,
		HTTPClient:                    opts.httpClient,
		AllowInsecureHTTP:             opts.allowInsecureHTTP,
		AllowInsecureLoopbackRedirect: opts.allowInsecureCookies,
		IsAdmin:                       opts.isAdmin,
	})
	if err != nil {
		return nil, nil, err
	}
	return sessions, bff, nil
}

func buildMinter(signingKeyFile, kid string, allowEphemeral bool, ttl time.Duration) (*controlplane.TokenMinter, error) {
	if strings.TrimSpace(signingKeyFile) != "" {
		return controlplane.LoadTokenMinterFromFile(signingKeyFile, ttl)
	}
	if !allowEphemeral {
		return nil, errors.New("refusing to start without --signing-key-file (pass --allow-ephemeral-key for non-production ephemeral keys)")
	}
	return controlplane.GenerateTokenMinter(kid, ttl)
}

func buildConversationStore(driver, dsnFile string) (controlplane.ConversationStore, func() error, error) {
	dsnFile = strings.TrimSpace(dsnFile)
	if dsnFile == "" {
		return controlplane.NewMemoryConversationStore(), nil, nil
	}
	cleanPath := filepath.Clean(dsnFile)
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, nil, fmt.Errorf("read --conversations-dsn-file %q: %w", cleanPath, err)
	}
	dsn := strings.TrimSpace(string(raw))
	if dsn == "" {
		return nil, nil, fmt.Errorf("--conversations-dsn-file %q is empty", cleanPath)
	}
	driver = strings.TrimSpace(driver)
	if driver == "" {
		driver = "pgx"
	}
	store, err := controlplane.OpenPostgresConversationStore(driver, dsn)
	if err != nil {
		return nil, nil, err
	}
	return store, store.Close, nil
}

type mcpSecretsOptions struct {
	backend           string
	namespace         string
	endpoint          string
	tokenFile         string
	allowInsecureHTTP bool
	httpClient        *http.Client
}

func buildSecretsWriter(opts mcpSecretsOptions, k8sClient client.Client) (controlplane.SecretsWriter, error) {
	backend := strings.ToLower(strings.TrimSpace(opts.backend))
	namespace := strings.TrimSpace(opts.namespace)
	endpoint := strings.TrimSpace(opts.endpoint)
	tokenFile := strings.TrimSpace(opts.tokenFile)

	switch backend {
	case "":
		if namespace != "" || endpoint != "" || tokenFile != "" {
			return nil, errors.New("--mcp-secrets-backend must be set to \"kube\" or \"http\" when other --mcp-secrets-* flags are provided")
		}
		return nil, nil

	case "kube":
		if endpoint != "" || tokenFile != "" {
			return nil, errors.New("--mcp-secrets-endpoint and --mcp-secrets-token-file are only valid with --mcp-secrets-backend=http")
		}
		return controlplane.NewKubeSecretSecretsWriter(k8sClient, namespace)

	case "http":
		if namespace != "" {
			return nil, errors.New("--mcp-secrets-namespace is only valid with --mcp-secrets-backend=kube")
		}
		if endpoint == "" {
			return nil, errors.New("--mcp-secrets-endpoint is required when --mcp-secrets-backend=http")
		}
		var token string
		if tokenFile != "" {
			cleanPath := filepath.Clean(tokenFile)
			raw, err := os.ReadFile(cleanPath)
			if err != nil {
				return nil, fmt.Errorf("read --mcp-secrets-token-file %q: %w", cleanPath, err)
			}
			token = strings.TrimSpace(string(raw))
			if token == "" {
				return nil, fmt.Errorf("--mcp-secrets-token-file %q is empty", cleanPath)
			}
		}
		w, err := controlplane.NewHTTPSecretsWriter(endpoint, token, opts.allowInsecureHTTP)
		if err != nil {
			return nil, err
		}
		if opts.httpClient != nil {
			w.HTTPClient = opts.httpClient
		}
		return w, nil

	default:
		return nil, fmt.Errorf("unsupported --mcp-secrets-backend %q (must be \"kube\" or \"http\")", opts.backend)
	}
}

func newServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

func newMetricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.Handler())
	return mux
}

func newMetricsServer(addr string) *http.Server {
	return newServer(addr, newMetricsHandler())
}

func publishRouterKeys(ctx context.Context, k8sClient client.Client, minter *controlplane.TokenMinter, namespace, prefix, routerDeployment string) (string, error) {
	ring, err := controlplane.NewKeyRing(controlplane.KeyRingEntry{
		KID:       minter.KeyID(),
		PublicKey: minter.PublicKey(),
	})
	if err != nil {
		return "", err
	}
	publisher := &controlplane.KeyRingPublisher{
		Client:           k8sClient,
		Namespace:        namespace,
		NamePrefix:       prefix,
		RouterDeployment: routerDeployment,
	}
	return publisher.Publish(ctx, ring)
}

func parseCommaList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func validateOrphanSweeperConfig(interval, gracePeriod time.Duration) error {
	if interval <= 0 {
		return errors.New("--orphan-sweep-interval must be positive")
	}
	if gracePeriod <= 0 {
		return errors.New("--orphan-grace-period must be positive")
	}
	return nil
}

func main() {
	listenAddr := flag.String("listen-addr", ":8080", "HTTP listen address")
	metricsAddr := flag.String("metrics-addr", ":9090", "Separate HTTP listen address for Prometheus /metrics (\"0\" disables)")
	signingKeyFile := flag.String("signing-key-file", "", "Path to JSON signing key file {\"kid\":\"...\",\"privateKey\":\"...\"}")
	kid := flag.String("kid", "ephemeral-v2", "Key ID used when --allow-ephemeral-key=true and --signing-key-file is empty")
	allowEphemeral := flag.Bool("allow-ephemeral-key", false, "Allow generating an ephemeral Ed25519 signing key when --signing-key-file is omitted")
	bearerTokensFile := flag.String("bearer-tokens-file", "", "Optional path to JSON file mapping bearer tokens to Caller identities")
	oktaIssuer := flag.String("okta-issuer", "", "Okta OIDC issuer URL (https://...) for JWT bearer authentication")
	oktaAudience := flag.String("okta-audience", "", "Required expected JWT aud claim when --okta-issuer is set")
	oktaClientID := flag.String("okta-client-id", "", "Optional expected OAuth client ID (cid or azp claim) when --okta-issuer is set")
	oktaGroupsClaim := flag.String("okta-groups-claim", "groups", "JWT claim name containing caller groups")
	enableSAR := flag.Bool("enable-sar", false, "Enable Kubernetes SubjectAccessReview checks on /v1/sandboxes, /v1/sandboxes/resume, and /v1/tokens/mint")
	tokenTTL := flag.Duration("token-ttl", controlplane.DefaultTokenTTL, "Lifetime of minted Scoped-Token v2 tokens")
	impersonateCaller := flag.Bool("impersonate-caller", false, "Use per-caller Kubernetes impersonation for user-scoped Kennel writes (CreateSandbox, ResumeSandbox)")
	publishKeys := flag.Bool("publish-router-keys", false, "Publish the active signing key public key set to a versioned ConfigMap on startup")
	routerKeysNamespace := flag.String("router-keys-namespace", controlplane.DefaultRouterKeysNamespace, "Namespace for published router verification key ConfigMaps")
	routerKeysPrefix := flag.String("router-keys-prefix", controlplane.DefaultRouterKeysPrefix, "Name prefix for versioned router verification key ConfigMaps")
	routerDeployment := flag.String("router-deployment", "", "Optional sandbox-router Deployment name to annotate when router verification keys ConfigMap changes")
	enableOrphanSweeper := flag.Bool("enable-orphan-sweeper", false, "Run periodic background orphan namespace sweeper")
	orphanSweepInterval := flag.Duration("orphan-sweep-interval", controlplane.DefaultOrphanSweepInterval, "Interval between background orphan namespace sweeps")
	orphanGracePeriod := flag.Duration("orphan-grace-period", controlplane.DefaultOrphanGracePeriod, "Minimum age before an orphan namespace is eligible for deletion")
	routerBaseURL := flag.String("router-base-url", "", "Optional sandbox-router base URL used to construct browserURL responses")
	gatewayURL := flag.String("gateway-url", "", "Optional OpenAI-compatible LLM gateway endpoint for sandbox SSE chat")
	openUIPromptFile := flag.String("openui-prompt-file", "", "Optional path to OpenUI system prompt file injected into sandbox chat")
	bffClientID := flag.String("bff-oidc-client-id", "", "OIDC client ID for browser BFF Authorization Code + PKCE login")
	bffClientSecretFile := flag.String("bff-oidc-client-secret-file", "", "Optional path to file containing OIDC client secret for browser BFF token exchange")
	bffRedirectURL := flag.String("bff-redirect-url", "", "OIDC callback URL (e.g. https://agentfarm.example.com/auth/callback) for browser BFF login")
	bffSessionSecretFile := flag.String("bff-session-secret-file", "", "Path to >=32-byte secret file used to encrypt BFF session cookies")
	allowInsecureCookies := flag.Bool("allow-insecure-cookies", false, "Allow non-Secure BFF session/CSRF cookies and loopback http:// --bff-redirect-url (non-production local HTTP only)")
	adminGroups := flag.String("admin-groups", "", "Comma-separated OIDC/Kubernetes group names granted platform admin access (/v1/admin/*); empty fails closed")
	otelTraceURLTemplate := flag.String("otel-trace-url-template", "", "Optional OpenTelemetry trace URL template containing {requestID} for /v1/health/requests/{id}")
	conversationsDriver := flag.String("conversations-driver", "pgx", "database/sql driver name for Postgres sandbox conversation storage")
	conversationsDSNFile := flag.String("conversations-dsn-file", "", "Optional path to file containing PostgreSQL DSN for persistent sandbox chat history")
	mcpSecretsBackend := flag.String("mcp-secrets-backend", "", "Optional MCP credentials backend (\"kube\" or \"http\")")
	mcpSecretsNamespace := flag.String("mcp-secrets-namespace", "", "Optional central Kubernetes namespace for --mcp-secrets-backend=kube (defaults to caller user namespace)")
	mcpSecretsEndpoint := flag.String("mcp-secrets-endpoint", "", "Secret-manager HTTP bridge endpoint URL for --mcp-secrets-backend=http")
	mcpSecretsTokenFile := flag.String("mcp-secrets-token-file", "", "Optional path to file containing Bearer token for --mcp-secrets-backend=http")

	logging := zap.Options{}
	logging.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&logging)))
	logger := ctrl.Log.WithName("sandbox-controlplane")

	if *enableOrphanSweeper {
		if err := validateOrphanSweeperConfig(*orphanSweepInterval, *orphanGracePeriod); err != nil {
			logger.Error(err, "Invalid orphan sweeper configuration")
			os.Exit(1)
		}
	}

	minter, err := buildMinter(*signingKeyFile, *kid, *allowEphemeral, *tokenTTL)
	if err != nil {
		logger.Error(err, "Initialize token minter")
		os.Exit(1)
	}

	auth, err := buildAuthenticator(authOptions{
		bearerTokensFile: *bearerTokensFile,
		oktaIssuer:       *oktaIssuer,
		oktaAudience:     *oktaAudience,
		oktaClientID:     *oktaClientID,
		oktaGroupsClaim:  *oktaGroupsClaim,
	})
	if err != nil {
		logger.Error(err, "Initialize authenticator")
		os.Exit(1)
	}

	cfg, err := ctrl.GetConfig()
	if err != nil {
		logger.Error(err, "Load Kubernetes configuration")
		os.Exit(1)
	}
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		logger.Error(err, "Register core/v1 scheme")
		os.Exit(1)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		logger.Error(err, "Register apps/v1 scheme")
		os.Exit(1)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		logger.Error(err, "Register agentfarm v1alpha1 scheme")
		os.Exit(1)
	}
	if err := extensionsv1beta1.AddToScheme(scheme); err != nil {
		logger.Error(err, "Register agent-sandbox extensions v1beta1 scheme")
		os.Exit(1)
	}
	k8sClient, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		logger.Error(err, "Create Kubernetes client")
		os.Exit(1)
	}

	var authz internalauth.Authorizer
	if *enableSAR {
		clientset, err := kubernetes.NewForConfig(cfg)
		if err != nil {
			logger.Error(err, "Create Kubernetes clientset for SubjectAccessReview")
			os.Exit(1)
		}
		authz, err = internalauth.NewSARAuthorizer(clientset.AuthorizationV1().SubjectAccessReviews())
		if err != nil {
			logger.Error(err, "Initialize SubjectAccessReview authorizer")
			os.Exit(1)
		}
	}

	sigCtx := ctrl.SetupSignalHandler()
	runCtx, cancelRun := context.WithCancel(sigCtx)
	defer cancelRun()

	if *publishKeys {
		publishCtx, cancelPublish := context.WithTimeout(runCtx, 30*time.Second)
		cmName, err := publishRouterKeys(publishCtx, k8sClient, minter, *routerKeysNamespace, *routerKeysPrefix, *routerDeployment)
		cancelPublish()
		if err != nil {
			logger.Error(err, "Publish router verification keys ConfigMap")
			os.Exit(1)
		}
		effectiveNS := *routerKeysNamespace
		if effectiveNS == "" {
			effectiveNS = controlplane.DefaultRouterKeysNamespace
		}
		logger.Info("Published router verification keys ConfigMap",
			"namespace", effectiveNS,
			"configMap", cmName,
			"routerDeployment", *routerDeployment,
			"kid", minter.KeyID(),
		)
	}

	var openUISystemPrompt string
	if strings.TrimSpace(*openUIPromptFile) != "" {
		promptBytes, err := os.ReadFile(*openUIPromptFile)
		if err != nil {
			logger.Error(err, "Read --openui-prompt-file")
			os.Exit(1)
		}
		openUISystemPrompt = string(promptBytes)
	}

	convStore, closeConversations, err := buildConversationStore(*conversationsDriver, *conversationsDSNFile)
	if err != nil {
		logger.Error(err, "Initialize conversation store")
		os.Exit(1)
	}
	if closeConversations != nil {
		defer func() { _ = closeConversations() }()
	}

	secretsWriter, err := buildSecretsWriter(mcpSecretsOptions{
		backend:   *mcpSecretsBackend,
		namespace: *mcpSecretsNamespace,
		endpoint:  *mcpSecretsEndpoint,
		tokenFile: *mcpSecretsTokenFile,
	}, k8sClient)
	if err != nil {
		logger.Error(err, "Initialize MCP secrets writer")
		os.Exit(1)
	}

	svc := &controlplane.Service{
		Client:               k8sClient,
		Minter:               minter,
		RouterBaseURL:        strings.TrimSpace(*routerBaseURL),
		ConversationStore:    convStore,
		OpenUISystemPrompt:   openUISystemPrompt,
		SecretsWriter:        secretsWriter,
		PresetStore:          controlplane.NewMemoryPresetStore(openUISystemPrompt),
		AdminGroups:          parseCommaList(*adminGroups),
		OTelTraceURLTemplate: strings.TrimSpace(*otelTraceURLTemplate),
	}

	sessions, bffHandler, err := buildBFF(bffOptions{
		oktaIssuer:           *oktaIssuer,
		oktaGroupsClaim:      *oktaGroupsClaim,
		clientID:             *bffClientID,
		clientSecretFile:     *bffClientSecretFile,
		redirectURL:          *bffRedirectURL,
		sessionSecretFile:    *bffSessionSecretFile,
		allowInsecureCookies: *allowInsecureCookies,
		isAdmin:              svc.IsAdmin,
	}, auth)
	if err != nil {
		logger.Error(err, "Initialize BFF session/OIDC handler")
		os.Exit(1)
	}
	if strings.TrimSpace(*gatewayURL) != "" {
		svc.ChatStreamer = &controlplane.HTTPChatStreamer{
			Endpoint:   strings.TrimSpace(*gatewayURL),
			HTTPClient: controlplane.NewChatHTTPClient(),
		}
	}
	if *impersonateCaller {
		svc.UserClient = func(caller controlplane.Caller) (client.Client, error) {
			impCfg := rest.CopyConfig(cfg)
			impCfg.Impersonate = rest.ImpersonationConfig{
				UserName: caller.Subject,
				Groups:   append([]string(nil), caller.Groups...),
			}
			return client.New(impCfg, client.Options{Scheme: scheme, Mapper: k8sClient.RESTMapper()})
		}
	}
	srv := newServer(*listenAddr, NewHandlerWithOptions(svc, auth, HandlerOptions{
		Authorizer: authz,
		Sessions:   sessions,
		BFFHandler: bffHandler,
	}))

	errCh := make(chan error, 3)
	var srvWG sync.WaitGroup
	var bgWG sync.WaitGroup

	if *enableOrphanSweeper {
		sweeper := &controlplane.OrphanSweeperRunner{
			Client:      k8sClient,
			Interval:    *orphanSweepInterval,
			GracePeriod: *orphanGracePeriod,
			Logger:      logger.WithName("orphan-sweeper"),
		}
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			logger.Info("Starting orphan namespace sweeper",
				"interval", *orphanSweepInterval,
				"gracePeriod", *orphanGracePeriod,
			)
			if err := sweeper.Start(runCtx); err != nil {
				errCh <- fmt.Errorf("orphan sweeper: %w", err)
			}
		}()
	}

	var metricsSrv *http.Server
	if addr := strings.TrimSpace(*metricsAddr); addr != "" && addr != "0" {
		metricsSrv = newMetricsServer(addr)
		srvWG.Add(1)
		go func() {
			defer srvWG.Done()
			logger.Info("Starting sandbox-controlplane metrics server", "metricsAddr", addr)
			if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- fmt.Errorf("metrics server: %w", err)
			}
		}()
	}

	srvWG.Add(1)
	go func() {
		defer srvWG.Done()
		logger.Info("Starting sandbox-controlplane HTTP server", "listenAddr", *listenAddr, "kid", minter.KeyID())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("HTTP server: %w", err)
		}
	}()

	var runErr error
	select {
	case err := <-errCh:
		runErr = err
	case <-runCtx.Done():
	}

	cancelRun()

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancelShutdown()

	var shutdownErr error
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error(err, "Graceful HTTP shutdown failed")
		shutdownErr = errors.Join(shutdownErr, err)
	}
	if metricsSrv != nil {
		if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
			logger.Error(err, "Graceful metrics server shutdown failed")
			shutdownErr = errors.Join(shutdownErr, err)
		}
	}

	srvWG.Wait()
	bgWG.Wait()

	if runErr != nil {
		logger.Error(runErr, "Control-plane component failed")
		os.Exit(1)
	}
	if shutdownErr != nil {
		os.Exit(1)
	}
}
