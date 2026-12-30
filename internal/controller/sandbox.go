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
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

const (
	// GatewayKeyVolumeName mounts the gateway-key Secret into the sandbox pod.
	GatewayKeyVolumeName = "agentfarm-gateway-key"
	// CredentialsVolumeName mounts the synced MCP credentials Secret into the sandbox pod.
	CredentialsVolumeName = "agentfarm-credentials"
	// PresetsVolumeName mounts the resolved presets ConfigMap into the sandbox pod.
	PresetsVolumeName = "agentfarm-presets"
	// ShmVolumeName is the shared memory emptyDir volume managed via overrides.shmSize.
	ShmVolumeName = "dshm"

	// GatewayKeyMountPath is where the raw gateway key is mounted read-only.
	GatewayKeyMountPath = "/var/run/secrets/agentfarm/gateway-key"
	// CredentialsMountPath is where the synced MCP credentials are mounted read-only.
	CredentialsMountPath = "/var/run/secrets/agentfarm/credentials"
	// PresetsMountPath is where resolved presets are mounted read-only.
	PresetsMountPath = "/etc/agentfarm/presets"
	// ShmMountPath is the mount path for /dev/shm when overrides.shmSize is set.
	ShmMountPath = "/dev/shm"
)

var errSandboxOwnership = errors.New("sandbox is not controlled by this Kennel")

// +kubebuilder:rbac:groups=agents.x-k8s.io,resources=sandboxes,verbs=get;list;watch;create;patch;delete
// +kubebuilder:rbac:groups=control-plane.agentfarm.dev,resources=kennels/finalizers,verbs=update

func (r *KennelReconciler) reconcileSandbox(
	ctx context.Context,
	kennel *agentfarmv1alpha1.Kennel,
	template *extensionsv1beta1.SandboxTemplate,
) (*sandboxv1beta1.Sandbox, error) {
	existing := &sandboxv1beta1.Sandbox{}
	key := client.ObjectKeyFromObject(kennel)
	err := r.Get(ctx, key, existing)
	create := apierrors.IsNotFound(err)
	if err != nil && !create {
		return nil, fmt.Errorf("get Sandbox %s: %w", key, err)
	}
	if !create && !controlledBy(existing, kennel, "Kennel") {
		return nil, fmt.Errorf("%s: %w", key, errSandboxOwnership)
	}
	if !create && !existing.DeletionTimestamp.IsZero() {
		return existing, nil
	}

	desired := r.buildDesiredSandbox(kennel, template)
	if err := controllerutil.SetControllerReference(kennel, desired, r.Scheme(), controllerutil.WithBlockOwnerDeletion(true)); err != nil {
		return nil, fmt.Errorf("set Sandbox owner reference: %w", err)
	}

	if create {
		if err := r.Create(ctx, desired); err != nil {
			return nil, fmt.Errorf("create Sandbox %s: %w", key, err)
		}
		return desired, nil
	}

	before := existing.DeepCopy()
	// volumeClaimTemplates is immutable on an existing Sandbox.
	desired.Spec.VolumeClaimTemplates = existing.Spec.VolumeClaimTemplates
	existing.Labels = mergeStringMaps(existing.Labels, desired.Labels)
	existing.Annotations = mergeStringMaps(existing.Annotations, desired.Annotations)
	existing.OwnerReferences = desired.OwnerReferences
	existing.Spec = desired.Spec

	if !apiequality.Semantic.DeepEqual(before, existing) {
		if err := r.Patch(ctx, existing, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return nil, fmt.Errorf("patch Sandbox %s: %w", key, err)
		}
	}
	return existing, nil
}

func (r *KennelReconciler) buildDesiredSandbox(
	kennel *agentfarmv1alpha1.Kennel,
	template *extensionsv1beta1.SandboxTemplate,
) *sandboxv1beta1.Sandbox {
	blueprint := template.Spec.SandboxBlueprint.DeepCopy()
	if blueprint.PodTemplate.ObjectMeta.Labels == nil {
		blueprint.PodTemplate.ObjectMeta.Labels = map[string]string{}
	}
	if blueprint.PodTemplate.ObjectMeta.Annotations == nil {
		blueprint.PodTemplate.ObjectMeta.Annotations = map[string]string{}
	}

	blueprint.PodTemplate.ObjectMeta.Labels[managedByLabel] = "kennel-operator"
	blueprint.PodTemplate.ObjectMeta.Labels[kennelNameLabel] = kennel.Name
	if r.EnableCiliumEgressLabel {
		blueprint.PodTemplate.ObjectMeta.Labels[SandboxEgressLabel] = "fqdn"
	}
	if kennel.Spec.RequestID != "" {
		blueprint.PodTemplate.ObjectMeta.Annotations[RequestIDAnnotation] = kennel.Spec.RequestID
	}

	applyOverrides(blueprint, kennel.Spec.Overrides)

	if len(blueprint.PodTemplate.Spec.Containers) > 0 {
		podSpec := &blueprint.PodTemplate.Spec
		container := &podSpec.Containers[0]
		if kennel.Status.GatewayKeySecretRef != nil && kennel.Status.GatewayKeySecretRef.Name != "" {
			attachSecretVolume(podSpec, container, GatewayKeyVolumeName, kennel.Status.GatewayKeySecretRef.Name, GatewayKeyMountPath)
		}
		if kennel.Status.CredentialsSecretRef != nil && kennel.Status.CredentialsSecretRef.Name != "" {
			attachSecretVolume(podSpec, container, CredentialsVolumeName, kennel.Status.CredentialsSecretRef.Name, CredentialsMountPath)
		}
		if kennel.Status.PresetsConfigMapRef != nil && kennel.Status.PresetsConfigMapRef.Name != "" {
			attachConfigMapVolume(podSpec, container, PresetsVolumeName, kennel.Status.PresetsConfigMapRef.Name, PresetsMountPath)
		}
	}

	failedPolicy := sandboxv1beta1.FailedPodPolicyRecreate
	if kennel.Spec.FailedPodPolicy == agentfarmv1alpha1.FailedPodPolicyRetain {
		failedPolicy = sandboxv1beta1.FailedPodPolicyRetain
	}
	blueprint.FailedPodPolicy = failedPolicy

	operatingMode := sandboxv1beta1.SandboxOperatingModeRunning
	if kennel.Spec.OperatingMode == agentfarmv1alpha1.OperatingModeSuspended {
		operatingMode = sandboxv1beta1.SandboxOperatingModeSuspended
	}

	labels := map[string]string{
		managedByLabel:  "kennel-operator",
		kennelNameLabel: kennel.Name,
	}
	annotations := map[string]string{
		ownerAnnotation: kennel.Spec.Owner,
	}
	if kennel.Spec.RequestID != "" {
		annotations[RequestIDAnnotation] = kennel.Spec.RequestID
	}
	if kennel.Spec.RepoURL != "" {
		annotations["agentfarm.dev/repo-url"] = kennel.Spec.RepoURL
	}
	if kennel.Spec.GitRef != "" {
		annotations["agentfarm.dev/git-ref"] = kennel.Spec.GitRef
	}

	// Never set ShutdownTime or ShutdownPolicy on upstream Sandbox; KennelReconciler owns TTL.
	return &sandboxv1beta1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   kennel.Namespace,
			Name:        kennel.Name,
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: sandboxv1beta1.SandboxSpec{
			SandboxBlueprint: *blueprint,
			OperatingMode:    operatingMode,
		},
	}
}

func applyOverrides(blueprint *sandboxv1beta1.SandboxBlueprint, overrides agentfarmv1alpha1.OverridesSpec) {
	if len(blueprint.PodTemplate.Spec.Containers) == 0 {
		return
	}
	container := &blueprint.PodTemplate.Spec.Containers[0]
	if overrides.Image != nil {
		container.Image = *overrides.Image
	}
	if len(overrides.Command) > 0 {
		container.Command = append([]string(nil), overrides.Command...)
	}
	if len(overrides.Args) > 0 {
		container.Args = append([]string(nil), overrides.Args...)
	}
	if len(overrides.Env) > 0 {
		envIndex := make(map[string]int, len(container.Env))
		for i, ev := range container.Env {
			envIndex[ev.Name] = i
		}
		for k, v := range overrides.Env {
			if idx, exists := envIndex[k]; exists {
				container.Env[idx].Value = v
				container.Env[idx].ValueFrom = nil
			} else {
				container.Env = append(container.Env, corev1.EnvVar{Name: k, Value: v})
			}
		}
	}
	if len(overrides.Ports) > 0 {
		ports := make([]corev1.ContainerPort, 0, len(overrides.Ports))
		for _, p := range overrides.Ports {
			ports = append(ports, corev1.ContainerPort{ContainerPort: p})
		}
		container.Ports = ports
	}
	if overrides.Resources != nil {
		container.Resources = *overrides.Resources.DeepCopy()
	}
	if overrides.Workspace != nil && len(blueprint.VolumeClaimTemplates) > 0 {
		if blueprint.VolumeClaimTemplates[0].Spec.Resources.Requests == nil {
			blueprint.VolumeClaimTemplates[0].Spec.Resources.Requests = corev1.ResourceList{}
		}
		blueprint.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage] = *overrides.Workspace
	}
	if overrides.ShmSize != nil {
		shmQty := *overrides.ShmSize
		setVolume(&blueprint.PodTemplate.Spec, corev1.Volume{
			Name: ShmVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium:    corev1.StorageMediumMemory,
					SizeLimit: &shmQty,
				},
			},
		})
		setVolumeMount(container, corev1.VolumeMount{
			Name:      ShmVolumeName,
			MountPath: ShmMountPath,
		})
	}
}

func attachSecretVolume(podSpec *corev1.PodSpec, container *corev1.Container, volName, secretName, mountPath string) {
	mode := int32(0o400)
	setVolume(podSpec, corev1.Volume{
		Name: volName,
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName:  secretName,
				DefaultMode: &mode,
			},
		},
	})
	setVolumeMount(container, corev1.VolumeMount{
		Name:      volName,
		MountPath: mountPath,
		ReadOnly:  true,
	})
}

func attachConfigMapVolume(podSpec *corev1.PodSpec, container *corev1.Container, volName, cmName, mountPath string) {
	setVolume(podSpec, corev1.Volume{
		Name: volName,
		VolumeSource: corev1.VolumeSource{
			ConfigMap: &corev1.ConfigMapVolumeSource{
				LocalObjectReference: corev1.LocalObjectReference{Name: cmName},
			},
		},
	})
	setVolumeMount(container, corev1.VolumeMount{
		Name:      volName,
		MountPath: mountPath,
		ReadOnly:  true,
	})
}

func setVolume(podSpec *corev1.PodSpec, vol corev1.Volume) {
	for i := range podSpec.Volumes {
		if podSpec.Volumes[i].Name == vol.Name {
			podSpec.Volumes[i] = vol
			return
		}
	}
	podSpec.Volumes = append(podSpec.Volumes, vol)
}

func setVolumeMount(container *corev1.Container, mount corev1.VolumeMount) {
	for i := range container.VolumeMounts {
		if container.VolumeMounts[i].Name == mount.Name {
			container.VolumeMounts[i] = mount
			return
		}
	}
	container.VolumeMounts = append(container.VolumeMounts, mount)
}

func mergeStringMaps(dst, src map[string]string) map[string]string {
	out := make(map[string]string, len(dst)+len(src))
	for k, v := range dst {
		out[k] = v
	}
	for k, v := range src {
		out[k] = v
	}
	return out
}

func sandboxAPIURL(sandbox *sandboxv1beta1.Sandbox) string {
	fqdn := strings.TrimSpace(sandbox.Status.ServiceFQDN)
	if fqdn == "" {
		return ""
	}
	return "http://" + fqdn
}

func sandboxReadyAndSuspended(sandbox *sandboxv1beta1.Sandbox) (ready bool, suspended bool) {
	if !sandbox.DeletionTimestamp.IsZero() {
		return false, false
	}
	if rc := meta.FindStatusCondition(sandbox.Status.Conditions, sandboxv1beta1.SandboxConditionReady.String()); rc != nil &&
		rc.ObservedGeneration == sandbox.Generation && rc.Status == metav1.ConditionTrue {
		ready = true
	}
	if sc := meta.FindStatusCondition(sandbox.Status.Conditions, "Suspended"); sc != nil &&
		sc.ObservedGeneration == sandbox.Generation && sc.Status == metav1.ConditionTrue {
		suspended = true
	}
	return ready, suspended
}

// ensure quantity import stays used cleanly if needed in future helpers.
var _ = resource.MustParse
