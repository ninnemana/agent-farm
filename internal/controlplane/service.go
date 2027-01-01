package controlplane

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/agent-sandbox/sandbox-router/authz"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Typed sentinel errors mapped to RPC / HTTP status codes by transport handlers.
var (
	ErrInvalidArgument    = errors.New("invalid argument")
	ErrPermissionDenied   = errors.New("permission denied")
	ErrNotFound           = errors.New("not found")
	ErrAlreadyExists      = errors.New("already exists")
	ErrFailedPrecondition = errors.New("failed precondition")
)

// Caller describes the authenticated user invoking a control-plane operation.
type Caller struct {
	Subject     string   `json:"subject"`
	Email       string   `json:"email"`
	Team        string   `json:"team,omitempty"`
	DisplayName string   `json:"displayName,omitempty"`
	Groups      []string `json:"groups,omitempty"`
}

// Service implements the request-serving sandbox control-plane operations.
type Service struct {
	Client client.Client
	// UserClient optionally returns a caller-impersonating Kubernetes client used
	// for user-scoped Kennel writes (CreateSandbox, ResumeSandbox) so admission
	// webhooks observe the caller's identity. When nil, Client is used directly.
	UserClient func(caller Caller) (client.Client, error)
	Minter     *TokenMinter
	// RouterBaseURL is an optional sandbox-router base URL (e.g., https://router.agentfarm.local)
	// used to compute browserURL on sandbox-scoped token responses.
	RouterBaseURL string
	// ChatStreamer streams sandbox chat replies from an LLM backend.
	ChatStreamer ChatStreamer
	// ConversationStore persists completed sandbox chat turns keyed by Kennel UID.
	ConversationStore ConversationStore
	// OpenUISystemPrompt is injected as the system prompt for sandbox chat turns.
	OpenUISystemPrompt string
	// SecretsWriter writes per-user MCP credential payloads into an external secret backend.
	SecretsWriter SecretsWriter
	// PresetStore persists personal, team, and built-in presets (Personas, Skills, Guardrails).
	PresetStore PresetStore
	// AdminGroups lists OIDC/Kubernetes group names granted platform admin access (/v1/admin/*).
	// Empty slice fails closed (no caller is treated as admin).
	AdminGroups []string
	// OTelTraceURLTemplate is an optional URL template containing "{requestID}" used to construct
	// external OpenTelemetry trace link-outs in HealthService.LookupRequestID.
	OTelTraceURLTemplate string
}

func (s *Service) sandboxBrowserURL(namespace, kennelName string) string {
	base := strings.TrimRight(strings.TrimSpace(s.RouterBaseURL), "/")
	if base == "" {
		return ""
	}
	return base + "/sandbox/" + namespace + "/" + kennelName + "/"
}

func (s *Service) clientForKennelWrite(caller Caller) (client.Client, error) {
	if s.UserClient != nil {
		cl, err := s.UserClient(caller)
		if err != nil {
			return nil, fmt.Errorf("controlplane: create caller client: %w", err)
		}
		if cl == nil {
			return nil, errors.New("controlplane: caller client factory returned nil")
		}
		return cl, nil
	}
	return s.Client, nil
}

// SandboxOverridesRequest carries optional container overrides for CreateSandbox.
type SandboxOverridesRequest struct {
	CPU      float64           `json:"cpu,omitempty"`
	MemoryGi float64           `json:"memoryGi,omitempty"`
	Ports    []int32           `json:"ports,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
}

// CreateSandboxRequest matches CreateSandboxRequest in proto/agentfarm/v1/controlplane.proto.
type CreateSandboxRequest struct {
	Profile         string                   `json:"profile"`
	Name            string                   `json:"name"`
	DisplayName     string                   `json:"displayName,omitempty"`
	RequestID       string                   `json:"requestID,omitempty"`
	RepoURL         string                   `json:"repoURL,omitempty"`
	GitRef          string                   `json:"gitRef,omitempty"`
	MCPServerNames  []string                 `json:"mcpServerNames,omitempty"`
	Presets         []string                 `json:"presets,omitempty"`
	FailedPodPolicy string                   `json:"failedPodPolicy,omitempty"`
	DeletionPolicy  string                   `json:"deletionPolicy,omitempty"`
	ShutdownTime    string                   `json:"shutdownTime,omitempty"`
	Overrides       *SandboxOverridesRequest `json:"overrides,omitempty"`
}

// CreateSandboxResponse returns the created or existing Kennel coordinates and sandbox token.
type CreateSandboxResponse struct {
	Namespace     string `json:"namespace"`
	KennelName    string `json:"kennelName"`
	Token         string `json:"token"`
	ExpiresAtUnix int64  `json:"expiresAtUnix"`
	Phase         string `json:"phase,omitempty"`
	APIURL        string `json:"apiURL,omitempty"`
	BrowserURL    string `json:"browserURL,omitempty"`
}

// ResumeSandboxRequest matches ResumeSandboxRequest in proto/agentfarm/v1/controlplane.proto.
type ResumeSandboxRequest struct {
	Namespace  string `json:"namespace"`
	KennelName string `json:"kennelName"`
}

// ResumeSandboxResponse returns a fresh sandbox-scoped token for the resumed Kennel.
type ResumeSandboxResponse struct {
	Token         string `json:"token"`
	ExpiresAtUnix int64  `json:"expiresAtUnix"`
	BrowserURL    string `json:"browserURL,omitempty"`
}

// MintTokenRequest matches MintTokenRequest in proto/agentfarm/v1/controlplane.proto.
type MintTokenRequest struct {
	Namespace  string `json:"namespace"`
	KennelName string `json:"kennelName"`
	Port       int32  `json:"port,omitempty"`
	Method     string `json:"method,omitempty"`
	Path       string `json:"path,omitempty"`
}

// MintTokenResponse matches MintTokenResponse in proto/agentfarm/v1/controlplane.proto.
type MintTokenResponse struct {
	Token         string `json:"token"`
	ExpiresAtUnix int64  `json:"expiresAtUnix"`
	BrowserURL    string `json:"browserURL,omitempty"`
}

// GetUserResponse returns the caller's User CR metadata and status conditions.
type GetUserResponse struct {
	Name        string             `json:"name"`
	Namespace   string             `json:"namespace"`
	Subject     string             `json:"subject"`
	Email       string             `json:"email"`
	Team        string             `json:"team,omitempty"`
	DisplayName string             `json:"displayName,omitempty"`
	Conditions  []ConditionSummary `json:"conditions,omitempty"`
	IsAdmin     bool               `json:"isAdmin"`
}

// GetUser returns the cluster-scoped User CR for caller.
func (s *Service) GetUser(ctx context.Context, caller Caller) (*GetUserResponse, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	var user agentfarmv1alpha1.User
	if err := s.Client.Get(ctx, types.NamespacedName{Name: ns}, &user); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: user %q not found", ErrNotFound, ns)
		}
		return nil, fmt.Errorf("controlplane: get user: %w", err)
	}
	if user.Spec.Subject != caller.Subject {
		return nil, fmt.Errorf("%w: caller does not own user %q", ErrPermissionDenied, ns)
	}

	userNS := user.Status.Namespace
	if userNS == "" {
		userNS = ns
	}
	return &GetUserResponse{
		Name:        user.Name,
		Namespace:   userNS,
		Subject:     user.Spec.Subject,
		Email:       user.Spec.Email,
		Team:        user.Spec.Team,
		DisplayName: user.Spec.DisplayName,
		Conditions:  conditionsToSummary(user.Status.Conditions),
		IsAdmin:     s.IsAdmin(caller),
	}, nil
}

// OnboardUser idempotently creates the cluster-scoped User CR for caller.
func (s *Service) OnboardUser(ctx context.Context, caller Caller) (*agentfarmv1alpha1.User, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(caller.Email) == "" {
		return nil, fmt.Errorf("%w: caller email is required", ErrInvalidArgument)
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	var existing agentfarmv1alpha1.User
	err := s.Client.Get(ctx, types.NamespacedName{Name: ns}, &existing)
	if err == nil {
		if existing.Spec.Subject != caller.Subject {
			return nil, fmt.Errorf("%w: user %q is owned by another subject", ErrAlreadyExists, ns)
		}
		if !existing.DeletionTimestamp.IsZero() {
			return nil, fmt.Errorf("%w: user %q is being deleted", ErrFailedPrecondition, ns)
		}
		return &existing, nil
	}
	if !apierrors.IsNotFound(err) {
		return nil, fmt.Errorf("controlplane: get user: %w", err)
	}

	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{
			Name: ns,
		},
		Spec: agentfarmv1alpha1.UserSpec{
			Subject:     caller.Subject,
			Email:       caller.Email,
			Team:        caller.Team,
			DisplayName: caller.DisplayName,
		},
	}
	if err := s.Client.Create(ctx, user); err != nil {
		if apierrors.IsAlreadyExists(err) {
			var raced agentfarmv1alpha1.User
			if getErr := s.Client.Get(ctx, types.NamespacedName{Name: ns}, &raced); getErr == nil {
				if raced.Spec.Subject != caller.Subject {
					return nil, fmt.Errorf("%w: user %q is owned by another subject", ErrAlreadyExists, ns)
				}
				if !raced.DeletionTimestamp.IsZero() {
					return nil, fmt.Errorf("%w: user %q is being deleted", ErrFailedPrecondition, ns)
				}
				return &raced, nil
			}
			return nil, fmt.Errorf("%w: user %q already exists", ErrAlreadyExists, ns)
		}
		return nil, fmt.Errorf("controlplane: create user: %w", err)
	}
	return user, nil
}

// CreateSandbox idempotently creates a Kennel CR in the caller's namespace and mints a sandbox token.
func (s *Service) CreateSandbox(ctx context.Context, caller Caller, req CreateSandboxRequest) (*CreateSandboxResponse, error) {
	if s == nil || s.Client == nil || s.Minter == nil {
		return nil, errors.New("controlplane: service is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(req.Profile) == "" {
		return nil, fmt.Errorf("%w: profile is required", ErrInvalidArgument)
	}
	if req.Name == "" || len(validation.IsDNS1123Label(req.Name)) != 0 {
		return nil, fmt.Errorf("%w: name must be a valid DNS-1123 label", ErrInvalidArgument)
	}
	if req.GitRef != "" && strings.TrimSpace(req.RepoURL) == "" {
		return nil, fmt.Errorf("%w: gitRef requires repoURL", ErrInvalidArgument)
	}

	var failedPodPolicy agentfarmv1alpha1.FailedPodPolicy
	if req.FailedPodPolicy != "" {
		switch agentfarmv1alpha1.FailedPodPolicy(req.FailedPodPolicy) {
		case agentfarmv1alpha1.FailedPodPolicyRetain, agentfarmv1alpha1.FailedPodPolicyRecreate:
			failedPodPolicy = agentfarmv1alpha1.FailedPodPolicy(req.FailedPodPolicy)
		default:
			return nil, fmt.Errorf("%w: failedPodPolicy must be Retain or Recreate", ErrInvalidArgument)
		}
	}

	var deletionPolicy agentfarmv1alpha1.DeletionPolicy
	if req.DeletionPolicy != "" {
		switch agentfarmv1alpha1.DeletionPolicy(req.DeletionPolicy) {
		case agentfarmv1alpha1.DeletionPolicyDelete, agentfarmv1alpha1.DeletionPolicyRetain:
			deletionPolicy = agentfarmv1alpha1.DeletionPolicy(req.DeletionPolicy)
		default:
			return nil, fmt.Errorf("%w: deletionPolicy must be Delete or Retain", ErrInvalidArgument)
		}
	}

	var shutdownTime *metav1.Time
	if strings.TrimSpace(req.ShutdownTime) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(req.ShutdownTime))
		if err != nil {
			return nil, fmt.Errorf("%w: shutdownTime must be valid RFC3339", ErrInvalidArgument)
		}
		t := metav1.NewTime(parsed.UTC())
		shutdownTime = &t
	}

	overridesSpec, err := buildOverridesSpec(req.Overrides)
	if err != nil {
		return nil, err
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	key := types.NamespacedName{Namespace: ns, Name: req.Name}
	writeClient, err := s.clientForKennelWrite(caller)
	if err != nil {
		return nil, err
	}

	var existing agentfarmv1alpha1.Kennel
	err = writeClient.Get(ctx, key, &existing)
	if err == nil {
		return s.createSandboxFromExisting(&existing, caller.Subject)
	}
	if !apierrors.IsNotFound(err) {
		if apierrors.IsForbidden(err) {
			return nil, fmt.Errorf("%w: %v", ErrPermissionDenied, err)
		}
		return nil, fmt.Errorf("controlplane: get kennel: %w", err)
	}

	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Name:      req.Name,
			Namespace: ns,
		},
		Spec: agentfarmv1alpha1.KennelSpec{
			Profile:         req.Profile,
			Owner:           caller.Subject,
			DisplayName:     req.DisplayName,
			RequestID:       req.RequestID,
			RepoURL:         req.RepoURL,
			GitRef:          req.GitRef,
			Presets:         append([]string(nil), req.Presets...),
			Overrides:       overridesSpec,
			OperatingMode:   agentfarmv1alpha1.OperatingModeRunning,
			FailedPodPolicy: failedPodPolicy,
			DeletionPolicy:  deletionPolicy,
			ShutdownTime:    shutdownTime,
		},
	}
	if len(req.MCPServerNames) > 0 {
		kennel.Spec.Credentials = &agentfarmv1alpha1.CredentialsSpec{
			MCPServerNames: append([]string(nil), req.MCPServerNames...),
		}
	}

	if err := writeClient.Create(ctx, kennel); err != nil {
		if apierrors.IsAlreadyExists(err) {
			var raced agentfarmv1alpha1.Kennel
			if getErr := writeClient.Get(ctx, key, &raced); getErr == nil {
				return s.createSandboxFromExisting(&raced, caller.Subject)
			}
			return nil, fmt.Errorf("%w: kennel %s/%s already exists", ErrAlreadyExists, ns, req.Name)
		}
		if apierrors.IsForbidden(err) {
			return nil, fmt.Errorf("%w: %v", ErrPermissionDenied, err)
		}
		return nil, fmt.Errorf("controlplane: create kennel: %w", err)
	}

	if kennel.UID == "" {
		return nil, errors.New("controlplane: created kennel has empty UID")
	}
	tok, exp, err := s.Minter.MintSandboxToken(ns, kennel.Name, string(kennel.UID))
	RecordTokenMint(tokenMintResult(err))
	if err != nil {
		return nil, fmt.Errorf("controlplane: mint sandbox token: %w", err)
	}
	return &CreateSandboxResponse{
		Namespace:     ns,
		KennelName:    kennel.Name,
		Token:         tok,
		ExpiresAtUnix: exp.Unix(),
		Phase:         kennelPhase(kennel),
		APIURL:        kennel.Status.APIURL,
		BrowserURL:    s.sandboxBrowserURL(ns, kennel.Name),
	}, nil
}

func buildOverridesSpec(req *SandboxOverridesRequest) (agentfarmv1alpha1.OverridesSpec, error) {
	if req == nil {
		return agentfarmv1alpha1.OverridesSpec{}, nil
	}
	var out agentfarmv1alpha1.OverridesSpec

	if len(req.Env) > 0 {
		env := make(map[string]string, len(req.Env))
		for k, v := range req.Env {
			if strings.HasPrefix(k, "AGENTFARM_") || len(validation.IsEnvVarName(k)) != 0 {
				return agentfarmv1alpha1.OverridesSpec{}, fmt.Errorf("%w: invalid environment override %q", ErrInvalidArgument, k)
			}
			env[k] = v
		}
		out.Env = env
	}

	if len(req.Ports) > 0 {
		if len(req.Ports) > 32 {
			return agentfarmv1alpha1.OverridesSpec{}, fmt.Errorf("%w: at most 32 ports may be overridden", ErrInvalidArgument)
		}
		ports := make([]int32, len(req.Ports))
		for i, p := range req.Ports {
			if p < 1 || p > 65535 {
				return agentfarmv1alpha1.OverridesSpec{}, fmt.Errorf("%w: override port %d must be between 1 and 65535", ErrInvalidArgument, p)
			}
			ports[i] = p
		}
		out.Ports = ports
	}

	if math.IsNaN(req.CPU) || math.IsInf(req.CPU, 0) || req.CPU < 0 || req.CPU > 4 {
		return agentfarmv1alpha1.OverridesSpec{}, fmt.Errorf("%w: cpu override must be between 0 and 4", ErrInvalidArgument)
	}
	if math.IsNaN(req.MemoryGi) || math.IsInf(req.MemoryGi, 0) || req.MemoryGi < 0 || req.MemoryGi > 8 {
		return agentfarmv1alpha1.OverridesSpec{}, fmt.Errorf("%w: memoryGi override must be between 0 and 8", ErrInvalidArgument)
	}
	if req.CPU > 0 || req.MemoryGi > 0 {
		reqs := &corev1.ResourceRequirements{
			Limits:   corev1.ResourceList{},
			Requests: corev1.ResourceList{},
		}
		if req.CPU > 0 {
			millis := int64(math.Round(req.CPU * 1000))
			if millis <= 0 {
				return agentfarmv1alpha1.OverridesSpec{}, fmt.Errorf("%w: cpu override must be positive", ErrInvalidArgument)
			}
			q := *resource.NewMilliQuantity(millis, resource.DecimalSI)
			reqs.Limits[corev1.ResourceCPU] = q
			reqs.Requests[corev1.ResourceCPU] = q
		}
		if req.MemoryGi > 0 {
			bytesVal := int64(math.Round(req.MemoryGi * float64(1<<30)))
			if bytesVal <= 0 {
				return agentfarmv1alpha1.OverridesSpec{}, fmt.Errorf("%w: memoryGi override must be positive", ErrInvalidArgument)
			}
			q := *resource.NewQuantity(bytesVal, resource.BinarySI)
			reqs.Limits[corev1.ResourceMemory] = q
			reqs.Requests[corev1.ResourceMemory] = q
		}
		out.Resources = reqs
	}

	return out, nil
}

func (s *Service) createSandboxFromExisting(existing *agentfarmv1alpha1.Kennel, subject string) (*CreateSandboxResponse, error) {
	if existing.Spec.Owner != subject {
		return nil, fmt.Errorf("%w: kennel %s/%s is owned by another user", ErrAlreadyExists, existing.Namespace, existing.Name)
	}
	if !existing.DeletionTimestamp.IsZero() {
		return nil, fmt.Errorf("%w: kennel %s/%s is being deleted", ErrFailedPrecondition, existing.Namespace, existing.Name)
	}
	if existing.UID == "" {
		return nil, errors.New("controlplane: existing kennel has empty UID")
	}
	tok, exp, err := s.Minter.MintSandboxToken(existing.Namespace, existing.Name, string(existing.UID))
	RecordTokenMint(tokenMintResult(err))
	if err != nil {
		return nil, fmt.Errorf("controlplane: mint sandbox token: %w", err)
	}
	return &CreateSandboxResponse{
		Namespace:     existing.Namespace,
		KennelName:    existing.Name,
		Token:         tok,
		ExpiresAtUnix: exp.Unix(),
		Phase:         kennelPhase(existing),
		APIURL:        existing.Status.APIURL,
		BrowserURL:    s.sandboxBrowserURL(existing.Namespace, existing.Name),
	}, nil
}

// ResumeSandbox idempotently patches Kennel.Spec.OperatingMode to Running and returns a fresh token.
func (s *Service) ResumeSandbox(ctx context.Context, caller Caller, req ResumeSandboxRequest) (*ResumeSandboxResponse, error) {
	if s == nil || s.Client == nil || s.Minter == nil {
		return nil, errors.New("controlplane: service is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(req.Namespace) == "" || strings.TrimSpace(req.KennelName) == "" {
		return nil, fmt.Errorf("%w: namespace and kennelName are required", ErrInvalidArgument)
	}
	if req.Namespace != identity.NamespaceForSubject(caller.Subject) {
		return nil, fmt.Errorf("%w: namespace does not match caller identity", ErrPermissionDenied)
	}

	writeClient, err := s.clientForKennelWrite(caller)
	if err != nil {
		return nil, err
	}

	var kennel agentfarmv1alpha1.Kennel
	if err := writeClient.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: req.KennelName}, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, req.Namespace, req.KennelName)
		}
		if apierrors.IsForbidden(err) {
			return nil, fmt.Errorf("%w: %v", ErrPermissionDenied, err)
		}
		return nil, fmt.Errorf("controlplane: get kennel: %w", err)
	}
	if kennel.Spec.Owner != caller.Subject {
		return nil, fmt.Errorf("%w: caller does not own kennel", ErrPermissionDenied)
	}
	if !kennel.DeletionTimestamp.IsZero() {
		return nil, fmt.Errorf("%w: kennel is being deleted", ErrFailedPrecondition)
	}
	if kennel.UID == "" {
		return nil, errors.New("controlplane: kennel has empty UID")
	}

	if kennel.Spec.OperatingMode != agentfarmv1alpha1.OperatingModeRunning {
		patch := client.MergeFrom(kennel.DeepCopy())
		kennel.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeRunning
		if err := writeClient.Patch(ctx, &kennel, patch); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, req.Namespace, req.KennelName)
			}
			if apierrors.IsForbidden(err) {
				return nil, fmt.Errorf("%w: %v", ErrPermissionDenied, err)
			}
			return nil, fmt.Errorf("controlplane: patch kennel operating mode: %w", err)
		}
	}

	tok, exp, err := s.Minter.MintSandboxToken(kennel.Namespace, kennel.Name, string(kennel.UID))
	RecordTokenMint(tokenMintResult(err))
	if err != nil {
		return nil, fmt.Errorf("controlplane: mint sandbox token: %w", err)
	}
	return &ResumeSandboxResponse{
		Token:         tok,
		ExpiresAtUnix: exp.Unix(),
		BrowserURL:    s.sandboxBrowserURL(kennel.Namespace, kennel.Name),
	}, nil
}

// MintToken verifies caller ownership of the target Kennel and mints either a sandbox-scoped
// token (when Port, Method, and Path are all empty/zero) or a route-scoped token.
func (s *Service) MintToken(ctx context.Context, caller Caller, req MintTokenRequest) (*MintTokenResponse, error) {
	resp, err := s.mintToken(ctx, caller, req)
	RecordTokenMint(tokenMintResult(err))
	return resp, err
}

func (s *Service) mintToken(ctx context.Context, caller Caller, req MintTokenRequest) (*MintTokenResponse, error) {
	if s == nil || s.Client == nil || s.Minter == nil {
		return nil, errors.New("controlplane: service is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(req.Namespace) == "" || strings.TrimSpace(req.KennelName) == "" {
		return nil, fmt.Errorf("%w: namespace and kennelName are required", ErrInvalidArgument)
	}
	if req.Namespace != identity.NamespaceForSubject(caller.Subject) {
		return nil, fmt.Errorf("%w: namespace does not match caller identity", ErrPermissionDenied)
	}

	sandboxScoped := req.Port == 0 && req.Method == "" && req.Path == ""
	if !sandboxScoped {
		if req.Port < 1 || req.Port > 65535 {
			return nil, fmt.Errorf("%w: port must be between 1 and 65535", ErrInvalidArgument)
		}
		if strings.TrimSpace(req.Method) == "" || strings.TrimSpace(req.Path) == "" {
			return nil, fmt.Errorf("%w: method and path are required for route-scoped tokens", ErrInvalidArgument)
		}
		if _, err := authz.NormalizeAuthorizationTarget(authz.AuthorizationTarget{
			Namespace:   req.Namespace,
			SandboxName: req.KennelName,
			Port:        int(req.Port),
			Method:      req.Method,
			Path:        req.Path,
		}); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
		}
	}

	var kennel agentfarmv1alpha1.Kennel
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: req.KennelName}, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, req.Namespace, req.KennelName)
		}
		return nil, fmt.Errorf("controlplane: get kennel: %w", err)
	}
	if kennel.Spec.Owner != caller.Subject {
		return nil, fmt.Errorf("%w: caller does not own kennel", ErrPermissionDenied)
	}
	if !kennel.DeletionTimestamp.IsZero() {
		return nil, fmt.Errorf("%w: kennel is being deleted", ErrFailedPrecondition)
	}
	if kennel.UID == "" {
		return nil, errors.New("controlplane: kennel has empty UID")
	}

	var (
		tok string
		exp time.Time
		err error
	)
	if sandboxScoped {
		tok, exp, err = s.Minter.MintSandboxToken(kennel.Namespace, kennel.Name, string(kennel.UID))
	} else {
		tok, exp, err = s.Minter.MintRouteToken(RouteTarget{
			Namespace:  kennel.Namespace,
			KennelName: kennel.Name,
			UID:        string(kennel.UID),
			Port:       int(req.Port),
			Method:     req.Method,
			Path:       req.Path,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("controlplane: mint token: %w", err)
	}
	var browserURL string
	if sandboxScoped {
		browserURL = s.sandboxBrowserURL(kennel.Namespace, kennel.Name)
	}
	return &MintTokenResponse{
		Token:         tok,
		ExpiresAtUnix: exp.Unix(),
		BrowserURL:    browserURL,
	}, nil
}

// ConditionSummary serializes a Kennel status condition for Web/iOS UI consumers.
type ConditionSummary struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message,omitempty"`
	LastTransitionTime string `json:"lastTransitionTime,omitempty"`
	ObservedGeneration int64  `json:"observedGeneration,omitempty"`
}

// SandboxSummary is the control-plane view of a Kennel CR.
type SandboxSummary struct {
	Name              string             `json:"name"`
	Namespace         string             `json:"namespace"`
	Profile           string             `json:"profile"`
	Owner             string             `json:"owner"`
	DisplayName       string             `json:"displayName,omitempty"`
	RepoURL           string             `json:"repoURL,omitempty"`
	GitRef            string             `json:"gitRef,omitempty"`
	OperatingMode     string             `json:"operatingMode"`
	Phase             string             `json:"phase"`
	APIURL            string             `json:"apiURL,omitempty"`
	GatewayKeyRef     string             `json:"gatewayKeyRef,omitempty"`
	ExpiresAt         string             `json:"expiresAt,omitempty"`
	DeletionTimestamp string             `json:"deletionTimestamp,omitempty"`
	Generation        int64              `json:"generation"`
	Conditions        []ConditionSummary `json:"conditions,omitempty"`
}

// SuspendSandboxRequest patches Kennel.Spec.OperatingMode to Suspended.
type SuspendSandboxRequest struct {
	Namespace  string `json:"namespace"`
	KennelName string `json:"kennelName"`
}

// DeleteSandboxRequest deletes a Kennel CR owned by the caller.
type DeleteSandboxRequest struct {
	Namespace  string `json:"namespace"`
	KennelName string `json:"kennelName"`
}

// DeleteSandboxResponse reports delete status and the exact impacted Kubernetes resources.
type DeleteSandboxResponse struct {
	Status            string   `json:"status"`
	ImpactedResources []string `json:"impactedResources"`
}

func kennelPhase(k *agentfarmv1alpha1.Kennel) string {
	if !k.DeletionTimestamp.IsZero() {
		return string(agentfarmv1alpha1.KennelPhaseDeleting)
	}
	if k.Status.Phase == "" {
		return string(agentfarmv1alpha1.KennelPhasePending)
	}
	return string(k.Status.Phase)
}

func conditionsToSummary(conds []metav1.Condition) []ConditionSummary {
	out := make([]ConditionSummary, 0, len(conds))
	for _, c := range conds {
		out = append(out, ConditionSummary{
			Type:               c.Type,
			Status:             string(c.Status),
			Reason:             c.Reason,
			Message:            c.Message,
			LastTransitionTime: c.LastTransitionTime.UTC().Format(time.RFC3339),
			ObservedGeneration: c.ObservedGeneration,
		})
	}
	return out
}

func kennelToSummary(k *agentfarmv1alpha1.Kennel) SandboxSummary {
	var gwRef string
	if k.Status.GatewayKeySecretRef != nil {
		gwRef = k.Status.GatewayKeySecretRef.Name
	}
	var expiresAt string
	if k.Status.ExpiresAt != nil {
		expiresAt = k.Status.ExpiresAt.UTC().Format(time.RFC3339)
	}
	var deletedAt string
	if !k.DeletionTimestamp.IsZero() {
		deletedAt = k.DeletionTimestamp.UTC().Format(time.RFC3339)
	}
	return SandboxSummary{
		Name:              k.Name,
		Namespace:         k.Namespace,
		Profile:           k.Spec.Profile,
		Owner:             k.Spec.Owner,
		DisplayName:       k.Spec.DisplayName,
		RepoURL:           k.Spec.RepoURL,
		GitRef:            k.Spec.GitRef,
		OperatingMode:     string(k.Spec.OperatingMode),
		Phase:             kennelPhase(k),
		APIURL:            k.Status.APIURL,
		GatewayKeyRef:     gwRef,
		ExpiresAt:         expiresAt,
		DeletionTimestamp: deletedAt,
		Generation:        k.Generation,
		Conditions:        conditionsToSummary(k.Status.Conditions),
	}
}

// ListSandboxes returns all Kennels in the caller's namespace owned by caller.Subject.
func (s *Service) ListSandboxes(ctx context.Context, caller Caller) ([]SandboxSummary, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	ns := identity.NamespaceForSubject(caller.Subject)
	var list agentfarmv1alpha1.KennelList
	if err := s.Client.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("controlplane: list kennels: %w", err)
	}
	out := make([]SandboxSummary, 0, len(list.Items))
	for i := range list.Items {
		if list.Items[i].Spec.Owner != caller.Subject {
			continue
		}
		out = append(out, kennelToSummary(&list.Items[i]))
	}
	return out, nil
}

// GetSandbox returns a single Kennel in the caller's namespace owned by caller.Subject.
func (s *Service) GetSandbox(ctx context.Context, caller Caller, name string) (*SandboxSummary, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if name == "" || len(validation.IsDNS1123Label(name)) != 0 {
		return nil, fmt.Errorf("%w: name must be a valid DNS-1123 label", ErrInvalidArgument)
	}
	ns := identity.NamespaceForSubject(caller.Subject)
	var kennel agentfarmv1alpha1.Kennel
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, ns, name)
		}
		return nil, fmt.Errorf("controlplane: get kennel: %w", err)
	}
	if kennel.Spec.Owner != caller.Subject {
		return nil, fmt.Errorf("%w: caller does not own kennel", ErrPermissionDenied)
	}
	summary := kennelToSummary(&kennel)
	return &summary, nil
}

// SuspendSandbox idempotently patches Kennel.Spec.OperatingMode to Suspended.
func (s *Service) SuspendSandbox(ctx context.Context, caller Caller, req SuspendSandboxRequest) error {
	if s == nil || s.Client == nil {
		return errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(req.Namespace) == "" || strings.TrimSpace(req.KennelName) == "" {
		return fmt.Errorf("%w: namespace and kennelName are required", ErrInvalidArgument)
	}
	if req.Namespace != identity.NamespaceForSubject(caller.Subject) {
		return fmt.Errorf("%w: namespace does not match caller identity", ErrPermissionDenied)
	}
	writeClient, err := s.clientForKennelWrite(caller)
	if err != nil {
		return err
	}
	var kennel agentfarmv1alpha1.Kennel
	if err := writeClient.Get(ctx, types.NamespacedName{Namespace: req.Namespace, Name: req.KennelName}, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, req.Namespace, req.KennelName)
		}
		if apierrors.IsForbidden(err) {
			return fmt.Errorf("%w: %v", ErrPermissionDenied, err)
		}
		return fmt.Errorf("controlplane: get kennel: %w", err)
	}
	if kennel.Spec.Owner != caller.Subject {
		return fmt.Errorf("%w: caller does not own kennel", ErrPermissionDenied)
	}
	if !kennel.DeletionTimestamp.IsZero() {
		return fmt.Errorf("%w: kennel is being deleted", ErrFailedPrecondition)
	}
	if kennel.Spec.OperatingMode != agentfarmv1alpha1.OperatingModeSuspended {
		patch := client.MergeFrom(kennel.DeepCopy())
		kennel.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeSuspended
		if err := writeClient.Patch(ctx, &kennel, patch); err != nil {
			if apierrors.IsNotFound(err) {
				return fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, req.Namespace, req.KennelName)
			}
			if apierrors.IsForbidden(err) {
				return fmt.Errorf("%w: %v", ErrPermissionDenied, err)
			}
			return fmt.Errorf("controlplane: patch kennel operating mode: %w", err)
		}
	}
	return nil
}

func impactedResourcesForKennel(k *agentfarmv1alpha1.Kennel) []string {
	hash := strings.TrimPrefix(k.Namespace, "u-")
	impacted := []string{
		fmt.Sprintf("Kennel %s/%s", k.Namespace, k.Name),
		fmt.Sprintf("Sandbox %s/%s", k.Namespace, k.Name),
		fmt.Sprintf("Secret %s/%s-gateway-key", k.Namespace, k.Name),
		fmt.Sprintf("ConfigMap llm/%s-%s-gateway-key", hash, k.Name),
	}
	if k.Spec.Credentials != nil {
		impacted = append(impacted, fmt.Sprintf("ExternalSecret %s/%s-mcp", k.Namespace, k.Name))
	}
	if len(k.Spec.Presets) > 0 {
		impacted = append(impacted, fmt.Sprintf("ConfigMap %s/%s-presets", k.Namespace, k.Name))
	}
	return impacted
}

// DeleteSandboxWithDryRun verifies caller ownership, computes the exact impacted Kubernetes
// resources, and either returns a dry-run preview or deletes the Kennel CR.
func (s *Service) DeleteSandboxWithDryRun(ctx context.Context, caller Caller, namespace, kennelName string, dryRun bool) (*DeleteSandboxResponse, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(namespace) == "" || strings.TrimSpace(kennelName) == "" {
		return nil, fmt.Errorf("%w: namespace and kennelName are required", ErrInvalidArgument)
	}
	if namespace != identity.NamespaceForSubject(caller.Subject) {
		return nil, fmt.Errorf("%w: namespace does not match caller identity", ErrPermissionDenied)
	}
	writeClient, err := s.clientForKennelWrite(caller)
	if err != nil {
		return nil, err
	}
	var kennel agentfarmv1alpha1.Kennel
	if err := writeClient.Get(ctx, types.NamespacedName{Namespace: namespace, Name: kennelName}, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, namespace, kennelName)
		}
		if apierrors.IsForbidden(err) {
			return nil, fmt.Errorf("%w: %v", ErrPermissionDenied, err)
		}
		return nil, fmt.Errorf("controlplane: get kennel: %w", err)
	}
	if kennel.Spec.Owner != caller.Subject {
		return nil, fmt.Errorf("%w: caller does not own kennel", ErrPermissionDenied)
	}

	impacted := impactedResourcesForKennel(&kennel)
	if dryRun {
		return &DeleteSandboxResponse{
			Status:            "dry-run",
			ImpactedResources: impacted,
		}, nil
	}

	if err := writeClient.Delete(ctx, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return &DeleteSandboxResponse{
				Status:            "deleted",
				ImpactedResources: impacted,
			}, nil
		}
		if apierrors.IsForbidden(err) {
			return nil, fmt.Errorf("%w: %v", ErrPermissionDenied, err)
		}
		return nil, fmt.Errorf("controlplane: delete kennel: %w", err)
	}
	return &DeleteSandboxResponse{
		Status:            "deleted",
		ImpactedResources: impacted,
	}, nil
}

// DeleteSandbox deletes a Kennel CR owned by caller.Subject.
func (s *Service) DeleteSandbox(ctx context.Context, caller Caller, req DeleteSandboxRequest) error {
	_, err := s.DeleteSandboxWithDryRun(ctx, caller, req.Namespace, req.KennelName, false)
	return err
}
