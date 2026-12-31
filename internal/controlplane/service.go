package controlplane

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

// CreateSandboxRequest matches CreateSandboxRequest in proto/agentfarm/v1/controlplane.proto.
type CreateSandboxRequest struct {
	Profile        string   `json:"profile"`
	Name           string   `json:"name"`
	RepoURL        string   `json:"repoURL,omitempty"`
	GitRef         string   `json:"gitRef,omitempty"`
	MCPServerNames []string `json:"mcpServerNames,omitempty"`
	Presets        []string `json:"presets,omitempty"`
}

// CreateSandboxResponse returns the created or existing Kennel coordinates and sandbox token.
type CreateSandboxResponse struct {
	Namespace     string `json:"namespace"`
	KennelName    string `json:"kennelName"`
	Token         string `json:"token"`
	ExpiresAtUnix int64  `json:"expiresAtUnix"`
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
			Profile:       req.Profile,
			Owner:         caller.Subject,
			RepoURL:       req.RepoURL,
			GitRef:        req.GitRef,
			Presets:       append([]string(nil), req.Presets...),
			OperatingMode: agentfarmv1alpha1.OperatingModeRunning,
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
	}, nil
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
	return &MintTokenResponse{
		Token:         tok,
		ExpiresAtUnix: exp.Unix(),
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

func kennelToSummary(k *agentfarmv1alpha1.Kennel) SandboxSummary {
	phase := string(k.Status.Phase)
	if !k.DeletionTimestamp.IsZero() {
		phase = string(agentfarmv1alpha1.KennelPhaseDeleting)
	} else if phase == "" {
		phase = string(agentfarmv1alpha1.KennelPhasePending)
	}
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
	conds := make([]ConditionSummary, 0, len(k.Status.Conditions))
	for _, c := range k.Status.Conditions {
		conds = append(conds, ConditionSummary{
			Type:               c.Type,
			Status:             string(c.Status),
			Reason:             c.Reason,
			Message:            c.Message,
			LastTransitionTime: c.LastTransitionTime.UTC().Format(time.RFC3339),
			ObservedGeneration: c.ObservedGeneration,
		})
	}
	return SandboxSummary{
		Name:              k.Name,
		Namespace:         k.Namespace,
		Profile:           k.Spec.Profile,
		Owner:             k.Spec.Owner,
		RepoURL:           k.Spec.RepoURL,
		GitRef:            k.Spec.GitRef,
		OperatingMode:     string(k.Spec.OperatingMode),
		Phase:             phase,
		APIURL:            k.Status.APIURL,
		GatewayKeyRef:     gwRef,
		ExpiresAt:         expiresAt,
		DeletionTimestamp: deletedAt,
		Generation:        k.Generation,
		Conditions:        conds,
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

// DeleteSandbox deletes a Kennel CR owned by caller.Subject.
func (s *Service) DeleteSandbox(ctx context.Context, caller Caller, req DeleteSandboxRequest) error {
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
	if err := writeClient.Delete(ctx, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, req.Namespace, req.KennelName)
		}
		if apierrors.IsForbidden(err) {
			return fmt.Errorf("%w: %v", ErrPermissionDenied, err)
		}
		return fmt.Errorf("controlplane: delete kennel: %w", err)
	}
	return nil
}
