package controller

import (
	"context"
	"errors"
	"fmt"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	// PresetsReadyCondition reports whether the Kennel's presets ConfigMap is reconciled.
	PresetsReadyCondition = "PresetsReady"
)

var errPresetsOwnership = errors.New("presets ConfigMap is not controlled by this Kennel")

// PresetsStore resolves preset IDs into ConfigMap data keys (e.g., from a read-only Postgres store).
type PresetsStore interface {
	Resolve(ctx context.Context, ids []string) (map[string]string, error)
}

func presetsConfigMapName(kennelName string) string {
	return kennelName + "-presets"
}

func (r *KennelReconciler) ensurePresets(ctx context.Context, kennel *agentfarmv1alpha1.Kennel) (credentialsOutcome, error) {
	if len(kennel.Spec.Presets) == 0 {
		kennel.Status.PresetsConfigMapRef = nil
		meta.RemoveStatusCondition(&kennel.Status.Conditions, PresetsReadyCondition)
		return credentialsOutcome{ready: true}, r.deletePresetsConfigMap(ctx, kennel)
	}
	if r.Presets == nil {
		kennel.Status.PresetsConfigMapRef = nil
		return credentialsOutcome{
			ready:   false,
			reason:  "PresetsNotConfigured",
			message: "Presets store is not configured on the operator",
		}, nil
	}

	data, err := r.Presets.Resolve(ctx, kennel.Spec.Presets)
	if err != nil {
		kennel.Status.PresetsConfigMapRef = nil
		return credentialsOutcome{}, fmt.Errorf("resolve presets: %w", err)
	}

	cmName := presetsConfigMapName(kennel.Name)
	key := client.ObjectKey{Namespace: kennel.Namespace, Name: cmName}
	cm := &corev1.ConfigMap{}
	err = r.Get(ctx, key, cm)
	create := apierrors.IsNotFound(err)
	if err != nil && !create {
		return credentialsOutcome{}, fmt.Errorf("get presets ConfigMap %s: %w", key, err)
	}
	if !create && !controlledBy(cm, kennel, "Kennel") {
		kennel.Status.PresetsConfigMapRef = nil
		return credentialsOutcome{}, fmt.Errorf("%s: %w", key, errPresetsOwnership)
	}
	if !create && !cm.DeletionTimestamp.IsZero() {
		return credentialsOutcome{
			ready:   false,
			reason:  "PresetsConfigMapTerminating",
			message: "The presets ConfigMap is being deleted",
			requeue: true,
		}, nil
	}

	before := cm.DeepCopy()
	if create {
		cm = &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: kennel.Namespace,
				Name:      cmName,
			},
		}
	}
	if err := controllerutil.SetControllerReference(kennel, cm, r.Scheme(), controllerutil.WithBlockOwnerDeletion(false)); err != nil {
		return credentialsOutcome{}, fmt.Errorf("set presets ConfigMap owner reference: %w", err)
	}
	if cm.Labels == nil {
		cm.Labels = map[string]string{}
	}
	cm.Labels[managedByLabel] = "kennel-operator"
	if kennel.Spec.RequestID != "" {
		if cm.Annotations == nil {
			cm.Annotations = map[string]string{}
		}
		cm.Annotations[RequestIDAnnotation] = kennel.Spec.RequestID
	} else if cm.Annotations != nil {
		delete(cm.Annotations, RequestIDAnnotation)
	}
	cm.Data = data

	if create {
		if err := r.Create(ctx, cm); err != nil {
			return credentialsOutcome{}, fmt.Errorf("create presets ConfigMap %s: %w", key, err)
		}
	} else if !apiequality.Semantic.DeepEqual(before, cm) {
		if err := r.Patch(ctx, cm, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return credentialsOutcome{}, fmt.Errorf("patch presets ConfigMap %s: %w", key, err)
		}
	}

	kennel.Status.PresetsConfigMapRef = &corev1.LocalObjectReference{Name: cmName}
	return credentialsOutcome{
		ready:   true,
		reason:  "PresetsProvisioned",
		message: "Presets ConfigMap is provisioned",
	}, nil
}

func (r *KennelReconciler) deletePresetsConfigMap(ctx context.Context, kennel *agentfarmv1alpha1.Kennel) error {
	cm := &corev1.ConfigMap{}
	key := client.ObjectKey{Namespace: kennel.Namespace, Name: presetsConfigMapName(kennel.Name)}
	if err := r.Get(ctx, key, cm); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !controlledBy(cm, kennel, "Kennel") || !cm.DeletionTimestamp.IsZero() {
		return nil
	}
	uid, rv := cm.UID, cm.ResourceVersion
	return client.IgnoreNotFound(r.Delete(ctx, cm, client.Preconditions{UID: &uid, ResourceVersion: &rv}))
}
