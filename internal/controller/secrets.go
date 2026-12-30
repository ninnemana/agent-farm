package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	// DefaultSecretStoreName is the per-user SecretStore and UserCredentials Secret name.
	DefaultSecretStoreName = "user-credentials"

	// SecretStoreReadyCondition reports whether the per-user SecretStore is reconciled.
	SecretStoreReadyCondition = "SecretStoreReady"

	// CredentialsSyncedCondition reports whether the Kennel's ExternalSecret is SecretSynced.
	CredentialsSyncedCondition = "CredentialsSynced"

	// SecretKeyProjectID is the GCP project ID key inside the UserCredentials Secret.
	SecretKeyProjectID = "projectID"

	// SecretKeyCredentials is the GCP service account credentials key inside the UserCredentials Secret.
	SecretKeyCredentials = "secret-access-credentials"

	// MCPServersAnnotation records the requested MCP server names on the ExternalSecret.
	MCPServersAnnotation = "agentfarm.dev/mcp-servers"

	// RequestIDAnnotation propagates Kennel.spec.requestID to managed objects.
	RequestIDAnnotation = "agentfarm.dev/request-id"
)

var (
	secretStoreGVK    = schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "SecretStore"}
	externalSecretGVK = schema.GroupVersionKind{Group: "external-secrets.io", Version: "v1", Kind: "ExternalSecret"}

	errCredentialsOwnership     = errors.New("credentials resource is not controlled by this Kennel")
	errInvalidCredentialsSource = errors.New("credentials backendPath and non-default secretRef cannot be set on Kennel")
)

type credentialsOutcome struct {
	ready   bool
	reason  string
	message string
	requeue bool
}

// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;create;patch;delete
// +kubebuilder:rbac:groups=external-secrets.io,resources=secretstores,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=external-secrets.io,resources=externalsecrets,verbs=get;list;watch;create;patch;delete

func secretStoreObject(namespace, name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(secretStoreGVK)
	obj.SetNamespace(namespace)
	obj.SetName(name)
	return obj
}

func externalSecretObject(namespace, name string) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(externalSecretGVK)
	obj.SetNamespace(namespace)
	obj.SetName(name)
	return obj
}

func externalSecretNameForKennel(kennelName string) string {
	return kennelName + "-mcp"
}

func credentialsBackendPath(kennel *agentfarmv1alpha1.Kennel, user *agentfarmv1alpha1.User) string {
	hash := strings.TrimPrefix(kennel.Namespace, "u-")
	team := strings.ToLower(strings.TrimSpace(user.Spec.Team))
	if team == "" {
		return fmt.Sprintf("users/%s/mcp", hash)
	}
	return fmt.Sprintf("teams/%s/users/%s/mcp", team, hash)
}

func (r *UserReconciler) ensureSecretStore(ctx context.Context, user *agentfarmv1alpha1.User, namespace string) (credentialsOutcome, error) {
	creds := &corev1.Secret{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: DefaultSecretStoreName}, creds); err != nil {
		if apierrors.IsNotFound(err) {
			return credentialsOutcome{
				ready:   false,
				reason:  "CredentialsSecretNotFound",
				message: "Waiting for the UserCredentials Secret to be created",
				requeue: true,
			}, nil
		}
		return credentialsOutcome{}, fmt.Errorf("get UserCredentials secret: %w", err)
	}
	projectID := strings.TrimSpace(string(creds.Data[SecretKeyProjectID]))
	if projectID == "" || len(creds.Data[SecretKeyCredentials]) == 0 {
		return credentialsOutcome{
			ready:   false,
			reason:  "CredentialsSecretInvalid",
			message: "UserCredentials Secret must contain non-empty projectID and secret-access-credentials keys",
			requeue: true,
		}, nil
	}

	store := secretStoreObject(namespace, DefaultSecretStoreName)
	err := r.ensureUserResource(ctx, user, store, func() {
		store.Object["spec"] = map[string]any{
			"provider": map[string]any{
				"gcpsm": map[string]any{
					"projectID": projectID,
					"auth": map[string]any{
						"secretRef": map[string]any{
							"secretAccessCredentialsSecretRef": map[string]any{
								"name": DefaultSecretStoreName,
								"key":  SecretKeyCredentials,
							},
						},
					},
				},
			},
		}
	})
	if err != nil {
		return credentialsOutcome{}, err
	}
	if store.GetDeletionTimestamp() != nil {
		return credentialsOutcome{
			ready:   false,
			reason:  "SecretStoreTerminating",
			message: "The per-user SecretStore is being deleted",
			requeue: true,
		}, nil
	}
	return credentialsOutcome{
		ready:   true,
		reason:  "SecretStoreConfigured",
		message: "The per-user SecretStore is configured",
	}, nil
}

func (r *KennelReconciler) ensureExternalSecret(ctx context.Context, kennel *agentfarmv1alpha1.Kennel, user *agentfarmv1alpha1.User) (credentialsOutcome, error) {
	if kennel.Spec.Credentials == nil {
		kennel.Status.CredentialsSecretRef = nil
		meta.RemoveStatusCondition(&kennel.Status.Conditions, CredentialsSyncedCondition)
		return credentialsOutcome{ready: true}, nil
	}
	if !r.EnableESO {
		kennel.Status.CredentialsSecretRef = nil
		return credentialsOutcome{
			ready:   false,
			reason:  "ExternalSecretsNotConfigured",
			message: "External Secrets integration is not enabled on the operator",
		}, nil
	}

	if kennel.Spec.Credentials.BackendPath != "" ||
		(kennel.Spec.Credentials.SecretRef != "" && kennel.Spec.Credentials.SecretRef != DefaultSecretStoreName) {
		kennel.Status.CredentialsSecretRef = nil
		return credentialsOutcome{}, errInvalidCredentialsSource
	}

	secretRef := DefaultSecretStoreName
	backendPath := credentialsBackendPath(kennel, user)
	esName := externalSecretNameForKennel(kennel.Name)
	es := externalSecretObject(kennel.Namespace, esName)
	key := client.ObjectKeyFromObject(es)

	err := r.Get(ctx, key, es)
	create := apierrors.IsNotFound(err)
	if err != nil && !create {
		return credentialsOutcome{}, fmt.Errorf("get ExternalSecret %s: %w", key, err)
	}
	if !create && !controlledBy(es, kennel, "Kennel") {
		kennel.Status.CredentialsSecretRef = nil
		return credentialsOutcome{}, fmt.Errorf("%s: %w", key, errCredentialsOwnership)
	}
	if !create && es.GetDeletionTimestamp() != nil {
		kennel.Status.CredentialsSecretRef = nil
		return credentialsOutcome{
			ready:   false,
			reason:  "ExternalSecretTerminating",
			message: "The credentials ExternalSecret is being deleted",
			requeue: true,
		}, nil
	}

	before := es.DeepCopy()
	if err := controllerutil.SetControllerReference(kennel, es, r.Scheme(), controllerutil.WithBlockOwnerDeletion(false)); err != nil {
		return credentialsOutcome{}, fmt.Errorf("set ExternalSecret owner reference: %w", err)
	}
	labels := es.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[managedByLabel] = "kennel-operator"
	es.SetLabels(labels)

	annotations := es.GetAnnotations()
	if annotations == nil {
		annotations = map[string]string{}
	}
	annotations[MCPServersAnnotation] = strings.Join(kennel.Spec.Credentials.MCPServerNames, ",")
	if kennel.Spec.RequestID != "" {
		annotations[RequestIDAnnotation] = kennel.Spec.RequestID
	} else {
		delete(annotations, RequestIDAnnotation)
	}
	es.SetAnnotations(annotations)

	es.Object["spec"] = map[string]any{
		"refreshInterval": "1h",
		"secretStoreRef": map[string]any{
			"kind": "SecretStore",
			"name": secretRef,
		},
		"target": map[string]any{
			"name":           esName,
			"creationPolicy": "Owner",
		},
		"dataFrom": []any{
			map[string]any{
				"extract": map[string]any{
					"key": backendPath,
				},
			},
		},
	}

	if create {
		if err := r.Create(ctx, es); err != nil {
			return credentialsOutcome{}, fmt.Errorf("create ExternalSecret %s: %w", key, err)
		}
		kennel.Status.CredentialsSecretRef = nil
		return credentialsOutcome{
			ready:   false,
			reason:  "WaitingForSync",
			message: "Waiting for External Secrets to sync credentials",
			requeue: true,
		}, nil
	}
	if !apiequality.Semantic.DeepEqual(before, es) {
		if err := r.Patch(ctx, es, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return credentialsOutcome{}, fmt.Errorf("patch ExternalSecret %s: %w", key, err)
		}
		kennel.Status.CredentialsSecretRef = nil
		return credentialsOutcome{
			ready:   false,
			reason:  "WaitingForSync",
			message: "Credentials ExternalSecret updated; waiting for sync",
			requeue: true,
		}, nil
	}

	if externalSecretSynced(es) {
		kennel.Status.CredentialsSecretRef = &corev1.LocalObjectReference{Name: esName}
		return credentialsOutcome{
			ready:   true,
			reason:  "SecretSynced",
			message: "Credentials ExternalSecret is synced",
		}, nil
	}
	kennel.Status.CredentialsSecretRef = nil
	return credentialsOutcome{
		ready:   false,
		reason:  "WaitingForSync",
		message: "Waiting for External Secrets to report SecretSynced",
		requeue: true,
	}, nil
}

func (r *KennelReconciler) deleteExternalSecret(ctx context.Context, kennel *agentfarmv1alpha1.Kennel) error {
	if !r.EnableESO {
		return nil
	}
	es := externalSecretObject(kennel.Namespace, externalSecretNameForKennel(kennel.Name))
	if err := r.Get(ctx, client.ObjectKeyFromObject(es), es); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return fmt.Errorf("get ExternalSecret for cleanup: %w", err)
	}
	if !controlledBy(es, kennel, "Kennel") || es.GetDeletionTimestamp() != nil {
		return nil
	}
	uid, rv := es.GetUID(), es.GetResourceVersion()
	if err := r.Delete(ctx, es, client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete ExternalSecret: %w", err)
	}
	return nil
}

func externalSecretSynced(es *unstructured.Unstructured) bool {
	conds, _, _ := unstructured.NestedSlice(es.Object, "status", "conditions")
	for _, c := range conds {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if m["type"] == "Ready" && m["status"] == "True" && m["reason"] == "SecretSynced" {
			return true
		}
	}
	return false
}
