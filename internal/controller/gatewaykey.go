package controller

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	// LLMNamespace holds gateway-key hash ConfigMaps consumed by agentgateway.
	LLMNamespace = "llm"

	// GatewayKeyReadyCondition reports whether the Kennel's gateway key Secret and llm ConfigMap are ready.
	GatewayKeyReadyCondition = "GatewayKeyReady"

	// GatewayKeyLabel marks ConfigMaps in the llm namespace watched by agentgateway.
	GatewayKeyLabel = "agentfarm.dev/gateway-key"

	// GatewayKeySecretField is the Secret data key containing the raw agw_sk_ key.
	GatewayKeySecretField = "key"

	// GatewayKeyPrefix matches the agentgateway API key format.
	GatewayKeyPrefix = "agw_sk_"

	// KennelFinalizer cleans up cross-namespace llm ConfigMaps and owned credential resources.
	KennelFinalizer = "control-plane.agentfarm.dev/kennel-cleanup"

	// ForceAnnotation bypasses cleanup on deletion and logs skipped resources (admin-only).
	ForceAnnotation = "agentfarm.dev/force"

	ownerAnnotation         = "agentfarm.dev/owner"
	teamAnnotation          = "agentfarm.dev/team"
	kennelNamespaceLabel    = "agentfarm.dev/kennel-namespace"
	kennelNameLabel         = "agentfarm.dev/kennel-name"
	kennelUIDLabel          = "agentfarm.dev/kennel-uid"
	defaultGatewayKeyModels = "*"
	defaultGatewayKeyKind   = "sandbox"
	gatewayKeyEntropyBytes  = 32
)

var errGatewayKeyOwnership = errors.New("gateway key resource is not owned by this Kennel")

// +kubebuilder:rbac:groups="",resources=configmaps,verbs=get;create;patch;delete

func (r *KennelReconciler) llmNamespace() string {
	if r.LLMNamespace != "" {
		return r.LLMNamespace
	}
	return LLMNamespace
}

func gatewayKeySecretName(kennelName string) string {
	return kennelName + "-gateway-key"
}

func gatewayKeyConfigMapName(namespace, kennelName string) string {
	hash := strings.TrimPrefix(namespace, "u-")
	return fmt.Sprintf("%s-%s-gateway-key", hash, kennelName)
}

func (r *KennelReconciler) generateGatewayKey() (string, error) {
	reader := r.rand
	if reader == nil {
		reader = rand.Reader
	}
	buf := make([]byte, gatewayKeyEntropyBytes)
	if _, err := io.ReadFull(reader, buf); err != nil {
		return "", fmt.Errorf("generate gateway key entropy: %w", err)
	}
	return GatewayKeyPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

func hashGatewayKey(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (r *KennelReconciler) ensureGatewayKey(ctx context.Context, kennel *agentfarmv1alpha1.Kennel, user *agentfarmv1alpha1.User) (credentialsOutcome, error) {
	secretName := gatewayKeySecretName(kennel.Name)
	cmName := gatewayKeyConfigMapName(kennel.Namespace, kennel.Name)
	if len(validation.IsDNS1123Subdomain(cmName)) != 0 {
		return credentialsOutcome{
			ready:   false,
			reason:  "InvalidGatewayKeyName",
			message: "Derived gateway-key ConfigMap name exceeds DNS subdomain limits",
		}, nil
	}

	llmNSName := r.llmNamespace()
	llmNS := &corev1.Namespace{}
	if err := r.Get(ctx, client.ObjectKey{Name: llmNSName}, llmNS); err != nil {
		if apierrors.IsNotFound(err) {
			kennel.Status.GatewayKeySecretRef = nil
			kennel.Status.GatewayKeyConfigMapRef = nil
			return credentialsOutcome{
				ready:   false,
				reason:  "LLMNamespaceNotFound",
				message: fmt.Sprintf("Namespace %q does not exist", llmNSName),
				requeue: true,
			}, nil
		}
		return credentialsOutcome{}, fmt.Errorf("get llm namespace %q: %w", llmNSName, err)
	}

	owner := kennel.Spec.Owner
	team := strings.ToLower(strings.TrimSpace(user.Spec.Team))

	// Step 1: Ensure the Secret exists first so any hash published to llm has a backing key.
	rawKey, err := r.ensureGatewayKeySecret(ctx, kennel, secretName, owner, team)
	if err != nil {
		if errors.Is(err, errGatewayKeyOwnership) {
			kennel.Status.GatewayKeySecretRef = nil
			kennel.Status.GatewayKeyConfigMapRef = nil
		}
		return credentialsOutcome{}, err
	}
	if rawKey == "" {
		return credentialsOutcome{
			ready:   false,
			reason:  "GatewayKeySecretTerminating",
			message: "The gateway-key Secret is being deleted",
			requeue: true,
		}, nil
	}

	// Step 2: Publish hash and metadata (never the raw key) to the llm ConfigMap.
	cmKey := client.ObjectKey{Namespace: llmNSName, Name: cmName}
	cm := &corev1.ConfigMap{}
	err = r.Get(ctx, cmKey, cm)
	create := apierrors.IsNotFound(err)
	if err != nil && !create {
		return credentialsOutcome{}, fmt.Errorf("get gateway-key ConfigMap %s: %w", cmKey, err)
	}
	if !create && (kennel.UID == "" || cm.Labels[kennelUIDLabel] != string(kennel.UID)) {
		kennel.Status.GatewayKeySecretRef = &corev1.LocalObjectReference{Name: secretName}
		kennel.Status.GatewayKeyConfigMapRef = nil
		return credentialsOutcome{}, fmt.Errorf("%s: %w", cmKey, errGatewayKeyOwnership)
	}
	if !create && !cm.DeletionTimestamp.IsZero() {
		return credentialsOutcome{
			ready:   false,
			reason:  "GatewayKeyConfigMapTerminating",
			message: "The llm gateway-key ConfigMap is being deleted",
			requeue: true,
		}, nil
	}

	before := cm.DeepCopy()
	if create {
		cm = &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: llmNSName,
				Name:      cmName,
			},
		}
	}
	if cm.Labels == nil {
		cm.Labels = map[string]string{}
	}
	cm.Labels[GatewayKeyLabel] = "true"
	cm.Labels[managedByLabel] = "kennel-operator"
	cm.Labels[kennelNamespaceLabel] = kennel.Namespace
	cm.Labels[kennelNameLabel] = kennel.Name
	cm.Labels[kennelUIDLabel] = string(kennel.UID)

	if kennel.Spec.RequestID != "" {
		if cm.Annotations == nil {
			cm.Annotations = map[string]string{}
		}
		cm.Annotations[RequestIDAnnotation] = kennel.Spec.RequestID
	} else if cm.Annotations != nil {
		delete(cm.Annotations, RequestIDAnnotation)
	}

	cm.Data = map[string]string{
		"keyHash": hashGatewayKey(rawKey),
		"owner":   owner,
		"team":    team,
		"models":  defaultGatewayKeyModels,
		"profile": kennel.Spec.Profile,
		"sandbox": kennel.Name,
		"kind":    defaultGatewayKeyKind,
	}

	if create {
		if err := r.Create(ctx, cm); err != nil {
			return credentialsOutcome{}, fmt.Errorf("create gateway-key ConfigMap %s: %w", cmKey, err)
		}
	} else if !apiequality.Semantic.DeepEqual(before, cm) {
		if err := r.Patch(ctx, cm, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return credentialsOutcome{}, fmt.Errorf("patch gateway-key ConfigMap %s: %w", cmKey, err)
		}
	}

	kennel.Status.GatewayKeySecretRef = &corev1.LocalObjectReference{Name: secretName}
	kennel.Status.GatewayKeyConfigMapRef = &corev1.LocalObjectReference{Name: cmName}
	return credentialsOutcome{
		ready:   true,
		reason:  "GatewayKeyProvisioned",
		message: "Gateway key Secret and llm hash ConfigMap are provisioned",
	}, nil
}

func (r *KennelReconciler) ensureGatewayKeySecret(ctx context.Context, kennel *agentfarmv1alpha1.Kennel, secretName, owner, team string) (string, error) {
	key := client.ObjectKey{Namespace: kennel.Namespace, Name: secretName}
	secret := &corev1.Secret{}
	err := r.Get(ctx, key, secret)
	create := apierrors.IsNotFound(err)
	if err != nil && !create {
		return "", fmt.Errorf("get gateway-key Secret %s: %w", key, err)
	}
	if !create && !controlledBy(secret, kennel, "Kennel") {
		return "", fmt.Errorf("%s: %w", key, errGatewayKeyOwnership)
	}
	if !create && !secret.DeletionTimestamp.IsZero() {
		return "", nil
	}

	// Reuse the existing key unless it is missing or owner/team changed.
	if !create {
		existing := string(secret.Data[GatewayKeySecretField])
		if existing != "" &&
			secret.Annotations[ownerAnnotation] == owner &&
			secret.Annotations[teamAnnotation] == team {
			return existing, nil
		}
	}

	rawKey, err := r.generateGatewayKey()
	if err != nil {
		return "", err
	}

	before := secret.DeepCopy()
	if create {
		secret = &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: kennel.Namespace,
				Name:      secretName,
			},
			Type: corev1.SecretTypeOpaque,
		}
	}
	if err := controllerutil.SetControllerReference(kennel, secret, r.Scheme(), controllerutil.WithBlockOwnerDeletion(false)); err != nil {
		return "", fmt.Errorf("set gateway-key Secret owner reference: %w", err)
	}
	if secret.Labels == nil {
		secret.Labels = map[string]string{}
	}
	secret.Labels[managedByLabel] = "kennel-operator"
	if secret.Annotations == nil {
		secret.Annotations = map[string]string{}
	}
	secret.Annotations[ownerAnnotation] = owner
	secret.Annotations[teamAnnotation] = team
	if kennel.Spec.RequestID != "" {
		secret.Annotations[RequestIDAnnotation] = kennel.Spec.RequestID
	} else {
		delete(secret.Annotations, RequestIDAnnotation)
	}
	secret.Data = map[string][]byte{
		GatewayKeySecretField: []byte(rawKey),
	}

	if create {
		if err := r.Create(ctx, secret); err != nil {
			return "", fmt.Errorf("create gateway-key Secret %s: %w", key, err)
		}
		incGatewayKeyCreated()
		return rawKey, nil
	}
	if err := r.Patch(ctx, secret, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return "", fmt.Errorf("patch gateway-key Secret %s: %w", key, err)
	}
	incGatewayKeyCreated()
	return rawKey, nil
}

func (r *KennelReconciler) deleteGatewayKey(ctx context.Context, kennel *agentfarmv1alpha1.Kennel) error {
	// Delete the llm hash ConfigMap first so the key stops authenticating immediately.
	llmNSName := r.llmNamespace()
	cmName := gatewayKeyConfigMapName(kennel.Namespace, kennel.Name)
	cm := &corev1.ConfigMap{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: llmNSName, Name: cmName}, cm); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get gateway-key ConfigMap for cleanup: %w", err)
		}
	} else if kennel.UID != "" && cm.Labels[kennelUIDLabel] == string(kennel.UID) && cm.DeletionTimestamp.IsZero() {
		uid, rv := cm.UID, cm.ResourceVersion
		if err := r.Delete(ctx, cm, client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete gateway-key ConfigMap: %w", err)
		}
	}

	secretName := gatewayKeySecretName(kennel.Name)
	secret := &corev1.Secret{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: kennel.Namespace, Name: secretName}, secret); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get gateway-key Secret for cleanup: %w", err)
		}
		return nil
	}
	if !controlledBy(secret, kennel, "Kennel") || !secret.DeletionTimestamp.IsZero() {
		return nil
	}
	uid, rv := secret.UID, secret.ResourceVersion
	if err := r.Delete(ctx, secret, client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete gateway-key Secret: %w", err)
	}
	return nil
}
