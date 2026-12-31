package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	managedByLabel  = "agentfarm.dev/managed-by"
	teamLabelPrefix = "agentfarm.dev/team-"
)

var errResourceOwnership = errors.New("resource is not controlled by this User")

// UserReconciler provisions basic resources in a User's namespace.
type UserReconciler struct {
	client.Client
	CiliumEgress                *CiliumEgress
	EnableESO                   bool
	EnableTenantRBAC            bool
	EnableInternalNetworkPolicy bool
	LLMNamespace                string
	PendingRetry                time.Duration
	now                         func() time.Time
}

// +kubebuilder:rbac:groups=control-plane.agentfarm.dev,resources=users,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=control-plane.agentfarm.dev,resources=users/status,verbs=update
// +kubebuilder:rbac:groups="",resources=namespaces;resourcequotas;limitranges,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;patch
// +kubebuilder:rbac:groups=control-plane.agentfarm.dev,resources=kennels,verbs=get;list;watch;create;update;delete

func (r *UserReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	res, deleted, err := r.reconcile(ctx, req)
	recordUserReconcile(classifyReconcileResult(res, deleted, err))
	return res, err
}

func (r *UserReconciler) reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, bool, error) {
	user := &agentfarmv1alpha1.User{}
	if err := r.Get(ctx, req.NamespacedName, user); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{}, true, nil
		}
		return ctrl.Result{}, false, err
	}
	if !user.DeletionTimestamp.IsZero() {
		hadFinalizer := controllerutil.ContainsFinalizer(user, UserFinalizer)
		res, err := r.reconcileUserDelete(ctx, user)
		if err != nil {
			return res, false, err
		}
		if res.RequeueAfter > 0 {
			return res, false, nil
		}
		if hadFinalizer && !controllerutil.ContainsFinalizer(user, UserFinalizer) {
			now := time.Now()
			if r.now != nil {
				now = r.now()
			}
			observeNamespaceTerminating(now.Sub(user.DeletionTimestamp.Time))
		}
		return res, true, nil
	}
	logger := log.FromContext(ctx).WithValues("user", user.Name, "subject", user.Spec.Subject, "team", user.Spec.Team)
	if patched, err := r.ensureUserFinalizer(ctx, user); err != nil {
		return ctrl.Result{}, false, err
	} else if patched {
		logger.Info("Added User cleanup finalizer")
	}

	before := user.Status.DeepCopy()
	finishWithRequeue := func(reason, message string, after time.Duration) (ctrl.Result, bool, error) {
		meta.SetStatusCondition(&user.Status.Conditions, metav1.Condition{
			Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: user.Generation,
			Reason: reason, Message: message,
		})
		if apiequality.Semantic.DeepEqual(*before, user.Status) {
			return ctrl.Result{RequeueAfter: after}, false, nil
		}
		return ctrl.Result{RequeueAfter: after}, false, r.Status().Update(ctx, user)
	}
	finish := func(reason, message string) (ctrl.Result, bool, error) {
		return finishWithRequeue(reason, message, 0)
	}

	nsName := identity.NamespaceForSubject(user.Spec.Subject)
	if user.Spec.Subject == "" || nsName != user.Name {
		user.Status.Namespace = ""
		return finish("SubjectMismatch", "User name must match the namespace derived from the subject")
	}
	if user.Spec.Team != "" && len(validation.IsQualifiedName(teamLabelPrefix+user.Spec.Team)) != 0 {
		return finish("InvalidTeam", "Team cannot be represented in a namespace label")
	}

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: nsName}}
	err := r.ensureUserResource(ctx, user, ns, func() {
		if ns.Labels == nil {
			ns.Labels = map[string]string{}
		}
		for key := range ns.Labels {
			if strings.HasPrefix(key, teamLabelPrefix) {
				delete(ns.Labels, key)
			}
		}
		ns.Labels[managedByLabel] = "kennel-operator"
		if user.Spec.Team != "" {
			ns.Labels[teamLabelPrefix+user.Spec.Team] = "true"
		}
	})
	if errors.Is(err, errResourceOwnership) {
		user.Status.Namespace = ""
		return finish("NamespaceOwnershipConflict", "The derived namespace already exists and is not managed for this User")
	}
	if err != nil {
		return ctrl.Result{}, false, err
	}
	if !ns.DeletionTimestamp.IsZero() || ns.Status.Phase != corev1.NamespaceActive {
		user.Status.Namespace = ""
		return finish("NamespaceNotActive", "The User namespace is not active")
	}
	user.Status.Namespace = nsName

	if err := r.ensureNamespaceBaseline(ctx, user, nsName); err != nil {
		if errors.Is(err, errResourceOwnership) {
			return finish("NamespaceResourceConflict", "A required namespace resource is not managed for this User")
		}
		return ctrl.Result{}, false, err
	}
	if r.EnableTenantRBAC {
		if err := r.ensureTenantRBAC(ctx, user, nsName); err != nil {
			if errors.Is(err, errResourceOwnership) {
				return finish("NamespaceResourceConflict", "A tenant RBAC resource is not managed for this User")
			}
			return ctrl.Result{}, false, err
		}
	}
	if r.EnableInternalNetworkPolicy {
		if err := r.ensureInternalNetworkPolicy(ctx, user, nsName); err != nil {
			if errors.Is(err, errResourceOwnership) {
				return finish("NamespaceResourceConflict", "The internal allow NetworkPolicy is not managed for this User")
			}
			return ctrl.Result{}, false, err
		}
	}
	if r.CiliumEgress != nil {
		condition := metav1.Condition{
			Type: "CiliumPolicyConfigured", ObservedGeneration: user.Generation,
			Status: metav1.ConditionTrue, Reason: "PolicyWritten", Message: "The Cilium egress policy exists; dataplane enforcement is not verified",
		}
		if err := r.ensureCiliumEgress(ctx, user, nsName); err != nil {
			condition.Status = metav1.ConditionFalse
			condition.Reason = "PolicyWriteFailed"
			condition.Message = "The Cilium egress policy could not be reconciled"
			meta.SetStatusCondition(&user.Status.Conditions, condition)
			result, _, statusErr := finish("CiliumPolicyNotConfigured", condition.Message)
			return result, false, errors.Join(err, statusErr)
		}
		meta.SetStatusCondition(&user.Status.Conditions, condition)
	} else {
		if err := r.removeCiliumEgress(ctx, user, nsName); err != nil {
			return ctrl.Result{}, false, fmt.Errorf("remove disabled Cilium egress policy: %w", err)
		}
		meta.RemoveStatusCondition(&user.Status.Conditions, "CiliumPolicyConfigured")
	}
	requeue := time.Duration(0)
	if r.EnableESO {
		outcome, err := r.ensureSecretStore(ctx, user, nsName)
		condition := metav1.Condition{
			Type: SecretStoreReadyCondition, ObservedGeneration: user.Generation,
			Status: metav1.ConditionFalse, Reason: outcome.reason, Message: outcome.message,
		}
		if err != nil {
			condition.Reason = "SecretStoreReconcileFailed"
			condition.Message = "The per-user SecretStore could not be reconciled"
			if errors.Is(err, errResourceOwnership) {
				condition.Reason = "SecretStoreOwnershipConflict"
				condition.Message = "The existing SecretStore is not managed for this User"
			}
			meta.SetStatusCondition(&user.Status.Conditions, condition)
			result, _, statusErr := finish("SecretStoreNotConfigured", condition.Message)
			return result, false, errors.Join(err, statusErr)
		}
		if outcome.ready {
			condition.Status = metav1.ConditionTrue
		}
		if outcome.requeue {
			requeue = r.retryDelay()
		}
		meta.SetStatusCondition(&user.Status.Conditions, condition)
	} else {
		meta.RemoveStatusCondition(&user.Status.Conditions, SecretStoreReadyCondition)
	}
	if r.EnableTenantRBAC && r.EnableInternalNetworkPolicy && (!r.EnableESO || meta.IsStatusConditionTrue(user.Status.Conditions, SecretStoreReadyCondition)) {
		meta.SetStatusCondition(&user.Status.Conditions, metav1.Condition{
			Type: "Ready", Status: metav1.ConditionTrue, ObservedGeneration: user.Generation,
			Reason: "UserReady", Message: "User namespace, RBAC, network policies, and dependencies are configured",
		})
		logger.Info("User reconciled Ready", "namespace", nsName)
		if !apiequality.Semantic.DeepEqual(*before, user.Status) {
			return ctrl.Result{RequeueAfter: requeue}, false, r.Status().Update(ctx, user)
		}
		return ctrl.Result{RequeueAfter: requeue}, false, nil
	}
	return finishWithRequeue("ProvisioningNotConfigured", "Namespace quotas and default-deny networking exist; tenant RBAC, internal network allow rules, and SecretStore are not configured", requeue)
}

func (r *UserReconciler) ensureNamespaceBaseline(ctx context.Context, user *agentfarmv1alpha1.User, namespace string) error {
	deny := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "agentfarm-default-deny"}}
	if err := r.ensureUserResource(ctx, user, deny, func() {
		deny.Spec = networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
		}
	}); err != nil {
		return err
	}
	quota := &corev1.ResourceQuota{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "agentfarm-quota"}}
	if err := r.ensureUserResource(ctx, user, quota, func() {
		quota.Spec = corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU:                  resource.MustParse("6"),
			corev1.ResourceRequestsMemory:               resource.MustParse("12Gi"),
			corev1.ResourceLimitsCPU:                    resource.MustParse("12"),
			corev1.ResourceLimitsMemory:                 resource.MustParse("24Gi"),
			corev1.ResourceRequestsStorage:              resource.MustParse("60Gi"),
			corev1.ResourcePersistentVolumeClaims:       resource.MustParse("3"),
			corev1.ResourcePods:                         resource.MustParse("6"),
			"count/kennels.control-plane.agentfarm.dev": resource.MustParse("3"),
		}}
	}); err != nil {
		return err
	}
	limits := &corev1.LimitRange{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: "agentfarm-limits"}}
	return r.ensureUserResource(ctx, user, limits, func() {
		limits.Spec.Limits = []corev1.LimitRangeItem{{
			Type: corev1.LimitTypeContainer,
			DefaultRequest: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("4Gi"),
			},
			Default: corev1.ResourceList{
				corev1.ResourceCPU: resource.MustParse("4"), corev1.ResourceMemory: resource.MustParse("8Gi"),
			},
		}}
	})
}

func (r *UserReconciler) ensureUserResource(ctx context.Context, user *agentfarmv1alpha1.User, obj client.Object, mutate func()) error {
	key := client.ObjectKeyFromObject(obj)
	err := r.Get(ctx, key, obj)
	create := apierrors.IsNotFound(err)
	if err != nil && !create {
		return err
	}
	if !create && !controlledBy(obj, user, "User") {
		return fmt.Errorf("%s: %w", key, errResourceOwnership)
	}
	if obj.GetDeletionTimestamp() != nil {
		return nil
	}
	before := obj.DeepCopyObject().(client.Object)
	if err := controllerutil.SetControllerReference(user, obj, r.Scheme(), controllerutil.WithBlockOwnerDeletion(false)); err != nil {
		return err
	}
	mutate()
	if create {
		return r.Create(ctx, obj)
	}
	if apiequality.Semantic.DeepEqual(before, obj) {
		return nil
	}
	return r.Patch(ctx, obj, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

func controlledBy(obj, owner client.Object, kind string) bool {
	ref := metav1.GetControllerOfNoCopy(obj)
	return ref != nil && ref.UID == owner.GetUID() && ref.Name == owner.GetName() &&
		ref.Kind == kind && ref.APIVersion == agentfarmv1alpha1.GroupVersion.String()
}

func (r *UserReconciler) SetupWithManager(mgr ctrl.Manager) error {
	builder := ctrl.NewControllerManagedBy(mgr).
		For(&agentfarmv1alpha1.User{}).
		Owns(&corev1.Namespace{}).
		Owns(&corev1.ResourceQuota{}).
		Owns(&corev1.LimitRange{}).
		Owns(&networkingv1.NetworkPolicy{})
	if r.EnableTenantRBAC {
		builder.Owns(&rbacv1.Role{}).Owns(&rbacv1.RoleBinding{})
	}
	if r.CiliumEgress != nil {
		if _, err := mgr.GetRESTMapper().RESTMapping(ciliumPolicyGVK.GroupKind(), ciliumPolicyGVK.Version); err != nil {
			return fmt.Errorf("cilium egress requires the namespaced CiliumNetworkPolicy v2 API: %w", err)
		}
		builder.Owns(ciliumPolicyObject(""))
	}
	if r.EnableESO {
		if _, err := mgr.GetRESTMapper().RESTMapping(secretStoreGVK.GroupKind(), secretStoreGVK.Version); err != nil {
			return fmt.Errorf("ESO requires the namespaced SecretStore v1 API: %w", err)
		}
		builder.Owns(secretStoreObject("", DefaultSecretStoreName))
	}
	return builder.Complete(r)
}
