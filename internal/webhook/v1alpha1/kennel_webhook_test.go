package v1alpha1

import (
	"encoding/json"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/controller"
	"github.com/agent-farm/agent-farm/internal/identity"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"
)

func TestSecurity(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{agentfarmv1alpha1.AddToScheme, extensionsv1beta1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	const subject = "demo-subject"
	ns := identity.NamespaceForSubject(subject)
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: subject, Profile: "profile"},
	}
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: ns}, Spec: agentfarmv1alpha1.UserSpec{Subject: subject},
	}
	runtimeClass := "gvisor"
	template := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: kennel.Spec.Profile, Namespace: controller.TemplateNamespace},
		Spec: extensionsv1beta1.SandboxTemplateSpec{SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
			PodTemplate: sandboxv1beta1.PodTemplate{Spec: corev1.PodSpec{
				RuntimeClassName: &runtimeClass, Containers: []corev1.Container{{Name: "agent", Image: "registry.example.org/agent:1"}},
			}},
		}},
	}
	cases := []struct {
		name   string
		edit   func(*agentfarmv1alpha1.Kennel, *extensionsv1beta1.SandboxTemplate)
		allow  bool
		update bool
	}{
		{name: "valid", allow: true},
		{name: "wrong owner", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) { k.Spec.Owner = "different" }},
		{name: "wrong namespace", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) { k.Namespace = "another" }},
		{name: "missing profile", edit: func(_ *agentfarmv1alpha1.Kennel, p *extensionsv1beta1.SandboxTemplate) { p.Name = "another" }},
		{name: "template runtime", edit: func(_ *agentfarmv1alpha1.Kennel, p *extensionsv1beta1.SandboxTemplate) {
			p.Spec.PodTemplate.Spec.RuntimeClassName = nil
		}},
		{name: "sidecar image", edit: func(_ *agentfarmv1alpha1.Kennel, p *extensionsv1beta1.SandboxTemplate) {
			p.Spec.PodTemplate.Spec.InitContainers = []corev1.Container{{Image: "registry.example.org.other/agent:1"}}
		}},
		{name: "override CPU", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Spec.Overrides.Resources = &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("4100m")}}
		}},
		{name: "override extended GPU resource", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Spec.Overrides.Resources = &corev1.ResourceRequirements{Limits: corev1.ResourceList{"nvidia.com/gpu": resource.MustParse("1")}}
		}},
		{name: "override ephemeral-storage resource", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Spec.Overrides.Resources = &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceEphemeralStorage: resource.MustParse("100Gi")}}
		}},
		{name: "override image path traversal", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			img := "registry.example.org/../evil/agent:1"
			k.Spec.Overrides.Image = &img
		}},
		{name: "override image whitespace", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			img := "registry.example.org/agent:1 extra"
			k.Spec.Overrides.Image = &img
		}},
		{name: "reserved env", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Spec.Overrides.Env = map[string]string{"AGENTFARM_TEST": "value"}
		}},
		{name: "finalizer injection", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Finalizers = []string{"other.example.org/block"}
		}},
		{name: "force annotation on create", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Annotations = map[string]string{controller.ForceAnnotation: "true"}
		}},
		{name: "force annotation on update", update: true, edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Annotations = map[string]string{controller.ForceAnnotation: "true"}
		}},
		{name: "force annotation on expiry-only update", update: true, edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Spec.DeletionPolicy = agentfarmv1alpha1.DeletionPolicyRetain
			k.Annotations = map[string]string{controller.ForceAnnotation: "true"}
		}},
		{name: "unconfigured MCP authorization", edit: func(k *agentfarmv1alpha1.Kennel, _ *extensionsv1beta1.SandboxTemplate) {
			k.Spec.GatewayMCP.Servers = []string{"mcp"}
		}},
		{name: "retain when profile is missing", update: true, allow: true, edit: func(k *agentfarmv1alpha1.Kennel, p *extensionsv1beta1.SandboxTemplate) {
			k.Spec.DeletionPolicy = agentfarmv1alpha1.DeletionPolicyRetain
			p.Name = "another"
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, p := kennel.DeepCopy(), template.DeepCopy()
			if tc.edit != nil {
				tc.edit(k, p)
			}
			reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(p, user).Build()
			h := Security{Reader: reader, Decoder: admission.NewDecoder(scheme), AllowedImagePrefixes: []string{"registry.example.org/"}}
			req := request(t, k)
			if tc.update {
				req.Operation = admissionv1.Update
				req.OldObject = request(t, kennel).Object
			}
			if response := h.Handle(t.Context(), req); response.Allowed != tc.allow {
				t.Fatalf("Allowed = %v, want %v (result: %+v)", response.Allowed, tc.allow, response.Result)
			}
		})
	}
}

func TestSecurityGatewayMCPAuthorization(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{agentfarmv1alpha1.AddToScheme, extensionsv1beta1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	const subject = "demo-subject"
	ns := identity.NamespaceForSubject(subject)
	user := &agentfarmv1alpha1.User{ObjectMeta: metav1.ObjectMeta{Name: ns}, Spec: agentfarmv1alpha1.UserSpec{Subject: subject}}
	runtimeClass := "gvisor"
	template := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "profile", Namespace: controller.TemplateNamespace},
		Spec: extensionsv1beta1.SandboxTemplateSpec{SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
			PodTemplate: sandboxv1beta1.PodTemplate{Spec: corev1.PodSpec{
				RuntimeClassName: &runtimeClass, Containers: []corev1.Container{{Name: "agent", Image: "registry.example.org/agent:1"}},
			}},
		}},
	}
	reader := fake.NewClientBuilder().WithScheme(scheme).WithObjects(template, user).Build()
	h := Security{
		Reader:               reader,
		Decoder:              admission.NewDecoder(scheme),
		AllowedImagePrefixes: []string{"registry.example.org/"},
		GatewayMCPRoles:      map[string][]string{"github": {"eng", "platform"}},
	}
	for _, tc := range []struct {
		name    string
		servers []string
		groups  []string
		allow   bool
	}{
		{"authorized", []string{"github"}, []string{"eng"}, true},
		{"unauthorized group", []string{"github"}, []string{"sales"}, false},
		{"unknown server", []string{"secret-mcp"}, []string{"eng"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			k := &agentfarmv1alpha1.Kennel{
				ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: ns},
				Spec:       agentfarmv1alpha1.KennelSpec{Owner: subject, Profile: "profile", GatewayMCP: agentfarmv1alpha1.GatewayMCPSpec{Servers: tc.servers}},
			}
			req := request(t, k)
			req.UserInfo.Groups = tc.groups
			if resp := h.Handle(t.Context(), req); resp.Allowed != tc.allow {
				t.Fatalf("Allowed = %v, want %v (result: %+v)", resp.Allowed, tc.allow, resp.Result)
			}
		})
	}
}

func TestAdvisoryShutdownTime(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	past := metav1.NewTime(time.Now().Add(-time.Hour))
	kennel := &agentfarmv1alpha1.Kennel{Spec: agentfarmv1alpha1.KennelSpec{ShutdownTime: &past}}
	h := Advisory{Decoder: admission.NewDecoder(scheme)}
	req := request(t, kennel)
	if h.Handle(t.Context(), req).Allowed {
		t.Fatal("admitted past shutdownTime on create")
	}
	req.Operation = admissionv1.Update
	if !h.Handle(t.Context(), req).Allowed {
		t.Fatal("rejected past shutdownTime on update")
	}
}

func TestSecurityOperatorFinalizerUpdate(t *testing.T) {
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{agentfarmv1alpha1.AddToScheme, extensionsv1beta1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	const (
		subject = "demo-subject"
		opUser  = "system:serviceaccount:agent-sandbox-system:kennel-operator-controller-manager"
	)
	ns := identity.NamespaceForSubject(subject)
	oldKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: subject, Profile: "profile"},
	}
	h := Security{
		Reader:               fake.NewClientBuilder().WithScheme(scheme).Build(),
		Decoder:              admission.NewDecoder(scheme),
		AllowedImagePrefixes: []string{"registry.example.org/"},
		OperatorUsername:     opUser,
	}

	makeUpdate := func(user string, oldObj, newObj *agentfarmv1alpha1.Kennel) admission.Request {
		req := request(t, newObj)
		req.Operation = admissionv1.Update
		req.UserInfo.Username = user
		req.OldObject = request(t, oldObj).Object
		return req
	}

	// Operator adding KennelFinalizer -> allowed.
	withFin := oldKennel.DeepCopy()
	withFin.Finalizers = []string{controller.KennelFinalizer}
	if resp := h.Handle(t.Context(), makeUpdate(opUser, oldKennel, withFin)); !resp.Allowed {
		t.Fatalf("expected operator adding KennelFinalizer to be allowed, got %+v", resp.Result)
	}

	// Operator removing KennelFinalizer -> allowed.
	if resp := h.Handle(t.Context(), makeUpdate(opUser, withFin, oldKennel)); !resp.Allowed {
		t.Fatalf("expected operator removing KennelFinalizer to be allowed, got %+v", resp.Result)
	}

	// Operator mutating Spec alongside finalizer -> denied.
	mutatedSpec := withFin.DeepCopy()
	mutatedSpec.Spec.Profile = "other"
	if resp := h.Handle(t.Context(), makeUpdate(opUser, oldKennel, mutatedSpec)); resp.Allowed {
		t.Fatal("operator mutating spec must be denied")
	}

	// Operator injecting foreign finalizer -> denied.
	foreignFin := oldKennel.DeepCopy()
	foreignFin.Finalizers = []string{"other.example.org/block"}
	if resp := h.Handle(t.Context(), makeUpdate(opUser, oldKennel, foreignFin)); resp.Allowed {
		t.Fatal("operator adding non-KennelFinalizer must be denied")
	}

	// Operator performing Create -> denied.
	createReq := request(t, oldKennel)
	createReq.UserInfo.Username = opUser
	if resp := h.Handle(t.Context(), createReq); resp.Allowed {
		t.Fatal("operator creating Kennel must be denied")
	}

	// Different system ServiceAccount adding KennelFinalizer -> denied.
	otherSA := "system:serviceaccount:default:default"
	if resp := h.Handle(t.Context(), makeUpdate(otherSA, oldKennel, withFin)); resp.Allowed {
		t.Fatal("non-operator system ServiceAccount must be denied")
	}
}

func request(t *testing.T, kennel *agentfarmv1alpha1.Kennel) admission.Request {
	t.Helper()
	raw, err := json.Marshal(kennel)
	if err != nil {
		t.Fatal(err)
	}
	return admission.Request{AdmissionRequest: admissionv1.AdmissionRequest{
		Operation: admissionv1.Create, Namespace: kennel.Namespace,
		UserInfo: authenticationv1.UserInfo{Username: "demo-subject"},
		Object:   runtime.RawExtension{Raw: raw},
	}}
}
