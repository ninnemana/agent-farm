package controller

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	SandboxEgressLabel = "agentfarm.dev/sandbox-egress"
	ciliumPolicyName   = "agentfarm-sandbox-fqdn"
)

var ciliumPolicyGVK = schema.GroupVersionKind{Group: "cilium.io", Version: "v2", Kind: "CiliumNetworkPolicy"}

// CiliumEgress configures exact DNS names for sandbox HTTPS egress.
type CiliumEgress struct {
	hosts []string
}

func NewCiliumEgress(hosts []string) (*CiliumEgress, error) {
	if len(hosts) == 0 {
		return nil, fmt.Errorf("Cilium egress requires at least one allowed hostname")
	}
	canonical := make([]string, 0, len(hosts))
	for _, host := range hosts {
		name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
		if _, err := netip.ParseAddr(name); err == nil {
			return nil, fmt.Errorf("Cilium egress entry must be a hostname, not an IP address: %q", host)
		}
		if !strings.Contains(name, ".") || len(validation.IsDNS1123Subdomain(name)) != 0 {
			return nil, fmt.Errorf("invalid Cilium egress hostname %q: use an exact, fully qualified DNS name", host)
		}
		canonical = append(canonical, name)
	}
	slices.Sort(canonical)
	return &CiliumEgress{hosts: slices.Compact(canonical)}, nil
}

// +kubebuilder:rbac:groups=cilium.io,resources=ciliumnetworkpolicies,verbs=get;list;watch;create;patch;delete

func (r *UserReconciler) ensureCiliumEgress(ctx context.Context, user *agentfarmv1alpha1.User, namespace string) error {
	policy := ciliumPolicyObject(namespace)
	err := r.ensureUserResource(ctx, user, policy, func() {
		delete(policy.Object, "specs") // Cilium also accepts a list of rules; do not preserve an unmanaged list.
		policy.Object["spec"] = r.CiliumEgress.spec()
	})
	if err == nil && policy.GetDeletionTimestamp() != nil {
		return fmt.Errorf("Cilium policy is being deleted")
	}
	return err
}

func (r *UserReconciler) removeCiliumEgress(ctx context.Context, user *agentfarmv1alpha1.User, namespace string) error {
	policy := ciliumPolicyObject(namespace)
	if err := r.Get(ctx, client.ObjectKeyFromObject(policy), policy); err != nil {
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			return nil
		}
		return err
	}
	if !controlledBy(policy, user, "User") || policy.GetDeletionTimestamp() != nil {
		return nil
	}
	uid, rv := policy.GetUID(), policy.GetResourceVersion()
	return client.IgnoreNotFound(r.Delete(ctx, policy, client.Preconditions{UID: &uid, ResourceVersion: &rv}))
}

func ciliumPolicyObject(namespace string) *unstructured.Unstructured {
	policy := &unstructured.Unstructured{}
	policy.SetGroupVersionKind(ciliumPolicyGVK)
	policy.SetNamespace(namespace)
	policy.SetName(ciliumPolicyName)
	return policy
}

func (c *CiliumEgress) spec() map[string]any {
	names := make([]any, 0, len(c.hosts))
	for _, host := range c.hosts {
		names = append(names, map[string]any{"matchName": host})
	}
	return map[string]any{
		"endpointSelector": map[string]any{"matchLabels": map[string]any{"k8s:" + SandboxEgressLabel: "fqdn"}},
		"egress": []any{
			map[string]any{
				"toEndpoints": []any{map[string]any{"matchLabels": map[string]any{
					"k8s:io.kubernetes.pod.namespace": "kube-system",
					"k8s:k8s-app":                     "kube-dns",
				}}},
				"toPorts": []any{map[string]any{
					"ports": []any{map[string]any{"port": "53", "protocol": "ANY"}},
					"rules": map[string]any{"dns": names},
				}},
			},
			map[string]any{
				"toFQDNs": names,
				"toPorts": []any{map[string]any{"ports": []any{map[string]any{"port": "443", "protocol": "TCP"}}}},
			},
		},
	}
}
