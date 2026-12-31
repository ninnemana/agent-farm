package controlplane

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// UserCredentialsSecretName matches controller.DefaultSecretStoreName.
	UserCredentialsSecretName = "user-credentials"

	// UserCredentialsProjectIDKey matches controller.SecretKeyProjectID.
	UserCredentialsProjectIDKey = "projectID"

	// UserCredentialsJSONKey matches controller.SecretKeyCredentials.
	UserCredentialsJSONKey = "secret-access-credentials"
)

// SecretsWriter writes per-user MCP credential payloads into an external secret manager.
type SecretsWriter interface {
	WriteMCPCredentials(ctx context.Context, backendPath string, payload map[string]string) error
}

// mcpBackendPath derives the secret backend path matching internal/controller/secrets.go.
func mcpBackendPath(namespace, team string) string {
	hash := strings.TrimPrefix(namespace, "u-")
	t := strings.ToLower(strings.TrimSpace(team))
	if t == "" {
		return fmt.Sprintf("users/%s/mcp", hash)
	}
	return fmt.Sprintf("teams/%s/users/%s/mcp", t, hash)
}

// SetUserCredentials upserts the per-user "user-credentials" Secret in the caller's namespace.
// It never logs or echoes credential bytes in errors.
func (s *Service) SetUserCredentials(ctx context.Context, caller Caller, projectID string, credentialsJSON []byte) error {
	if s == nil || s.Client == nil {
		return errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	trimmedProjectID := strings.TrimSpace(projectID)
	if trimmedProjectID == "" {
		return fmt.Errorf("%w: projectID is required", ErrInvalidArgument)
	}
	trimmedCreds := bytes.TrimSpace(credentialsJSON)
	if len(trimmedCreds) == 0 {
		return fmt.Errorf("%w: credentialsJSON is required", ErrInvalidArgument)
	}
	var parsed map[string]any
	if err := json.Unmarshal(trimmedCreds, &parsed); err != nil || parsed == nil {
		return fmt.Errorf("%w: credentialsJSON must be a valid JSON object", ErrInvalidArgument)
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	key := types.NamespacedName{Namespace: ns, Name: UserCredentialsSecretName}

	var existing corev1.Secret
	err := s.Client.Get(ctx, key, &existing)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("controlplane: get user-credentials secret: %w", err)
		}
		sec := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns,
				Name:      UserCredentialsSecretName,
				Labels: map[string]string{
					managedByLabelKey: managedByControlPlane,
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{
				UserCredentialsProjectIDKey: []byte(trimmedProjectID),
				UserCredentialsJSONKey:      append([]byte(nil), trimmedCreds...),
			},
		}
		if err := s.Client.Create(ctx, sec); err != nil {
			return fmt.Errorf("controlplane: create user-credentials secret: %w", err)
		}
		return nil
	}

	if !existing.DeletionTimestamp.IsZero() {
		return fmt.Errorf("%w: user-credentials secret is being deleted", ErrFailedPrecondition)
	}
	before := existing.DeepCopy()
	if existing.Labels == nil {
		existing.Labels = map[string]string{}
	}
	existing.Labels[managedByLabelKey] = managedByControlPlane
	if existing.Data == nil {
		existing.Data = map[string][]byte{}
	}
	existing.Data[UserCredentialsProjectIDKey] = []byte(trimmedProjectID)
	existing.Data[UserCredentialsJSONKey] = append([]byte(nil), trimmedCreds...)
	if err := s.Client.Patch(ctx, &existing, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("controlplane: update user-credentials secret: %w", err)
	}
	return nil
}

// WriteMCPCredentials derives the caller's backend secret path from their User CR and writes
// payload through the configured SecretsWriter.
func (s *Service) WriteMCPCredentials(ctx context.Context, caller Caller, payload map[string]string) (string, error) {
	if s == nil || s.Client == nil {
		return "", errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return "", fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if s.SecretsWriter == nil {
		return "", fmt.Errorf("%w: secrets writer is not configured", ErrFailedPrecondition)
	}
	if len(payload) == 0 {
		return "", fmt.Errorf("%w: credentials payload must not be empty", ErrInvalidArgument)
	}

	payloadCopy := make(map[string]string, len(payload))
	for k, v := range payload {
		if strings.TrimSpace(k) == "" {
			return "", fmt.Errorf("%w: credential key must not be empty", ErrInvalidArgument)
		}
		payloadCopy[k] = v
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	var user agentfarmv1alpha1.User
	if err := s.Client.Get(ctx, types.NamespacedName{Name: ns}, &user); err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("%w: user %q not found", ErrNotFound, ns)
		}
		return "", fmt.Errorf("controlplane: get user: %w", err)
	}
	if user.Spec.Subject != caller.Subject {
		return "", fmt.Errorf("%w: caller does not own user %q", ErrPermissionDenied, ns)
	}
	if !user.DeletionTimestamp.IsZero() {
		return "", fmt.Errorf("%w: user %q is being deleted", ErrFailedPrecondition, ns)
	}

	backendPath := mcpBackendPath(ns, user.Spec.Team)
	if err := s.SecretsWriter.WriteMCPCredentials(ctx, backendPath, payloadCopy); err != nil {
		return "", fmt.Errorf("controlplane: write mcp credentials: %w", err)
	}
	return backendPath, nil
}
