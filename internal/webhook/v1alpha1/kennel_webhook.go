package v1alpha1

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/controller"
	"github.com/agent-farm/agent-farm/internal/identity"
	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/util/validation"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

const (
	SecurityPath = "/validate-control-plane-agentfarm-dev-v1alpha1-kennel"
	AdvisoryPath = "/advise-control-plane-agentfarm-dev-v1alpha1-kennel"
)

// +kubebuilder:webhook:path=/validate-control-plane-agentfarm-dev-v1alpha1-kennel,mutating=false,failurePolicy=Fail,sideEffects=None,groups=control-plane.agentfarm.dev,resources=kennels,verbs=create;update,versions=v1alpha1,name=security.kennel.agentfarm.dev,admissionReviewVersions=v1,timeoutSeconds=10
// +kubebuilder:webhook:path=/advise-control-plane-agentfarm-dev-v1alpha1-kennel,mutating=false,failurePolicy=Ignore,sideEffects=None,groups=control-plane.agentfarm.dev,resources=kennels,verbs=create;update,versions=v1alpha1,name=advisory.kennel.agentfarm.dev,admissionReviewVersions=v1,timeoutSeconds=10

type Security struct {
	Reader               client.Reader
	Decoder              admission.Decoder
	AllowedImagePrefixes []string
	GatewayMCPRoles      map[string][]string
	OperatorUsername     string
}

func (s Security) Handle(ctx context.Context, req admission.Request) admission.Response {
	kennel := &agentfarmv1alpha1.Kennel{}
	if err := s.Decoder.Decode(req, kennel); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	subject := req.UserInfo.Username
	var old *agentfarmv1alpha1.Kennel
	if req.Operation == admissionv1.Update {
		old = &agentfarmv1alpha1.Kennel{}
		if err := s.Decoder.DecodeRaw(req.OldObject, old); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
		if s.OperatorUsername != "" && subject == s.OperatorUsername && isOperatorFinalizerOnlyUpdate(old, kennel) {
			return admission.Allowed("")
		}
	}
	if subject == "" || strings.HasPrefix(subject, "system:") || kennel.Spec.Owner != subject ||
		req.Namespace != identity.NamespaceForSubject(subject) || kennel.Namespace != req.Namespace {
		return admission.Denied("Kennel owner and namespace must match the authenticated subject")
	}
	var expiryOnly bool
	if req.Operation == admissionv1.Update {
		if old.Spec.Owner != subject {
			return admission.Denied("Kennel ownership cannot change")
		}
		if !apiequality.Semantic.DeepEqual(old.OwnerReferences, kennel.OwnerReferences) || !apiequality.Semantic.DeepEqual(old.Finalizers, kennel.Finalizers) {
			return admission.Denied("Tenants cannot change Kennel owner references or finalizers")
		}
		if old.Annotations[controller.ForceAnnotation] != kennel.Annotations[controller.ForceAnnotation] {
			return admission.Denied("Tenants cannot change the force-delete annotation")
		}
		if old.Spec.DeletionPolicy != kennel.Spec.DeletionPolicy || !old.Spec.ShutdownTime.Equal(kennel.Spec.ShutdownTime) {
			old.Spec.DeletionPolicy = kennel.Spec.DeletionPolicy
			old.Spec.ShutdownTime = kennel.Spec.ShutdownTime
			expiryOnly = apiequality.Semantic.DeepEqual(old.Spec, kennel.Spec)
		}
	} else {
		if len(kennel.OwnerReferences) != 0 || len(kennel.Finalizers) != 0 {
			return admission.Denied("Tenants cannot set Kennel owner references or finalizers")
		}
		if kennel.Annotations[controller.ForceAnnotation] != "" {
			return admission.Denied("Tenants cannot set the force-delete annotation")
		}
	}
	user := &agentfarmv1alpha1.User{}
	if err := s.Reader.Get(ctx, client.ObjectKey{Name: req.Namespace}, user); err != nil {
		if apierrors.IsNotFound(err) {
			return admission.Denied("No User is registered for this namespace")
		}
		return admission.Errored(http.StatusServiceUnavailable, fmt.Errorf("cannot verify User binding"))
	}
	if user.Spec.Subject != subject || !user.DeletionTimestamp.IsZero() {
		return admission.Denied("No active User matches this namespace")
	}
	// A missing or newly invalid profile must not prevent a user from saving their workspace.
	if expiryOnly {
		return admission.Allowed("")
	}
	template := &extensionsv1beta1.SandboxTemplate{}
	if err := s.Reader.Get(ctx, client.ObjectKey{Namespace: controller.TemplateNamespace, Name: kennel.Spec.Profile}, template); err != nil {
		if apierrors.IsNotFound(err) {
			return admission.Denied("Requested SandboxTemplate does not exist")
		}
		return admission.Errored(http.StatusServiceUnavailable, fmt.Errorf("cannot verify SandboxTemplate"))
	}
	if err := s.validateProfile(kennel, template, req.UserInfo.Groups); err != nil {
		return admission.Denied(err.Error())
	}
	return admission.Allowed("")
}

func (s Security) validateProfile(kennel *agentfarmv1alpha1.Kennel, template *extensionsv1beta1.SandboxTemplate, groups []string) error {
	if template.Spec.Service != nil && *template.Spec.Service && len(validation.IsDNS1123Label(kennel.Name)) != 0 {
		return fmt.Errorf("a profile that enables a Service requires a DNS label of at most 63 characters")
	}
	pod := template.Spec.PodTemplate.Spec
	if pod.RuntimeClassName == nil || (*pod.RuntimeClassName != "gvisor" && *pod.RuntimeClassName != "kata") {
		return fmt.Errorf("profile runtime class must be gvisor or kata")
	}
	if pod.Resources != nil {
		if err := resourceBounds(pod.Resources); err != nil {
			return err
		}
	}
	if len(pod.Containers) == 0 {
		return fmt.Errorf("profile has no workload container")
	}
	if pod.HostNetwork || pod.HostPID || pod.HostIPC || pod.NodeName != "" || len(pod.EphemeralContainers) != 0 {
		return fmt.Errorf("profile cannot request host namespaces, direct node assignment, or ephemeral containers")
	}
	for _, volume := range pod.Volumes {
		if volume.HostPath != nil {
			return fmt.Errorf("profile cannot mount host paths")
		}
	}
	overrides := kennel.Spec.Overrides
	for _, list := range [][]corev1.Container{pod.Containers, pod.InitContainers} {
		for _, container := range list {
			if security := container.SecurityContext; security != nil && security.Privileged != nil && *security.Privileged {
				return fmt.Errorf("profile cannot run privileged containers")
			}
			for _, port := range container.Ports {
				if port.HostPort != 0 {
					return fmt.Errorf("profile cannot expose host ports")
				}
			}
			if !s.imageAllowed(container.Image) {
				return fmt.Errorf("profile container image is outside the allowlist")
			}
			if err := resourceBounds(&container.Resources); err != nil {
				return err
			}
		}
	}
	for _, claim := range template.Spec.VolumeClaimTemplates {
		if storage := claim.Spec.Resources.Requests[corev1.ResourceStorage]; storage.Cmp(maxWorkspace) > 0 {
			return fmt.Errorf("profile volume claim exceeds the 20Gi workspace limit")
		}
	}
	if overrides.Image != nil && !s.imageAllowed(*overrides.Image) {
		return fmt.Errorf("override image is outside the allowlist")
	}
	for name := range overrides.Env {
		if strings.HasPrefix(name, "AGENTFARM_") || len(validation.IsEnvVarName(name)) != 0 {
			return fmt.Errorf("environment overrides must use valid names outside the AGENTFARM_ prefix")
		}
	}
	if overrides.Resources != nil {
		if len(overrides.Resources.Claims) != 0 {
			return fmt.Errorf("resource claims cannot be overridden")
		}
		if err := overrideResourceBounds(overrides.Resources); err != nil {
			return err
		}
	}
	if !withinBounds(overrides.Workspace, maxWorkspace) || !withinBounds(overrides.ShmSize, maxShm) {
		return fmt.Errorf("workspace or shared memory override exceeds its configured bound")
	}
	if credentials := kennel.Spec.Credentials; credentials != nil &&
		(credentials.BackendPath != "" || (credentials.SecretRef != "" && credentials.SecretRef != "user-credentials")) {
		return fmt.Errorf("the credentials source is set by the operator, not the tenant")
	}
	if len(kennel.Spec.GatewayMCP.Servers) != 0 {
		if len(s.GatewayMCPRoles) == 0 {
			return fmt.Errorf("gateway MCP server authorization is not configured")
		}
		for _, server := range kennel.Spec.GatewayMCP.Servers {
			allowedGroups, ok := s.GatewayMCPRoles[server]
			if !ok {
				return fmt.Errorf("gateway MCP server %q is not allowed", server)
			}
			authorized := false
			for _, g := range groups {
				if slices.Contains(allowedGroups, g) {
					authorized = true
					break
				}
			}
			if !authorized {
				return fmt.Errorf("caller is not authorized for gateway MCP server %q", server)
			}
		}
	}
	return nil
}

func (s Security) imageAllowed(image string) bool {
	if strings.ContainsAny(image, " \t\r\n") {
		return false
	}
	for _, prefix := range s.AllowedImagePrefixes {
		if strings.HasSuffix(prefix, "/") && len(image) > len(prefix) && strings.HasPrefix(image, prefix) {
			rest := image[len(prefix):]
			if strings.ContainsAny(rest[:1], "/:@.") || strings.Contains(rest, "..") {
				return false
			}
			return true
		}
	}
	return false
}

func isOperatorFinalizerOnlyUpdate(old, current *agentfarmv1alpha1.Kennel) bool {
	if !apiequality.Semantic.DeepEqual(old.Spec, current.Spec) ||
		!apiequality.Semantic.DeepEqual(old.OwnerReferences, current.OwnerReferences) ||
		!apiequality.Semantic.DeepEqual(old.Labels, current.Labels) ||
		!apiequality.Semantic.DeepEqual(old.Annotations, current.Annotations) {
		return false
	}
	return slices.Equal(withoutKennelFinalizer(old.Finalizers), withoutKennelFinalizer(current.Finalizers))
}

func withoutKennelFinalizer(finalizers []string) []string {
	out := make([]string, 0, len(finalizers))
	for _, f := range finalizers {
		if f != controller.KennelFinalizer {
			out = append(out, f)
		}
	}
	return out
}

var (
	maxWorkspace = resource.MustParse("20Gi")
	maxShm       = resource.MustParse("2Gi")
	maxCPU       = resource.MustParse("4")
	maxMemory    = resource.MustParse("8Gi")
)

func withinBounds(quantity *resource.Quantity, max resource.Quantity) bool {
	return quantity == nil || (quantity.Sign() > 0 && quantity.Cmp(max) <= 0)
}

func overrideResourceBounds(resources *corev1.ResourceRequirements) error {
	for _, list := range []corev1.ResourceList{resources.Requests, resources.Limits} {
		for name, quantity := range list {
			switch name {
			case corev1.ResourceCPU:
				if !withinBounds(&quantity, maxCPU) {
					return fmt.Errorf("CPU must be positive and at most 4 cores")
				}
			case corev1.ResourceMemory:
				if !withinBounds(&quantity, maxMemory) {
					return fmt.Errorf("memory must be positive and at most 8Gi")
				}
			default:
				return fmt.Errorf("resource %q cannot be overridden", name)
			}
		}
	}
	return nil
}

func resourceBounds(resources *corev1.ResourceRequirements) error {
	for _, list := range []corev1.ResourceList{resources.Requests, resources.Limits} {
		for name, quantity := range list {
			switch name {
			case corev1.ResourceCPU:
				if !withinBounds(&quantity, maxCPU) {
					return fmt.Errorf("CPU must be positive and at most 4 cores")
				}
			case corev1.ResourceMemory:
				if !withinBounds(&quantity, maxMemory) {
					return fmt.Errorf("memory must be positive and at most 8Gi")
				}
			}
		}
	}
	return nil
}

type Advisory struct {
	Decoder admission.Decoder
}

func (a Advisory) Handle(_ context.Context, req admission.Request) admission.Response {
	kennel := &agentfarmv1alpha1.Kennel{}
	if err := a.Decoder.Decode(req, kennel); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	if kennel.Spec.GitRef != "" && kennel.Spec.RepoURL == "" {
		return admission.Denied("gitRef requires repoURL")
	}
	if req.Operation == admissionv1.Create && kennel.Spec.ShutdownTime != nil && !kennel.Spec.ShutdownTime.After(time.Now()) {
		return admission.Denied("shutdownTime must be in the future on create")
	}
	return admission.Allowed("")
}
