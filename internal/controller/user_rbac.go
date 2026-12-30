package controller

import (
	"context"
	"fmt"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	// UserFinalizer orchestrates Kennel and Namespace cleanup on User deletion.
	UserFinalizer = "control-plane.agentfarm.dev/user-cleanup"

	// TenantRoleName grants the owner Kennel CRUD and pod log read without Secret access.
	TenantRoleName = "agentfarm-tenant"

	// TeamLeadRoleName grants team leads read-only access to Kennels and pod logs.
	TeamLeadRoleName = "agentfarm-team-lead"

	// TeamLeadGroupPrefix is prepended to User.Spec.Team to form the team-lead RBAC group name.
	TeamLeadGroupPrefix = "team-leads:"

	// InternalAllowPolicyName permits router ingress, DNS, and LLM gateway egress inside a user namespace.
	InternalAllowPolicyName = "agentfarm-internal-allow"

	// RouterNamespace is the namespace hosting sandbox-router.
	RouterNamespace = "agent-sandbox-system"
)

// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups="",resources=namespaces,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups="",resources=pods;pods/log,verbs=get;list;watch

func (r *UserReconciler) ensureUserFinalizer(ctx context.Context, user *agentfarmv1alpha1.User) (bool, error) {
	if controllerutil.ContainsFinalizer(user, UserFinalizer) {
		return false, nil
	}
	before := user.DeepCopy()
	controllerutil.AddFinalizer(user, UserFinalizer)
	return true, r.Patch(ctx, user, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{}))
}

func (r *UserReconciler) reconcileUserDelete(ctx context.Context, user *agentfarmv1alpha1.User) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(user, UserFinalizer) {
		return ctrl.Result{}, nil
	}
	logger := log.FromContext(ctx).WithValues("user", user.Name, "subject", user.Spec.Subject, "team", user.Spec.Team)
	if user.Annotations[ForceAnnotation] == "true" {
		logger.Info("Force deletion enabled on User; skipping namespace cleanup", "skippedNamespace", user.Name)
	} else {
		// 1. Verify the User actually owns the namespace before touching any Kennels or the Namespace.
		ns := &corev1.Namespace{}
		err := r.Get(ctx, client.ObjectKey{Name: user.Name}, ns)
		if err != nil && !apierrors.IsNotFound(err) {
			r.recordUserFinalizerTimeout(ctx, user, err.Error())
			return ctrl.Result{}, fmt.Errorf("get User namespace %s for deletion: %w", user.Name, err)
		}
		if err == nil && controlledBy(ns, user, "User") {
			// 2. Delete all Kennels in the owned namespace so their finalizers run first.
			kennels := &agentfarmv1alpha1.KennelList{}
			if err := r.List(ctx, kennels, client.InNamespace(user.Name)); err != nil {
				r.recordUserFinalizerTimeout(ctx, user, err.Error())
				return ctrl.Result{}, fmt.Errorf("list Kennels for User deletion: %w", err)
			}
			if len(kennels.Items) > 0 {
				for i := range kennels.Items {
					k := &kennels.Items[i]
					if k.DeletionTimestamp.IsZero() {
						if err := r.Delete(ctx, k); err != nil && !apierrors.IsNotFound(err) {
							r.recordUserFinalizerTimeout(ctx, user, err.Error())
							return ctrl.Result{}, fmt.Errorf("delete Kennel %s/%s: %w", k.Namespace, k.Name, err)
						}
					}
				}
				r.recordUserFinalizerTimeout(ctx, user, fmt.Sprintf("waiting for %d Kennel(s) to finish deleting", len(kennels.Items)))
				logger.Info("Waiting for Kennels to finalize before deleting User namespace", "remaining", len(kennels.Items))
				return ctrl.Result{RequeueAfter: r.retryDelay()}, nil
			}

			// 3. Delete the owned namespace once all Kennels are gone.
			if ns.DeletionTimestamp.IsZero() {
				uid, rv := ns.UID, ns.ResourceVersion
				if err := r.Delete(ctx, ns, client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil && !apierrors.IsNotFound(err) {
					r.recordUserFinalizerTimeout(ctx, user, err.Error())
					return ctrl.Result{}, fmt.Errorf("delete User namespace %s: %w", user.Name, err)
				}
			}
			r.recordUserFinalizerTimeout(ctx, user, fmt.Sprintf("waiting for namespace %s deletion to complete", user.Name))
			logger.Info("Waiting for User namespace deletion to complete", "namespace", user.Name)
			return ctrl.Result{RequeueAfter: r.retryDelay()}, nil
		}
	}

	before := user.DeepCopy()
	controllerutil.RemoveFinalizer(user, UserFinalizer)
	if err := r.Patch(ctx, user, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return ctrl.Result{}, err
	}
	logger.Info("User cleanup complete; finalizer removed")
	return ctrl.Result{}, nil
}

func (r *UserReconciler) ensureTenantRBAC(ctx context.Context, user *agentfarmv1alpha1.User, namespace string) error {
	// Owner Role: Kennel CRUD + read pods/pods/log; explicitly NO access to Secrets.
	tenantRole := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: TenantRoleName}}
	if err := r.ensureUserResource(ctx, user, tenantRole, func() {
		tenantRole.Rules = []rbacv1.PolicyRule{
			{
				APIGroups: []string{agentfarmv1alpha1.GroupVersion.Group},
				Resources: []string{"kennels"},
				Verbs:     []string{"get", "list", "watch", "create", "update", "patch", "delete"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"pods", "pods/log"},
				Verbs:     []string{"get", "list", "watch"},
			},
		}
	}); err != nil {
		return err
	}
	tenantBinding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: TenantRoleName}}
	if err := r.ensureUserResource(ctx, user, tenantBinding, func() {
		tenantBinding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: TenantRoleName}
		tenantBinding.Subjects = []rbacv1.Subject{{
			APIGroup: rbacv1.GroupName,
			Kind:     rbacv1.UserKind,
			Name:     user.Spec.Subject,
		}}
	}); err != nil {
		return err
	}

	// Team-lead Role & RoleBinding: read-only on Kennels and pods/log, never Secrets.
	team := strings.ToLower(strings.TrimSpace(user.Spec.Team))
	if team == "" {
		return r.deleteOwnedObject(ctx, user, &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: TeamLeadRoleName}})
	}
	leadRole := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: TeamLeadRoleName}}
	if err := r.ensureUserResource(ctx, user, leadRole, func() {
		leadRole.Rules = []rbacv1.PolicyRule{
			{
				APIGroups: []string{agentfarmv1alpha1.GroupVersion.Group},
				Resources: []string{"kennels"},
				Verbs:     []string{"get", "list", "watch"},
			},
			{
				APIGroups: []string{""},
				Resources: []string{"pods/log"},
				Verbs:     []string{"get", "list", "watch"},
			},
		}
	}); err != nil {
		return err
	}
	leadBinding := &rbacv1.RoleBinding{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: TeamLeadRoleName}}
	return r.ensureUserResource(ctx, user, leadBinding, func() {
		leadBinding.RoleRef = rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: TeamLeadRoleName}
		leadBinding.Subjects = []rbacv1.Subject{{
			APIGroup: rbacv1.GroupName,
			Kind:     rbacv1.GroupKind,
			Name:     TeamLeadGroupPrefix + team,
		}}
	})
}

func (r *UserReconciler) ensureInternalNetworkPolicy(ctx context.Context, user *agentfarmv1alpha1.User, namespace string) error {
	udp := corev1.ProtocolUDP
	tcp := corev1.ProtocolTCP
	dnsPort := intstr.FromInt32(53)
	httpPort := intstr.FromInt32(80)
	httpsPort := intstr.FromInt32(443)
	gatewayPort := intstr.FromInt32(8080)

	policy := &networkingv1.NetworkPolicy{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: InternalAllowPolicyName}}
	return r.ensureUserResource(ctx, user, policy, func() {
		policy.Spec = networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress},
			Ingress: []networkingv1.NetworkPolicyIngressRule{
				{
					From: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"kubernetes.io/metadata.name": RouterNamespace},
						},
					}},
				},
			},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"},
						},
						PodSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"k8s-app": "kube-dns"},
						},
					}},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &udp, Port: &dnsPort},
						{Protocol: &tcp, Port: &dnsPort},
					},
				},
				{
					To: []networkingv1.NetworkPolicyPeer{{
						NamespaceSelector: &metav1.LabelSelector{
							MatchLabels: map[string]string{"kubernetes.io/metadata.name": r.llmNamespace()},
						},
					}},
					Ports: []networkingv1.NetworkPolicyPort{
						{Protocol: &tcp, Port: &httpPort},
						{Protocol: &tcp, Port: &httpsPort},
						{Protocol: &tcp, Port: &gatewayPort},
					},
				},
			},
		}
	})
}

func (r *UserReconciler) deleteOwnedObject(ctx context.Context, user *agentfarmv1alpha1.User, obj client.Object) error {
	if err := r.Get(ctx, client.ObjectKeyFromObject(obj), obj); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !controlledBy(obj, user, "User") || obj.GetDeletionTimestamp() != nil {
		return nil
	}
	uid, rv := obj.GetUID(), obj.GetResourceVersion()
	return client.IgnoreNotFound(r.Delete(ctx, obj, client.Preconditions{UID: &uid, ResourceVersion: &rv}))
}

func (r *UserReconciler) llmNamespace() string {
	if r.LLMNamespace != "" {
		return r.LLMNamespace
	}
	return LLMNamespace
}

func (r *UserReconciler) recordUserFinalizerTimeout(ctx context.Context, user *agentfarmv1alpha1.User, detail string) {
	now := time.Now()
	if r.now != nil {
		now = r.now()
	}
	if user.DeletionTimestamp == nil || now.Sub(user.DeletionTimestamp.Time) <= finalizerTimeout {
		return
	}
	before := user.Status.DeepCopy()
	meta.SetStatusCondition(&user.Status.Conditions, metav1.Condition{
		Type: "Ready", Status: metav1.ConditionFalse, ObservedGeneration: user.Generation,
		Reason: "FinalizerTimeout", Message: fmt.Sprintf("Cleanup did not complete within %s: %s", finalizerTimeout, detail),
	})
	if !apiequality.Semantic.DeepEqual(*before, user.Status) {
		_ = r.Status().Update(ctx, user)
	}
}

func (r *UserReconciler) retryDelay() time.Duration {
	if r.PendingRetry > 0 {
		return r.PendingRetry
	}
	return pendingRetry
}
