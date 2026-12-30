package controller

import (
	"context"
	"testing"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type staticPresetsStore map[string]string

func (s staticPresetsStore) Resolve(_ context.Context, ids []string) (map[string]string, error) {
	out := make(map[string]string, len(ids))
	for _, id := range ids {
		if v, ok := s[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

func TestKennelProvisionsSandboxWithOverridesAndPresets(t *testing.T) {
	ctx := t.Context()
	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	overrideImage := "registry.example.org/agent:v2"
	wsSize := resource.MustParse("15Gi")
	shmSize := resource.MustParse("1Gi")
	template := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "dev", Namespace: TemplateNamespace},
		Spec: extensionsv1beta1.SandboxTemplateSpec{
			SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
				PodTemplate: sandboxv1beta1.PodTemplate{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{
							Name:  "agent",
							Image: "registry.example.org/agent:v1",
							Env: []corev1.EnvVar{
								{Name: "KEEP", Value: "1"},
								{Name: "OVERRIDE", Value: "old"},
							},
						}},
					},
				},
				VolumeClaimTemplates: []sandboxv1beta1.PersistentVolumeClaimTemplate{{
					EmbeddedObjectMetadata: sandboxv1beta1.EmbeddedObjectMetadata{Name: "workspace"},
					Spec: corev1.PersistentVolumeClaimSpec{
						Resources: corev1.VolumeResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
						},
					},
				}},
			},
		},
	}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:     user.Spec.Subject,
			Profile:   "dev",
			RequestID: "req-42",
			Presets:   []string{"go-dev"},
			Overrides: agentfarmv1alpha1.OverridesSpec{
				Image:     &overrideImage,
				Command:   []string{"/bin/sh"},
				Args:      []string{"-c", "sleep infinity"},
				Env:       map[string]string{"OVERRIDE": "new", "ADDED": "yes"},
				Ports:     []int32{8080},
				Workspace: &wsSize,
				ShmSize:   &shmSize,
			},
		},
	}
	c := testClient(t, user, llmNS, template, kennel)
	r := &KennelReconciler{
		Client:                  c,
		EnableProvisioning:      true,
		EnableCiliumEgressLabel: true,
		Presets:                 staticPresetsStore{"go-dev": "preset-body"},
	}

	reconcileAndRead(t, ctx, r, c, kennel)
	if kennel.Status.Phase != agentfarmv1alpha1.KennelPhaseProvisioning {
		t.Fatalf("expected Provisioning phase, got %s", kennel.Status.Phase)
	}
	if kennel.Status.PresetsConfigMapRef == nil || kennel.Status.PresetsConfigMapRef.Name != "work-presets" {
		t.Fatalf("unexpected PresetsConfigMapRef: %+v", kennel.Status.PresetsConfigMapRef)
	}
	sb := &sandboxv1beta1.Sandbox{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), sb); err != nil {
		t.Fatal(err)
	}
	if !controlledBy(sb, kennel, "Kennel") {
		t.Fatal("Sandbox not owned by Kennel")
	}
	if sb.Spec.ShutdownTime != nil || sb.Spec.ShutdownPolicy != nil {
		t.Fatal("KennelReconciler must not set shutdownTime or shutdownPolicy on upstream Sandbox")
	}
	if sb.Spec.FailedPodPolicy != sandboxv1beta1.FailedPodPolicyRecreate {
		t.Fatalf("expected FailedPodPolicy Recreate, got %s", sb.Spec.FailedPodPolicy)
	}
	if sb.Spec.PodTemplate.ObjectMeta.Labels[SandboxEgressLabel] != "fqdn" {
		t.Fatalf("expected Cilium egress label on pod template: %v", sb.Spec.PodTemplate.ObjectMeta.Labels)
	}
	container := sb.Spec.PodTemplate.Spec.Containers[0]
	if container.Image != overrideImage || len(container.Command) != 1 || container.Command[0] != "/bin/sh" {
		t.Fatalf("overrides not applied: image=%q cmd=%v", container.Image, container.Command)
	}
	if got := sb.Spec.VolumeClaimTemplates[0].Spec.Resources.Requests[corev1.ResourceStorage]; !got.Equal(wsSize) {
		t.Fatalf("workspace override not applied: %v", got)
	}

	// Simulate Sandbox becoming Ready with ServiceFQDN.
	sb.Status.ServiceFQDN = "work.u-test.svc.cluster.local"
	sb.Status.Conditions = []metav1.Condition{{
		Type: sandboxv1beta1.SandboxConditionReady.String(), Status: metav1.ConditionTrue,
		ObservedGeneration: sb.Generation, Reason: "DependenciesReady",
	}}
	if err := c.Status().Update(ctx, sb); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	if kennel.Status.Phase != agentfarmv1alpha1.KennelPhaseReady || !meta.IsStatusConditionTrue(kennel.Status.Conditions, "Ready") {
		t.Fatalf("expected Kennel Ready, got phase=%s conds=%+v", kennel.Status.Phase, kennel.Status.Conditions)
	}
	if kennel.Status.APIURL != "http://work.u-test.svc.cluster.local" {
		t.Fatalf("unexpected APIURL: %q", kennel.Status.APIURL)
	}

	// Suspend propagates OperatingMode=Suspended and phase=Suspended.
	kennel.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeSuspended
	if err := c.Update(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	if kennel.Status.Phase != agentfarmv1alpha1.KennelPhaseSuspended {
		t.Fatalf("expected Suspended phase, got %s", kennel.Status.Phase)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(sb), sb); err != nil {
		t.Fatal(err)
	}
	if sb.Spec.OperatingMode != sandboxv1beta1.SandboxOperatingModeSuspended {
		t.Fatalf("expected upstream Sandbox Suspended, got %s", sb.Spec.OperatingMode)
	}

	// Clearing presets removes the presets ConfigMap.
	kennel.Spec.Presets = nil
	if err := c.Update(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	reconcileAndRead(t, ctx, r, c, kennel)
	if err := c.Get(ctx, client.ObjectKey{Namespace: kennel.Namespace, Name: "work-presets"}, &corev1.ConfigMap{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected presets ConfigMap to be deleted, got %v", err)
	}
}
