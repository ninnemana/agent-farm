package controlplane

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/agent-sandbox/sandbox-router/authz"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// DefaultRouterKeysNamespace is the default namespace for router verification key ConfigMaps.
	DefaultRouterKeysNamespace = "agent-sandbox-system"
	// DefaultRouterKeysPrefix is the default name prefix for versioned router key ConfigMaps.
	DefaultRouterKeysPrefix = "agentfarm-router-keys-"
	// DefaultRouterKeysDataKey is the ConfigMap data key holding the JSON verification key set.
	DefaultRouterKeysDataKey = "keys.json"
	// DefaultKeyRotationAge is the default maximum age before a signing key should be rotated.
	DefaultKeyRotationAge = 90 * 24 * time.Hour

	// RouterKeysManagedByValue is the canonical ManagedByLabel value for sandbox-controlplane resources.
	RouterKeysManagedByValue = "sandbox-controlplane"
	// RouterKeysLabel marks ConfigMaps published as router verification key rings.
	RouterKeysLabel = "agentfarm.dev/router-keys"
	// RouterKeysConfigMapAnnotation records the active router verification keys ConfigMap on the router Deployment pod template.
	RouterKeysConfigMapAnnotation = "agentfarm.dev/router-keys-configmap"
)

// ErrKeyRingConfigMapConflict indicates an existing versioned ConfigMap does not match expected
// sandbox-controlplane ownership or keys.json content.
var ErrKeyRingConfigMapConflict = errors.New("controlplane: router keys configmap ownership or content conflict")

// KeyRingEntry pairs a key identifier (kid) with its Ed25519 public verification key.
type KeyRingEntry struct {
	KID       string
	PublicKey ed25519.PublicKey
}

// KeyRing holds one or more Ed25519 public verification keys (active plus optional retiring keys)
// for sandbox-router Scoped-Token v2 verification.
type KeyRing struct {
	entries []KeyRingEntry
}

// NewKeyRing validates and constructs a deterministic KeyRing from one or more public key entries.
func NewKeyRing(entries ...KeyRingEntry) (*KeyRing, error) {
	if len(entries) == 0 {
		return nil, errors.New("controlplane: key ring must contain at least one key")
	}

	seen := make(map[string]struct{}, len(entries))
	copied := make([]KeyRingEntry, 0, len(entries))
	for _, entry := range entries {
		if entry.KID == "" || strings.TrimSpace(entry.KID) != entry.KID {
			return nil, errors.New("controlplane: key ring entry kid must be non-empty without surrounding whitespace")
		}
		if _, dup := seen[entry.KID]; dup {
			return nil, fmt.Errorf("controlplane: duplicate key ring kid %q", entry.KID)
		}
		if len(entry.PublicKey) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("controlplane: key ring entry %q public key must be %d bytes", entry.KID, ed25519.PublicKeySize)
		}
		seen[entry.KID] = struct{}{}
		copied = append(copied, KeyRingEntry{
			KID:       entry.KID,
			PublicKey: append(ed25519.PublicKey(nil), entry.PublicKey...),
		})
	}

	sort.Slice(copied, func(i, j int) bool {
		return copied[i].KID < copied[j].KID
	})

	ring := &KeyRing{entries: copied}
	if _, err := ring.KeySetJSON(); err != nil {
		return nil, err
	}
	return ring, nil
}

// KeySetJSON renders {"keys":[{"kid":"...","publicKey":"<base64url-32-byte-pubkey>"}]} in
// deterministic order and verifies the output round-trips through authz.ParseScopedTokenVerificationKeys.
func (r *KeyRing) KeySetJSON() ([]byte, error) {
	if r == nil || len(r.entries) == 0 {
		return nil, errors.New("controlplane: key ring is empty")
	}

	doc := keySetDocument{
		Keys: make([]keySetEntry, len(r.entries)),
	}
	for i, entry := range r.entries {
		doc.Keys[i] = keySetEntry{
			KID:       entry.KID,
			PublicKey: base64.RawURLEncoding.EncodeToString(entry.PublicKey),
		}
	}

	data, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("controlplane: marshal key ring JSON: %w", err)
	}

	parsed, err := authz.ParseScopedTokenVerificationKeys(data)
	if err != nil {
		return nil, fmt.Errorf("controlplane: key ring failed router verification parse: %w", err)
	}
	if len(parsed) != len(r.entries) {
		return nil, fmt.Errorf("controlplane: key ring round-trip count mismatch: got %d, want %d", len(parsed), len(r.entries))
	}
	for _, entry := range r.entries {
		pub, ok := parsed[entry.KID]
		if !ok || !pub.Equal(entry.PublicKey) {
			return nil, fmt.Errorf("controlplane: key ring round-trip mismatch for kid %q", entry.KID)
		}
	}

	return data, nil
}

// VersionHash returns a deterministic 12-character lowercase hex digest of KeySetJSON suitable
// for immutable versioned ConfigMap naming.
func (r *KeyRing) VersionHash() (string, error) {
	data, err := r.KeySetJSON()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:12], nil
}

// KeyRingPublisher publishes immutable versioned router verification key ConfigMaps and optionally
// annotates the sandbox-router Deployment pod template to trigger a rolling restart.
type KeyRingPublisher struct {
	Client           client.Client
	Namespace        string
	NamePrefix       string
	RouterDeployment string
	Now              func() time.Time
}

// Publish idempotently creates the versioned ConfigMap <prefix><versionHash> containing keys.json
// and optionally patches RouterDeployment's pod template annotation when changed.
func (p *KeyRingPublisher) Publish(ctx context.Context, ring *KeyRing) (string, error) {
	if p == nil || p.Client == nil {
		return "", errors.New("controlplane: keyring publisher client is nil")
	}
	if ring == nil {
		return "", errors.New("controlplane: key ring is nil")
	}

	ns := p.Namespace
	if ns == "" {
		ns = DefaultRouterKeysNamespace
	}
	if errs := validation.IsDNS1123Label(ns); len(errs) > 0 {
		return "", fmt.Errorf("controlplane: invalid router keys namespace %q (DNS-1123 label): %s", ns, strings.Join(errs, "; "))
	}

	prefix := p.NamePrefix
	if prefix == "" {
		prefix = DefaultRouterKeysPrefix
	}

	keySetJSON, err := ring.KeySetJSON()
	if err != nil {
		return "", err
	}
	versionHash, err := ring.VersionHash()
	if err != nil {
		return "", err
	}

	name := prefix + versionHash
	if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
		return "", fmt.Errorf("controlplane: invalid router keys ConfigMap name %q (DNS-1123 subdomain): %s", name, strings.Join(errs, "; "))
	}

	wantPayload := string(keySetJSON)
	key := types.NamespacedName{Namespace: ns, Name: name}

	var existing corev1.ConfigMap
	err = p.Client.Get(ctx, key, &existing)
	switch {
	case apierrors.IsNotFound(err):
		cm := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: ns,
				Labels: map[string]string{
					ManagedByLabel:  RouterKeysManagedByValue,
					RouterKeysLabel: "true",
				},
			},
			Data: map[string]string{
				DefaultRouterKeysDataKey: wantPayload,
			},
		}
		if createErr := p.Client.Create(ctx, cm); createErr != nil {
			if !apierrors.IsAlreadyExists(createErr) {
				return "", fmt.Errorf("controlplane: create router keys ConfigMap %s/%s: %w", ns, name, createErr)
			}
			var raced corev1.ConfigMap
			if getErr := p.Client.Get(ctx, key, &raced); getErr != nil {
				return "", fmt.Errorf("controlplane: get raced router keys ConfigMap %s/%s: %w", ns, name, getErr)
			}
			if verifyErr := verifyManagedKeyRingConfigMap(&raced, wantPayload); verifyErr != nil {
				return "", verifyErr
			}
		}
	case err == nil:
		if verifyErr := verifyManagedKeyRingConfigMap(&existing, wantPayload); verifyErr != nil {
			return "", verifyErr
		}
	default:
		return "", fmt.Errorf("controlplane: get router keys ConfigMap %s/%s: %w", ns, name, err)
	}

	if p.RouterDeployment != "" {
		deployKey := types.NamespacedName{Namespace: ns, Name: p.RouterDeployment}
		var deploy appsv1.Deployment
		if err := p.Client.Get(ctx, deployKey, &deploy); err != nil {
			return "", fmt.Errorf("controlplane: get router deployment %s/%s: %w", ns, p.RouterDeployment, err)
		}
		if deploy.Spec.Template.Annotations[RouterKeysConfigMapAnnotation] != name {
			patch := client.MergeFrom(deploy.DeepCopy())
			if deploy.Spec.Template.Annotations == nil {
				deploy.Spec.Template.Annotations = make(map[string]string, 1)
			}
			deploy.Spec.Template.Annotations[RouterKeysConfigMapAnnotation] = name
			if err := p.Client.Patch(ctx, &deploy, patch); err != nil {
				return "", fmt.Errorf("controlplane: patch router deployment %s/%s: %w", ns, p.RouterDeployment, err)
			}
		}
	}

	return name, nil
}

func verifyManagedKeyRingConfigMap(cm *corev1.ConfigMap, wantPayload string) error {
	if !cm.DeletionTimestamp.IsZero() {
		return fmt.Errorf("%w: ConfigMap %s/%s is terminating",
			ErrKeyRingConfigMapConflict, cm.Namespace, cm.Name)
	}
	if cm.Labels == nil || cm.Labels[ManagedByLabel] != RouterKeysManagedByValue {
		return fmt.Errorf("%w: ConfigMap %s/%s missing label %s=%s",
			ErrKeyRingConfigMapConflict, cm.Namespace, cm.Name, ManagedByLabel, RouterKeysManagedByValue)
	}
	if v, ok := cm.Labels[RouterKeysLabel]; ok && v != "true" {
		return fmt.Errorf("%w: ConfigMap %s/%s has unexpected label %s=%q",
			ErrKeyRingConfigMapConflict, cm.Namespace, cm.Name, RouterKeysLabel, v)
	}
	if _, hasBin := cm.BinaryData[DefaultRouterKeysDataKey]; hasBin {
		return fmt.Errorf("%w: ConfigMap %s/%s has unexpected binaryData[%q]",
			ErrKeyRingConfigMapConflict, cm.Namespace, cm.Name, DefaultRouterKeysDataKey)
	}
	got, ok := cm.Data[DefaultRouterKeysDataKey]
	if !ok || got != wantPayload {
		return fmt.Errorf("%w: ConfigMap %s/%s data[%q] does not match expected key set",
			ErrKeyRingConfigMapConflict, cm.Namespace, cm.Name, DefaultRouterKeysDataKey)
	}
	return nil
}

// NeedsRotation reports whether a signing key created at createdAt has reached or exceeded maxAge
// (defaulting to DefaultKeyRotationAge when maxAge <= 0).
func (p *KeyRingPublisher) NeedsRotation(createdAt time.Time, maxAge time.Duration) bool {
	if maxAge <= 0 {
		maxAge = DefaultKeyRotationAge
	}
	now := time.Now()
	if p != nil && p.Now != nil {
		now = p.Now()
	}
	return now.Sub(createdAt) >= maxAge
}
