package controlplane

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// APIKeyPrefix identifies user-minted Agent Farm API keys.
	APIKeyPrefix = "af_k_"

	// APIKeysConfigMapName stores hashed API key metadata in each user's namespace.
	APIKeysConfigMapName = "agentfarm-api-keys"

	managedByLabelKey     = "agentfarm.dev/managed-by"
	managedByControlPlane = "sandbox-controlplane"
	apiKeysDataKey        = "keys.json"
	apiKeyEntropyBytes    = 24
	apiKeyIDBytes         = 8
	apiKeyMaxNameLength   = 64
	apiKeyDisplayChars    = 6
)

// APIKeySummary describes a persisted API key without revealing its secret material.
type APIKeySummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	CreatedAt string `json:"createdAt"`
	LastUsed  string `json:"lastUsed,omitempty"`
}

// CreateAPIKeyResult returns key metadata plus the one-time plaintext secret.
type CreateAPIKeyResult struct {
	Key    APIKeySummary `json:"key"`
	Secret string        `json:"secret"`
}

// storedAPIKey is persisted in ConfigMap Data["keys.json"]. It MUST NEVER store plaintext secrets.
type storedAPIKey struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Prefix    string `json:"prefix"`
	Owner     string `json:"owner"`
	KeyHash   string `json:"keyHash"`
	CreatedAt string `json:"createdAt"`
	LastUsed  string `json:"lastUsed,omitempty"`
}

func (r storedAPIKey) summary() APIKeySummary {
	return APIKeySummary{
		ID:        r.ID,
		Name:      r.Name,
		Prefix:    r.Prefix,
		CreatedAt: r.CreatedAt,
		LastUsed:  r.LastUsed,
	}
}

func hashAPIKey(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (s *Service) loadAPIKeysConfigMap(ctx context.Context, namespace string) (*corev1.ConfigMap, []storedAPIKey, bool, error) {
	var cm corev1.ConfigMap
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: APIKeysConfigMapName}, &cm)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, false, nil
		}
		return nil, nil, false, fmt.Errorf("controlplane: get api keys configmap: %w", err)
	}
	if cm.Labels[managedByLabelKey] != managedByControlPlane {
		return nil, nil, true, fmt.Errorf("%w: configmap %s/%s is not managed by %s", ErrFailedPrecondition, namespace, APIKeysConfigMapName, managedByControlPlane)
	}
	raw := strings.TrimSpace(cm.Data[apiKeysDataKey])
	if raw == "" {
		return &cm, []storedAPIKey{}, true, nil
	}
	var records []storedAPIKey
	if err := json.Unmarshal([]byte(raw), &records); err != nil {
		return nil, nil, true, fmt.Errorf("controlplane: decode api keys store: %w", err)
	}
	return &cm, records, true, nil
}

// ListAPIKeys returns all API keys owned by caller in their namespace.
func (s *Service) ListAPIKeys(ctx context.Context, caller Caller) ([]APIKeySummary, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	_, records, exists, err := s.loadAPIKeysConfigMap(ctx, ns)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []APIKeySummary{}, nil
	}

	out := make([]APIKeySummary, 0, len(records))
	for _, rec := range records {
		if rec.Owner != caller.Subject {
			continue
		}
		out = append(out, rec.summary())
	}
	return out, nil
}

// CreateAPIKey mints a new prefixed API key, persists only its SHA-256 hash and metadata,
// and returns the plaintext secret once.
func (s *Service) CreateAPIKey(ctx context.Context, caller Caller, name string) (*CreateAPIKeyResult, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	trimmedName := strings.TrimSpace(name)
	if trimmedName == "" || len(trimmedName) > apiKeyMaxNameLength {
		return nil, fmt.Errorf("%w: api key name must be between 1 and %d characters", ErrInvalidArgument, apiKeyMaxNameLength)
	}

	secretBytes := make([]byte, apiKeyEntropyBytes)
	if _, err := rand.Read(secretBytes); err != nil {
		return nil, fmt.Errorf("controlplane: generate api key entropy: %w", err)
	}
	idBytes := make([]byte, apiKeyIDBytes)
	if _, err := rand.Read(idBytes); err != nil {
		return nil, fmt.Errorf("controlplane: generate api key id: %w", err)
	}

	rawKey := APIKeyPrefix + base64.RawURLEncoding.EncodeToString(secretBytes)
	prefix := rawKey[:len(APIKeyPrefix)+apiKeyDisplayChars]
	rec := storedAPIKey{
		ID:        "key-" + hex.EncodeToString(idBytes),
		Name:      trimmedName,
		Prefix:    prefix,
		Owner:     caller.Subject,
		KeyHash:   hashAPIKey(rawKey),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	cm, records, exists, err := s.loadAPIKeysConfigMap(ctx, ns)
	if err != nil {
		return nil, err
	}
	records = append(records, rec)
	encoded, err := json.Marshal(records)
	if err != nil {
		return nil, fmt.Errorf("controlplane: encode api keys store: %w", err)
	}

	if !exists {
		newCM := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns,
				Name:      APIKeysConfigMapName,
				Labels: map[string]string{
					managedByLabelKey: managedByControlPlane,
				},
			},
			Data: map[string]string{
				apiKeysDataKey: string(encoded),
			},
		}
		if err := s.Client.Create(ctx, newCM); err != nil {
			return nil, fmt.Errorf("controlplane: create api keys configmap: %w", err)
		}
	} else {
		before := cm.DeepCopy()
		if cm.Data == nil {
			cm.Data = map[string]string{}
		}
		cm.Data[apiKeysDataKey] = string(encoded)
		if err := s.Client.Patch(ctx, cm, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return nil, fmt.Errorf("controlplane: update api keys configmap: %w", err)
		}
	}

	return &CreateAPIKeyResult{
		Key:    rec.summary(),
		Secret: rawKey,
	}, nil
}

// DeleteAPIKey revokes an API key by ID in the caller's namespace.
func (s *Service) DeleteAPIKey(ctx context.Context, caller Caller, id string) error {
	if s == nil || s.Client == nil {
		return errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	trimmedID := strings.TrimSpace(id)
	if trimmedID == "" {
		return fmt.Errorf("%w: api key id is required", ErrInvalidArgument)
	}

	ns := identity.NamespaceForSubject(caller.Subject)
	cm, records, exists, err := s.loadAPIKeysConfigMap(ctx, ns)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: api key %q not found", ErrNotFound, trimmedID)
	}

	filtered := make([]storedAPIKey, 0, len(records))
	found := false
	for _, rec := range records {
		if rec.ID == trimmedID && rec.Owner == caller.Subject {
			found = true
			continue
		}
		filtered = append(filtered, rec)
	}
	if !found {
		return fmt.Errorf("%w: api key %q not found", ErrNotFound, trimmedID)
	}

	encoded, err := json.Marshal(filtered)
	if err != nil {
		return fmt.Errorf("controlplane: encode api keys store: %w", err)
	}
	before := cm.DeepCopy()
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	cm.Data[apiKeysDataKey] = string(encoded)
	if err := s.Client.Patch(ctx, cm, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("controlplane: update api keys configmap: %w", err)
	}
	return nil
}

// VerifyAPIKey validates rawKey against the hashed records in namespace using constant-time comparison.
func (s *Service) VerifyAPIKey(ctx context.Context, rawKey string, namespace string) (*APIKeySummary, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(namespace) == "" || !strings.HasPrefix(rawKey, APIKeyPrefix) {
		return nil, fmt.Errorf("%w: invalid api key", ErrPermissionDenied)
	}

	_, records, exists, err := s.loadAPIKeysConfigMap(ctx, namespace)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("%w: invalid api key", ErrPermissionDenied)
	}

	wantHash := []byte(hashAPIKey(rawKey))
	var matched *APIKeySummary
	for _, rec := range records {
		if subtle.ConstantTimeCompare([]byte(rec.KeyHash), wantHash) == 1 {
			summary := rec.summary()
			matched = &summary
		}
	}
	if matched == nil {
		return nil, fmt.Errorf("%w: invalid api key", ErrPermissionDenied)
	}
	return matched, nil
}
