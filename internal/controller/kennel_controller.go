package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
)

const (
	TemplateNamespace = "templates"
	profileIndex      = "spec.profile"
	pendingRetry      = 30 * time.Second
	defaultKennelTTL  = 14 * 24 * time.Hour
	finalizerTimeout  = 5 * time.Minute
)

// KennelReconciler resolves profiles, tracks expiry, manages credentials and gateway keys, and reconciles owned Sandboxes.
type KennelReconciler struct {
	client.Client
	EnableESO               bool
	EnableProvisioning      bool
	EnableCiliumEgressLabel bool
	LLMNamespace            string
	Presets                 PresetsStore
	PendingRetry            time.Duration
	recorder                recorder.EventRecorder
	now                     func() time.Time
	rand                    io.Reader
}

func (r *KennelReconciler) retryDelay() time.Duration {
	if r.PendingRetry > 0 {
		return r.PendingRetry
	}
	return pendingRetry
}

// +kubebuilder:rbac:groups=control-plane.agentfarm.dev,resources=kennels,verbs=get;list;watch;patch;update;delete
// +kubebuilder:rbac:groups=control-plane.agentfarm.dev,resources=kennels/status,verbs=update
// +kubebuilder:rbac:groups=extensions.agents.x-k8s.io,resources=sandboxtemplates,verbs=get;list;watch
// +kubebuilder:rbac:groups=agents.x-k8s.io,resources=sandboxes,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch;update

func (r *KennelReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, deleted, err := r.reconcile(ctx, req)
	recordKennelReconcile(classifyReconcileResult(res, deleted, err))
	return res, err
}

func (r *KennelReconciler) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, bool, error) {
	kennel := &agentfarmv1alpha1.Kennel{}
	if err := r.Get(ctx, req.NamespacedName, kennel); err != nil {
		if apierrors.IsNotFound(err) {
			clearKennelPhase(req.NamespacedName)
			return ctrl.Result{}, true, nil
		}
		return ctrl.Result{}, false, err
	}
	if !kennel.DeletionTimestamp.IsZero() {
		return r.reconcileDelete(ctx, kennel)
	}

	before := kennel.Status.DeepCopy()
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	observeCredsSync := func() {
		if kennel.Spec.Credentials == nil || kennel.CreationTimestamp.IsZero() {
			return
		}
		if meta.IsStatusConditionTrue(before.Conditions, CredentialsSyncedCondition) {
			return
		}
		if !meta.IsStatusConditionTrue(kennel.Status.Conditions, CredentialsSyncedCondition) {
			return
		}
		observeExternalSecretSync(kennel.UID, now.Sub(kennel.CreationTimestamp.Time))
	}
	finish := func(phase agentfarmv1alpha1.KennelPhase, reason, message string, after time.Duration) (ctrl.Result, error) {
		kennel.Status.Phase = phase
		if kennel.Status.SandboxRef == nil {
			meta.RemoveStatusCondition(&kennel.Status.Conditions, "SandboxReady")
		}
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
			Reason: reason, Message: message,
		})
		if !apiequality.Semantic.DeepEqual(*before, kennel.Status) {
			if err := r.Status().Update(ctx, kennel); err != nil {
				return ctrl.Result{}, err
			}
		}
		recordKennelPhase(client.ObjectKeyFromObject(kennel), kennel.Status.Phase)
		observeCredsSync()
		return ctrl.Result{RequeueAfter: after}, nil
	}

	kennel.Status.SandboxRef = nil
	if kennel.Spec.Owner == "" || kennel.Namespace != identity.NamespaceForSubject(kennel.Spec.Owner) {
		res, err := finish(agentfarmv1alpha1.KennelPhaseFailed, "OwnerMismatch", "Kennel owner does not match the namespace", 0)
		return res, false, err
	}
	user := &agentfarmv1alpha1.User{}
	if err := r.Get(ctx, client.ObjectKey{Name: kennel.Namespace}, user); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, false, err
		}
		res, err := finish(agentfarmv1alpha1.KennelPhasePending, "UserNotFound", "The namespace User has not been registered", pendingRetry)
		return res, false, err
	}
	if user.Spec.Subject != kennel.Spec.Owner {
		res, err := finish(agentfarmv1alpha1.KennelPhaseFailed, "OwnerMismatch", "Kennel owner does not match the namespace User", 0)
		return res, false, err
	}

	expiresAt, next, warning := kennelExpiry(kennel, now)
	if expiresAt != nil && !now.Before(expiresAt.Time) {
		// Reject deletion if the user extended the deadline, opted out, or replaced the object.
		hadFinalizer := controllerutil.ContainsFinalizer(kennel, KennelFinalizer)
		err := r.Delete(ctx, kennel, client.Preconditions{UID: &kennel.UID, ResourceVersion: &kennel.ResourceVersion})
		if err != nil {
			if apierrors.IsNotFound(err) {
				clearKennelPhase(req.NamespacedName)
				clearExternalSecretSync(kennel.UID)
				return ctrl.Result{}, true, nil
			}
			return ctrl.Result{}, false, err
		}
		if !hadFinalizer {
			clearKennelPhase(req.NamespacedName)
			clearExternalSecretSync(kennel.UID)
			return ctrl.Result{}, true, nil
		}
		recordKennelPhase(req.NamespacedName, agentfarmv1alpha1.KennelPhaseDeleting)
		return ctrl.Result{}, false, nil
	}
	if patched, err := r.ensureFinalizer(ctx, kennel); err != nil {
		return ctrl.Result{}, false, err
	} else if patched {
		before = kennel.Status.DeepCopy()
		kennel.Status.SandboxRef = nil
	}

	kennel.Status.ExpiresAt = expiresAt
	if warning == "" {
		meta.RemoveStatusCondition(&kennel.Status.Conditions, "ExpiringSoon")
	} else {
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: "ExpiringSoon", Status: metav1.ConditionTrue, ObservedGeneration: kennel.Generation,
			Reason: warning, Message: "Extend spec.shutdownTime or set spec.deletionPolicy to Retain to prevent expiry",
		})
	}
	previousWarning := meta.FindStatusCondition(before.Conditions, "ExpiringSoon")
	newWarning := warning != "" && (previousWarning == nil || previousWarning.Reason != warning || !expiresAt.Equal(before.ExpiresAt))

	logger := log.FromContext(ctx).WithValues("kennel", kennel.Name, "namespace", kennel.Namespace, "requestID", kennel.Spec.RequestID)
	credOutcome, err := r.ensureExternalSecret(ctx, kennel, user)
	if err != nil {
		reason := "ExternalSecretFailed"
		if errors.Is(err, errCredentialsOwnership) {
			reason = "CredentialsOwnershipConflict"
		} else if errors.Is(err, errInvalidCredentialsSource) {
			reason = "InvalidCredentialsSource"
		}
		logger.Error(err, "ExternalSecret reconciliation failed", "reason", reason)
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: CredentialsSyncedCondition, Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
			Reason: reason, Message: err.Error(),
		})
		res, statusErr := finish(agentfarmv1alpha1.KennelPhaseFailed, reason, err.Error(), 0)
		if errors.Is(err, errInvalidCredentialsSource) {
			// Permanent user spec error: persist Failed status without triggering backoff requeue noise.
			return res, false, statusErr
		}
		return res, false, errors.Join(err, statusErr)
	}
	if kennel.Spec.Credentials != nil {
		status := metav1.ConditionFalse
		if credOutcome.ready {
			status = metav1.ConditionTrue
		}
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: CredentialsSyncedCondition, Status: status, ObservedGeneration: kennel.Generation,
			Reason: credOutcome.reason, Message: credOutcome.message,
		})
	}
	if credOutcome.requeue {
		next = soonestRequeue(next, r.retryDelay())
	}

	keyOutcome, err := r.ensureGatewayKey(ctx, kennel, user)
	if err != nil {
		reason := "GatewayKeyFailed"
		if errors.Is(err, errGatewayKeyOwnership) {
			reason = "GatewayKeyOwnershipConflict"
		}
		logger.Error(err, "GatewayKey reconciliation failed", "reason", reason)
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: GatewayKeyReadyCondition, Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
			Reason: reason, Message: err.Error(),
		})
		res, statusErr := finish(agentfarmv1alpha1.KennelPhaseFailed, reason, err.Error(), 0)
		return res, false, errors.Join(err, statusErr)
	}
	keyStatus := metav1.ConditionFalse
	if keyOutcome.ready {
		keyStatus = metav1.ConditionTrue
	}
	meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
		Type: GatewayKeyReadyCondition, Status: keyStatus, ObservedGeneration: kennel.Generation,
		Reason: keyOutcome.reason, Message: keyOutcome.message,
	})
	if keyOutcome.requeue {
		next = soonestRequeue(next, r.retryDelay())
	}

	presetsOutcome, err := r.ensurePresets(ctx, kennel)
	if err != nil {
		reason := "PresetsFailed"
		if errors.Is(err, errPresetsOwnership) {
			reason = "PresetsOwnershipConflict"
		}
		logger.Error(err, "Presets reconciliation failed", "reason", reason)
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: PresetsReadyCondition, Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
			Reason: reason, Message: err.Error(),
		})
		res, statusErr := finish(agentfarmv1alpha1.KennelPhaseFailed, reason, err.Error(), 0)
		return res, false, errors.Join(err, statusErr)
	}
	if len(kennel.Spec.Presets) > 0 {
		pStatus := metav1.ConditionFalse
		if presetsOutcome.ready {
			pStatus = metav1.ConditionTrue
		}
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: PresetsReadyCondition, Status: pStatus, ObservedGeneration: kennel.Generation,
			Reason: presetsOutcome.reason, Message: presetsOutcome.message,
		})
	}
	if presetsOutcome.requeue {
		next = soonestRequeue(next, r.retryDelay())
	}

	depsReady := keyOutcome.ready && credOutcome.ready && presetsOutcome.ready
	result, err := r.reconcileOrObserveSandbox(ctx, kennel, before, depsReady, finish, observeCredsSync, next)
	if err == nil && newWarning && r.recorder != nil {
		r.recorder.AnnotatedEventf(kennel, nil, map[string]string{RequestIDAnnotation: kennel.Spec.RequestID},
			corev1.EventTypeWarning, warning, "ExpireKennel", "Kennel will expire at %s", expiresAt.UTC().Format(time.RFC3339))
	}
	return result, false, err
}

func (r *KennelReconciler) ensureFinalizer(ctx context.Context, kennel *agentfarmv1alpha1.Kennel) (bool, error) {
	if controllerutil.ContainsFinalizer(kennel, KennelFinalizer) {
		return false, nil
	}
	before := kennel.DeepCopy()
	controllerutil.AddFinalizer(kennel, KennelFinalizer)
	return true, r.Patch(ctx, kennel, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

func (r *KennelReconciler) reconcileDelete(ctx context.Context, kennel *agentfarmv1alpha1.Kennel) (ctrl.Result, bool, error) {
	if !controllerutil.ContainsFinalizer(kennel, KennelFinalizer) {
		clearKennelPhase(client.ObjectKeyFromObject(kennel))
		clearExternalSecretSync(kennel.UID)
		return ctrl.Result{}, true, nil
	}
	logger := log.FromContext(ctx).WithValues("kennel", kennel.Name, "namespace", kennel.Namespace, "requestID", kennel.Spec.RequestID)
	if kennel.Annotations[ForceAnnotation] == "true" {
		logger.Info("Force deletion enabled; skipping cleanup",
			"skippedConfigMap", fmt.Sprintf("%s/%s", r.llmNamespace(), gatewayKeyConfigMapName(kennel.Namespace, kennel.Name)),
			"skippedSecret", gatewayKeySecretName(kennel.Name),
			"skippedExternalSecret", externalSecretNameForKennel(kennel.Name),
			"skippedPresetsConfigMap", presetsConfigMapName(kennel.Name),
		)
	} else {
		cleanupErr := errors.Join(
			r.deleteGatewayKey(ctx, kennel),
			r.deleteExternalSecret(ctx, kennel),
			r.deletePresetsConfigMap(ctx, kennel),
		)
		if cleanupErr != nil {
			now := time.Now()
			if r.now != nil {
				now = r.now()
			}
			if now.Sub(kennel.DeletionTimestamp.Time) > finalizerTimeout {
				before := kennel.Status.DeepCopy()
				kennel.Status.Phase = agentfarmv1alpha1.KennelPhaseDeleting
				meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
					Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
					Reason: "FinalizerTimeout", Message: fmt.Sprintf("Cleanup did not complete within %s: %v", finalizerTimeout, cleanupErr),
				})
				if !apiequality.Semantic.DeepEqual(*before, kennel.Status) {
					_ = r.Status().Update(ctx, kennel)
				}
				if r.recorder != nil {
					r.recorder.AnnotatedEventf(kennel, nil, map[string]string{RequestIDAnnotation: kennel.Spec.RequestID},
						corev1.EventTypeWarning, "FinalizerTimeout", "DeleteKennel", "Cleanup exceeded %s timeout: %v", finalizerTimeout, cleanupErr)
				}
			}
			recordKennelPhase(client.ObjectKeyFromObject(kennel), agentfarmv1alpha1.KennelPhaseDeleting)
			return ctrl.Result{}, false, cleanupErr
		}
	}
	before := kennel.DeepCopy()
	controllerutil.RemoveFinalizer(kennel, KennelFinalizer)
	if err := r.Patch(ctx, kennel, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return ctrl.Result{}, false, err
	}
	clearKennelPhase(client.ObjectKeyFromObject(kennel))
	clearExternalSecretSync(kennel.UID)
	logger.Info("Kennel cleanup complete; finalizer removed")
	return ctrl.Result{}, true, nil
}

func soonestRequeue(current, candidate time.Duration) time.Duration {
	if current == 0 || (candidate > 0 && candidate < current) {
		return candidate
	}
	return current
}

func (r *KennelReconciler) reconcileOrObserveSandbox(
	ctx context.Context,
	kennel *agentfarmv1alpha1.Kennel,
	before *agentfarmv1alpha1.KennelStatus,
	depsReady bool,
	finish func(agentfarmv1alpha1.KennelPhase, string, string, time.Duration) (ctrl.Result, error),
	observeCredsSync func(),
	next time.Duration,
) (ctrl.Result, error) {
	template := &extensionsv1beta1.SandboxTemplate{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: TemplateNamespace, Name: kennel.Spec.Profile}, template); err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, err
		}
		return finish(agentfarmv1alpha1.KennelPhasePending, "TemplateNotFound", "The requested SandboxTemplate does not exist", next)
	}
	if template.Spec.Service != nil && *template.Spec.Service && len(validation.IsDNS1123Label(kennel.Name)) != 0 {
		return finish(agentfarmv1alpha1.KennelPhaseFailed, "InvalidServiceName", "A profile that enables a Service requires a DNS label of at most 63 characters", next)
	}

	if !r.EnableProvisioning {
		sandbox := &sandboxv1beta1.Sandbox{}
		if err := r.Get(ctx, client.ObjectKeyFromObject(kennel), sandbox); err != nil {
			if !apierrors.IsNotFound(err) {
				return ctrl.Result{}, err
			}
			// Do not launch a workload until tenant policy, gateway keys, and optional dependencies are wired.
			return finish(agentfarmv1alpha1.KennelPhasePending, "ProvisioningNotConfigured", "Sandbox provisioning prerequisites are not configured", next)
		}
		if !controlledBy(sandbox, kennel, "Kennel") {
			return finish(agentfarmv1alpha1.KennelPhaseFailed, "SandboxOwnershipConflict", "The Sandbox name is already in use", next)
		}
		kennel.Status.SandboxRef = &corev1.LocalObjectReference{Name: sandbox.Name}
		kennel.Status.APIURL = sandboxAPIURL(sandbox)
		ready, _ := sandboxReadyAndSuspended(sandbox)
		condition := metav1.Condition{
			Type: "SandboxReady", Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
			Reason: "SandboxNotReady", Message: "The upstream Sandbox is not ready",
		}
		if ready {
			condition.Status, condition.Reason, condition.Message = metav1.ConditionTrue, "SandboxReady", "The upstream Sandbox is ready"
		}
		meta.SetStatusCondition(&kennel.Status.Conditions, condition)
		return finish(agentfarmv1alpha1.KennelPhaseProvisioning, "ProvisioningNotConfigured", "Sandbox provisioning prerequisites are not configured", next)
	}

	if !depsReady {
		return finish(agentfarmv1alpha1.KennelPhasePending, "WaitingForDependencies", "Waiting for gateway key, credentials, or presets to be ready", next)
	}

	sandbox, err := r.reconcileSandbox(ctx, kennel, template)
	if err != nil {
		if errors.Is(err, errSandboxOwnership) {
			return finish(agentfarmv1alpha1.KennelPhaseFailed, "SandboxOwnershipConflict", "The Sandbox name is already in use", 0)
		}
		return ctrl.Result{}, err
	}

	kennel.Status.SandboxRef = &corev1.LocalObjectReference{Name: sandbox.Name}
	kennel.Status.APIURL = sandboxAPIURL(sandbox)
	ready, suspended := sandboxReadyAndSuspended(sandbox)
	condition := metav1.Condition{
		Type: "SandboxReady", Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
		Reason: "SandboxNotReady", Message: "The upstream Sandbox is not ready",
	}
	if ready {
		condition.Status, condition.Reason, condition.Message = metav1.ConditionTrue, "SandboxReady", "The upstream Sandbox is ready"
	} else if suspended || kennel.Spec.OperatingMode == agentfarmv1alpha1.OperatingModeSuspended {
		condition.Reason, condition.Message = "SandboxSuspended", "The upstream Sandbox is suspended"
	}
	meta.SetStatusCondition(&kennel.Status.Conditions, condition)

	if kennel.Spec.OperatingMode == agentfarmv1alpha1.OperatingModeSuspended {
		kennel.Status.Phase = agentfarmv1alpha1.KennelPhaseSuspended
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: kennel.Generation,
			Reason: "Suspended", Message: "The Kennel is suspended",
		})
	} else if ready {
		kennel.Status.Phase = agentfarmv1alpha1.KennelPhaseReady
		meta.SetStatusCondition(&kennel.Status.Conditions, metav1.Condition{
			Type: "Ready", Status: metav1.ConditionTrue, ObservedGeneration: kennel.Generation,
			Reason: "KennelReady", Message: "The Kennel and upstream Sandbox are ready",
		})
	} else {
		return finish(agentfarmv1alpha1.KennelPhaseProvisioning, "SandboxNotReady", "Waiting for the upstream Sandbox to become ready", next)
	}

	if !apiequality.Semantic.DeepEqual(*before, kennel.Status) {
		if err := r.Status().Update(ctx, kennel); err != nil {
			return ctrl.Result{}, err
		}
	}
	recordKennelPhase(client.ObjectKeyFromObject(kennel), kennel.Status.Phase)
	observeCredsSync()
	return ctrl.Result{RequeueAfter: next}, nil
}

func kennelExpiry(kennel *agentfarmv1alpha1.Kennel, now time.Time) (*metav1.Time, time.Duration, string) {
	if kennel.Spec.DeletionPolicy != "" && kennel.Spec.DeletionPolicy != agentfarmv1alpha1.DeletionPolicyDelete {
		return nil, 0, ""
	}
	deadline := kennel.Spec.ShutdownTime
	if deadline == nil {
		if kennel.CreationTimestamp.IsZero() {
			return nil, 0, ""
		}
		defaultDeadline := metav1.NewTime(kennel.CreationTimestamp.Add(defaultKennelTTL))
		deadline = &defaultDeadline
	}
	remaining := deadline.Sub(now)
	if remaining <= 0 {
		return deadline, 0, ""
	}
	for days := range 3 {
		if remaining <= time.Duration(days+1)*24*time.Hour {
			reasons := [...]string{"KennelExpiresInOneDay", "KennelExpiresInTwoDays", "KennelExpiresInThreeDays"}
			return deadline, remaining - time.Duration(days)*24*time.Hour, reasons[days]
		}
	}
	return deadline, remaining - 72*time.Hour, ""
}

func (r *KennelReconciler) SetupWithManager(mgr ctrl.Manager) error {
	r.recorder = mgr.GetEventRecorder("agentfarm.dev/kennel-operator")
	if err := mgr.GetFieldIndexer().IndexField(context.Background(), &agentfarmv1alpha1.Kennel{}, profileIndex, func(obj client.Object) []string {
		return []string{obj.(*agentfarmv1alpha1.Kennel).Spec.Profile}
	}); err != nil {
		return fmt.Errorf("index Kennels by profile: %w", err)
	}
	builder := ctrl.NewControllerManagedBy(mgr).
		For(&agentfarmv1alpha1.Kennel{}).
		Owns(&sandboxv1beta1.Sandbox{}).
		Watches(&extensionsv1beta1.SandboxTemplate{}, handler.EnqueueRequestsFromMapFunc(r.kennelsForTemplate)).
		Watches(&agentfarmv1alpha1.User{}, handler.EnqueueRequestsFromMapFunc(r.kennelsForUser))
	if r.EnableESO {
		if _, err := mgr.GetRESTMapper().RESTMapping(externalSecretGVK.GroupKind(), externalSecretGVK.Version); err != nil {
			return fmt.Errorf("ESO requires the namespaced ExternalSecret v1 API: %w", err)
		}
		builder.Owns(externalSecretObject("", ""))
	}
	return builder.Complete(r)
}

func (r *KennelReconciler) kennelsForUser(ctx context.Context, user client.Object) []ctrl.Request {
	kennels := &agentfarmv1alpha1.KennelList{}
	if err := r.List(ctx, kennels, client.InNamespace(user.GetName())); err != nil {
		log.FromContext(ctx).Error(err, "List Kennels for User", "user", user.GetName())
		return nil
	}
	requests := make([]ctrl.Request, 0, len(kennels.Items))
	for i := range kennels.Items {
		requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&kennels.Items[i])})
	}
	return requests
}

func (r *KennelReconciler) kennelsForTemplate(ctx context.Context, template client.Object) []ctrl.Request {
	if template.GetNamespace() != TemplateNamespace {
		return nil
	}
	kennels := &agentfarmv1alpha1.KennelList{}
	if err := r.List(ctx, kennels, client.MatchingFields{profileIndex: template.GetName()}); err != nil {
		log.FromContext(ctx).Error(err, "List Kennels for SandboxTemplate", "template", template.GetName())
		return nil
	}
	requests := make([]ctrl.Request, 0, len(kennels.Items))
	for i := range kennels.Items {
		requests = append(requests, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(&kennels.Items[i])})
	}
	return requests
}
