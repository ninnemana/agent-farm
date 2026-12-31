package controlplane

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func newProfileTestClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := extensionsv1beta1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme extensionsv1beta1: %v", err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func makeTemplate(ns, name string, runtimeClass *string, desc string, containers []corev1.Container) *extensionsv1beta1.SandboxTemplate {
	var ann map[string]string
	if desc != "" {
		ann = map[string]string{"agentfarm.dev/description": desc}
	}
	return &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:   ns,
			Name:        name,
			Annotations: ann,
		},
		Spec: extensionsv1beta1.SandboxTemplateSpec{
			SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
				PodTemplate: sandboxv1beta1.PodTemplate{
					Spec: corev1.PodSpec{
						RuntimeClassName: runtimeClass,
						Containers:       containers,
					},
				},
			},
		},
	}
}

func TestService_ListProfiles(t *testing.T) {
	ctx := context.Background()
	gvisor := "gvisor"
	kata := "kata"
	runc := "runc"

	validLimits := makeTemplate(TemplateNamespace, "terminal", &gvisor, "General engineering sandbox", []corev1.Container{
		{
			Name:  "agent",
			Image: "registry.example.org/terminal:1",
			Ports: []corev1.ContainerPort{{ContainerPort: 8080}},
			Resources: corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				},
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				},
			},
		},
	})
	validRequestsFallback := makeTemplate(TemplateNamespace, "claude-swe", &kata, "Coding agent", []corev1.Container{
		{
			Name:  "agent",
			Image: "registry.example.org/claude:1",
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("500m"),
					corev1.ResourceMemory: resource.MustParse("1Gi"),
				},
			},
		},
	})
	validDefaults := makeTemplate(TemplateNamespace, "minimal", &gvisor, "", []corev1.Container{
		{Name: "agent", Image: "registry.example.org/minimal:1"},
	})
	invalidNilRuntime := makeTemplate(TemplateNamespace, "bad-nil-runtime", nil, "invalid", []corev1.Container{
		{Name: "agent", Image: "registry.example.org/x:1"},
	})
	invalidRunc := makeTemplate(TemplateNamespace, "bad-runc", &runc, "invalid", []corev1.Container{
		{Name: "agent", Image: "registry.example.org/x:1"},
	})
	invalidNoContainers := makeTemplate(TemplateNamespace, "bad-empty", &gvisor, "invalid", nil)
	wrongNamespace := makeTemplate("other-ns", "aaa-other", &gvisor, "wrong ns", []corev1.Container{
		{Name: "agent", Image: "registry.example.org/x:1"},
	})

	cl := newProfileTestClient(t,
		validLimits,
		validRequestsFallback,
		validDefaults,
		invalidNilRuntime,
		invalidRunc,
		invalidNoContainers,
		wrongNamespace,
	)
	svc := &Service{Client: cl}

	profiles, err := svc.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles failed: %v", err)
	}
	if len(profiles) != 3 {
		t.Fatalf("got %d profiles (%+v), want 3", len(profiles), profiles)
	}

	// Sorted alphabetically: claude-swe, minimal, terminal.
	want := []ProfileSummary{
		{
			Name:          "claude-swe",
			Description:   "Coding agent",
			DefaultCPU:    "500m",
			DefaultMemory: "1Gi",
			DefaultPort:   7681,
		},
		{
			Name:          "minimal",
			Description:   "",
			DefaultCPU:    "4",
			DefaultMemory: "8Gi",
			DefaultPort:   7681,
		},
		{
			Name:          "terminal",
			Description:   "General engineering sandbox",
			DefaultCPU:    "2",
			DefaultMemory: "4Gi",
			DefaultPort:   8080,
		},
	}
	for i := range want {
		if profiles[i] != want[i] {
			t.Fatalf("profiles[%d] = %+v, want %+v", i, profiles[i], want[i])
		}
	}
}

func TestService_ListProfiles_EmptyAndUninitialized(t *testing.T) {
	ctx := context.Background()
	var nilSvc *Service
	if _, err := nilSvc.ListProfiles(ctx); err == nil {
		t.Fatal("expected error for nil service")
	}

	cl := newProfileTestClient(t)
	svc := &Service{Client: cl}
	profiles, err := svc.ListProfiles(ctx)
	if err != nil {
		t.Fatalf("ListProfiles empty failed: %v", err)
	}
	if profiles == nil || len(profiles) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", profiles)
	}
}
