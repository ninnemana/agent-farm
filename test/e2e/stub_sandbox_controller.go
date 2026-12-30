//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlcontroller "sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	stubSandboxManagedByLabel = "agentfarm.dev/stub-sandbox"
	stubSandboxRequeueDelay   = 250 * time.Millisecond
)

// StubSandboxReconciler simulates the upstream agent-sandbox controller for E2E tests.
// It reconciles sandboxv1beta1.Sandbox objects by managing an owned stub Pod (<sandbox>-0)
// and updating Sandbox.Status.ServiceFQDN and Ready/Suspended status conditions.
type StubSandboxReconciler struct {
	client.Client
}

func stubPodName(sandboxName string) string {
	return sandboxName + "-0"
}

func stubServiceFQDN(namespace, sandboxName string) string {
	return fmt.Sprintf("%s.%s.svc.cluster.local", sandboxName, namespace)
}

func (r *StubSandboxReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	sb := &sandboxv1beta1.Sandbox{}
	if err := r.Get(ctx, req.NamespacedName, sb); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !sb.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}

	before := sb.Status.DeepCopy()
	var (
		res ctrl.Result
		err error
	)
	if sb.Spec.OperatingMode == sandboxv1beta1.SandboxOperatingModeSuspended {
		res, err = r.reconcileSuspended(ctx, sb)
	} else {
		res, err = r.reconcileRunning(ctx, sb)
	}
	if err != nil {
		return ctrl.Result{}, err
	}

	if !apiequality.Semantic.DeepEqual(*before, sb.Status) {
		if err := r.Status().Update(ctx, sb); err != nil {
			return ctrl.Result{}, err
		}
	}
	return res, nil
}

func (r *StubSandboxReconciler) reconcileSuspended(ctx context.Context, sb *sandboxv1beta1.Sandbox) (ctrl.Result, error) {
	podKey := client.ObjectKey{Namespace: sb.Namespace, Name: stubPodName(sb.Name)}
	pod := &corev1.Pod{}
	err := r.Get(ctx, podKey, pod)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("get stub pod %s: %w", podKey, err)
	}
	if err == nil {
		if !metav1.IsControlledBy(pod, sb) {
			return ctrl.Result{}, fmt.Errorf("stub pod %s is not controlled by Sandbox %s/%s", podKey, sb.Namespace, sb.Name)
		}
		if pod.DeletionTimestamp.IsZero() {
			if err := r.Delete(ctx, pod, client.GracePeriodSeconds(0)); err != nil && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("delete stub pod %s: %w", podKey, err)
			}
		}
		// Check whether the API server kept the pod in Terminating state (e.g., on a real cluster with a kubelet).
		check := &corev1.Pod{}
		if getErr := r.Get(ctx, podKey, check); getErr == nil {
			meta.SetStatusCondition(&sb.Status.Conditions, metav1.Condition{
				Type:               sandboxv1beta1.SandboxConditionReady.String(),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: sb.Generation,
				Reason:             "Suspended",
				Message:            "Stub sandbox pod is terminating for suspension",
			})
			meta.SetStatusCondition(&sb.Status.Conditions, metav1.Condition{
				Type:               sandboxv1beta1.SandboxConditionSuspended.String(),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: sb.Generation,
				Reason:             sandboxv1beta1.SandboxReasonSuspendedPodTerminating,
				Message:            "Waiting for stub sandbox pod to terminate",
			})
			return ctrl.Result{RequeueAfter: stubSandboxRequeueDelay}, nil
		} else if !apierrors.IsNotFound(getErr) {
			return ctrl.Result{}, fmt.Errorf("confirm stub pod deletion %s: %w", podKey, getErr)
		}
	}

	meta.SetStatusCondition(&sb.Status.Conditions, metav1.Condition{
		Type:               sandboxv1beta1.SandboxConditionReady.String(),
		Status:             metav1.ConditionFalse,
		ObservedGeneration: sb.Generation,
		Reason:             "Suspended",
		Message:            "Sandbox is suspended",
	})
	meta.SetStatusCondition(&sb.Status.Conditions, metav1.Condition{
		Type:               sandboxv1beta1.SandboxConditionSuspended.String(),
		Status:             metav1.ConditionTrue,
		ObservedGeneration: sb.Generation,
		Reason:             sandboxv1beta1.SandboxReasonSuspendedPodTerminated,
		Message:            "Stub sandbox pod removed",
	})
	return ctrl.Result{}, nil
}

func (r *StubSandboxReconciler) reconcileRunning(ctx context.Context, sb *sandboxv1beta1.Sandbox) (ctrl.Result, error) {
	podKey := client.ObjectKey{Namespace: sb.Namespace, Name: stubPodName(sb.Name)}
	pod := &corev1.Pod{}
	err := r.Get(ctx, podKey, pod)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, fmt.Errorf("get stub pod %s: %w", podKey, err)
	}

	if apierrors.IsNotFound(err) {
		desired := buildStubPod(sb)
		if err := controllerutil.SetControllerReference(sb, desired, r.Scheme()); err != nil {
			return ctrl.Result{}, fmt.Errorf("set stub pod owner reference: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create stub pod %s: %w", podKey, err)
		}
	} else {
		if !metav1.IsControlledBy(pod, sb) {
			return ctrl.Result{}, fmt.Errorf("stub pod %s is not controlled by Sandbox %s/%s", podKey, sb.Namespace, sb.Name)
		}
		if !pod.DeletionTimestamp.IsZero() {
			meta.SetStatusCondition(&sb.Status.Conditions, metav1.Condition{
				Type:               sandboxv1beta1.SandboxConditionReady.String(),
				Status:             metav1.ConditionFalse,
				ObservedGeneration: sb.Generation,
				Reason:             sandboxv1beta1.SandboxReasonPodTerminating,
				Message:            "Waiting for terminating stub pod to finish before recreating",
			})
			return ctrl.Result{RequeueAfter: stubSandboxRequeueDelay}, nil
		}
	}

	sb.Status.ServiceFQDN = stubServiceFQDN(sb.Namespace, sb.Name)
	meta.SetStatusCondition(&sb.Status.Conditions, metav1.Condition{
		Type:               sandboxv1beta1.SandboxConditionReady.String(),
		Status:             metav1.ConditionTrue,
		ObservedGeneration: sb.Generation,
		Reason:             sandboxv1beta1.SandboxReasonDependenciesReady,
		Message:            "Stub sandbox pod is ready",
	})
	meta.SetStatusCondition(&sb.Status.Conditions, metav1.Condition{
		Type:               sandboxv1beta1.SandboxConditionSuspended.String(),
		Status:             metav1.ConditionFalse,
		ObservedGeneration: sb.Generation,
		Reason:             sandboxv1beta1.SandboxReasonNotSuspended,
		Message:            "Sandbox is running",
	})
	return ctrl.Result{}, nil
}

func buildStubPod(sb *sandboxv1beta1.Sandbox) *corev1.Pod {
	labels := make(map[string]string, len(sb.Spec.PodTemplate.ObjectMeta.Labels)+1)
	for k, v := range sb.Spec.PodTemplate.ObjectMeta.Labels {
		labels[k] = v
	}
	labels[stubSandboxManagedByLabel] = "true"

	var annotations map[string]string
	if len(sb.Spec.PodTemplate.ObjectMeta.Annotations) > 0 {
		annotations = make(map[string]string, len(sb.Spec.PodTemplate.ObjectMeta.Annotations))
		for k, v := range sb.Spec.PodTemplate.ObjectMeta.Annotations {
			annotations[k] = v
		}
	}

	podSpec := *sb.Spec.PodTemplate.Spec.DeepCopy()
	if len(podSpec.Containers) == 0 {
		allowPrivilegeEscalation := false
		readOnlyRootFS := true
		runAsNonRoot := true
		runAsUser := int64(65532)
		podSpec.Containers = []corev1.Container{{
			Name:  "agent",
			Image: "registry.k8s.io/pause:3.10",
			SecurityContext: &corev1.SecurityContext{
				AllowPrivilegeEscalation: &allowPrivilegeEscalation,
				ReadOnlyRootFilesystem:   &readOnlyRootFS,
				RunAsNonRoot:             &runAsNonRoot,
				RunAsUser:                &runAsUser,
				Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
			},
		}}
	}

	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   sb.Namespace,
			Name:        stubPodName(sb.Name),
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: podSpec,
	}
}

func (r *StubSandboxReconciler) SetupWithManager(mgr ctrl.Manager) error {
	skipNameValidation := true
	return ctrl.NewControllerManagedBy(mgr).
		Named("stub-sandbox").
		WithOptions(ctrlcontroller.Options{SkipNameValidation: &skipNameValidation}).
		For(&sandboxv1beta1.Sandbox{}).
		Owns(&corev1.Pod{}).
		Complete(r)
}
