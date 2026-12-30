package operator

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/controller"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
)

func startManager(t *testing.T, withWebhook bool, ciliumCRD string) (context.Context, client.Reader, client.Client, *rest.Config) {
	t.Helper()
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run the manager integration test")
	}
	upstream, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/agent-sandbox").Output()
	if err != nil {
		t.Fatalf("locate pinned upstream CRDs: %v", err)
	}
	crdDir := filepath.Join(strings.TrimSpace(string(upstream)), "k8s", "crds")
	environment := &envtest.Environment{
		BinaryAssetsDirectory: assets,
		CRDDirectoryPaths: []string{
			filepath.Join("..", "..", "config", "crd", "bases"),
			filepath.Join(crdDir, "agents.x-k8s.io_sandboxes.yaml"),
			filepath.Join(crdDir, "extensions.agents.x-k8s.io_sandboxtemplates.yaml"),
		},
		ErrorIfCRDPathMissing: true,
	}
	if ciliumCRD != "" {
		environment.CRDDirectoryPaths = append(environment.CRDDirectoryPaths, ciliumCRD)
	}
	if withWebhook {
		environment.WebhookInstallOptions.Paths = []string{filepath.Join("..", "..", "config", "webhook", "manifests.yaml")}
	}
	cfg, err := environment.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Error(err)
		}
	})
	options := Options{MetricsBindAddress: "0", HealthProbeBindAddress: "0"}
	// Each test starts a manager with the production controller names in the same process.
	skipNameValidation := true
	options.controllerOptions.SkipNameValidation = &skipNameValidation
	if ciliumCRD != "" {
		options.CiliumEgressHosts = []string{"github.com"}
	}
	if withWebhook {
		serving := environment.WebhookInstallOptions
		options.Webhook = &webhook.Options{Host: serving.LocalServingHost, Port: serving.LocalServingPort, CertDir: serving.LocalServingCertDir}
		options.AllowedImagePrefixes = []string{"example.org/"}
		options.OperatorUsername = "admin"
	}
	mgr, err := NewManager(cfg, options)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("manager exited: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("manager did not shut down")
		}
	})
	if withWebhook {
		check := mgr.GetWebhookServer().StartedChecker()
		await(t, ctx, func(context.Context) (bool, error) { return check(nil) == nil, nil })
	}
	return ctx, mgr.GetAPIReader(), mgr.GetClient(), cfg
}

func TestManagerReconcilesUserAndTemplateWatch(t *testing.T) {
	ctx, c, write, _ := startManager(t, false, "")
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: "u-ca978112ca1bbdcafac231b39a23dc4d"},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "a", Email: "test@example.org"},
	}
	if err := write.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		quota := &corev1.ResourceQuota{}
		err := c.Get(ctx, client.ObjectKey{Namespace: user.Name, Name: "agentfarm-quota"}, quota)
		return err == nil, client.IgnoreNotFound(err)
	})

	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: "work"},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "test-profile", DeletionPolicy: agentfarmv1alpha1.DeletionPolicyRetain},
	}
	if err := write.Create(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	awaitReason := func(want string) {
		t.Helper()
		await(t, ctx, func(ctx context.Context) (bool, error) {
			if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); err != nil {
				return false, err
			}
			ready := meta.FindStatusCondition(kennel.Status.Conditions, "Ready")
			return ready != nil && ready.Reason == want, nil
		})
	}
	awaitReason("TemplateNotFound")
	if err := write.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: controller.TemplateNamespace}}); err != nil {
		t.Fatal(err)
	}
	template := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Namespace: controller.TemplateNamespace, Name: kennel.Spec.Profile},
		Spec: extensionsv1beta1.SandboxTemplateSpec{SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
			PodTemplate: sandboxv1beta1.PodTemplate{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "agent", Image: "example.org/agent:1"}}}},
		}},
	}
	if err := write.Create(ctx, template); err != nil {
		t.Fatal(err)
	}
	// Retain disables the TTL timer and this timeout is shorter than the dependency retry interval.
	awaitReason("ProvisioningNotConfigured")
	if err := c.Get(ctx, client.ObjectKeyFromObject(kennel), &sandboxv1beta1.Sandbox{}); !apierrors.IsNotFound(err) {
		t.Fatalf("expected no Sandbox before guardrails are wired, got %v", err)
	}
}

func TestManagerServesKennelAdmission(t *testing.T) {
	ctx, reader, admin, cfg := startManager(t, true, "")
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: "u-ca978112ca1bbdcafac231b39a23dc4d"},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "a", Email: "test@example.org"},
	}
	if err := admin.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, client.ObjectKey{Name: user.Name}, &corev1.Namespace{})
		return err == nil, client.IgnoreNotFound(err)
	})
	if err := admin.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: controller.TemplateNamespace}}); err != nil {
		t.Fatal(err)
	}
	runtimeClass := "gvisor"
	template := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Namespace: controller.TemplateNamespace, Name: "test-profile"},
		Spec: extensionsv1beta1.SandboxTemplateSpec{SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
			PodTemplate: sandboxv1beta1.PodTemplate{Spec: corev1.PodSpec{
				RuntimeClassName: &runtimeClass,
				Containers:       []corev1.Container{{Name: "agent", Image: "example.org/agent:1"}},
			}},
		}},
	}
	if err := admin.Create(ctx, template); err != nil {
		t.Fatal(err)
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{rbacv1.AddToScheme, agentfarmv1alpha1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	rbac, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	role := &rbacv1.Role{ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: "test-tenant"}, Rules: []rbacv1.PolicyRule{{
		APIGroups: []string{agentfarmv1alpha1.GroupVersion.Group}, Resources: []string{"kennels"}, Verbs: []string{"create", "update"},
	}}}
	binding := &rbacv1.RoleBinding{
		ObjectMeta: role.ObjectMeta,
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: role.Name},
		Subjects:   []rbacv1.Subject{{APIGroup: rbacv1.GroupName, Kind: "User", Name: user.Spec.Subject}},
	}
	for _, obj := range []client.Object{role, binding} {
		if err := rbac.Create(ctx, obj); err != nil {
			t.Fatal(err)
		}
	}
	tenantConfig := rest.CopyConfig(cfg)
	tenantConfig.Impersonate = rest.ImpersonationConfig{UserName: user.Spec.Subject}
	tenant, err := client.New(tenantConfig, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Namespace: user.Name, Name: "work"},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: template.Name, DeletionPolicy: agentfarmv1alpha1.DeletionPolicyRetain},
	}
	create := func(k *agentfarmv1alpha1.Kennel) error { return tenant.Create(ctx, k, client.DryRunAll) }
	await(t, ctx, func(context.Context) (bool, error) {
		err := create(kennel.DeepCopy())
		if apierrors.IsForbidden(err) {
			return false, nil // Wait for the API server's RBAC informer to observe the binding.
		}
		return err == nil, err
	})
	wrongOwner := kennel.DeepCopy()
	wrongOwner.Spec.Owner = "b"
	if err := create(wrongOwner); err == nil || !strings.Contains(err.Error(), "security.kennel.agentfarm.dev") {
		t.Fatalf("expected security webhook to reject the wrong owner, got %v", err)
	}
	past := metav1.NewTime(time.Now().Add(-time.Hour))
	pastCreate := kennel.DeepCopy()
	pastCreate.Spec.ShutdownTime = &past
	if err := create(pastCreate); err == nil || !strings.Contains(err.Error(), "advisory.kennel.agentfarm.dev") {
		t.Fatalf("expected advisory webhook to reject a past create deadline, got %v", err)
	}
	if err := tenant.Create(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	// Verify KennelReconciler can add KennelFinalizer through the live fail-closed security webhook.
	await(t, ctx, func(ctx context.Context) (bool, error) {
		if err := reader.Get(ctx, client.ObjectKeyFromObject(kennel), kennel); err != nil {
			return false, err
		}
		for _, f := range kennel.Finalizers {
			if f == controller.KennelFinalizer {
				return true, nil
			}
		}
		return false, nil
	})
	kennel.Spec.ShutdownTime = &past
	if err := tenant.Update(ctx, kennel, client.DryRunAll); err != nil {
		t.Fatalf("expected an update with a past deadline to be admitted, got %v", err)
	}
	// Verify KennelReconciler can also remove KennelFinalizer on deletion through the live webhook.
	if err := admin.Delete(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		err := reader.Get(ctx, client.ObjectKeyFromObject(kennel), kennel)
		return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
	})
}

func TestManagerReconcilesCiliumPolicy(t *testing.T) {
	crd := os.Getenv("CILIUM_CRD_PATH")
	if crd == "" {
		t.Skip("set CILIUM_CRD_PATH to the CiliumNetworkPolicy CRD YAML")
	}
	ctx, reader, write, _ := startManager(t, false, crd)
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: "u-ca978112ca1bbdcafac231b39a23dc4d"},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "a", Email: "test@example.org"},
	}
	if err := write.Create(ctx, user); err != nil {
		t.Fatal(err)
	}
	policy := &unstructured.Unstructured{}
	policy.SetGroupVersionKind(schema.GroupVersionKind{Group: "cilium.io", Version: "v2", Kind: "CiliumNetworkPolicy"})
	key := client.ObjectKey{Namespace: user.Name, Name: "agentfarm-sandbox-fqdn"}
	await(t, ctx, func(ctx context.Context) (bool, error) {
		if err := reader.Get(ctx, key, policy); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		return true, nil
	})
	owner := metav1.GetControllerOf(policy)
	if owner == nil || owner.UID != user.UID {
		t.Fatalf("expected User ownership, got %v", owner)
	}
	if err := write.Delete(ctx, policy); err != nil {
		t.Fatal(err)
	}
	previousUID := policy.GetUID()
	await(t, ctx, func(ctx context.Context) (bool, error) {
		if err := reader.Get(ctx, key, policy); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		return policy.GetUID() != previousUID, nil
	})
}

func await(t *testing.T, ctx context.Context, check wait.ConditionWithContextFunc) {
	t.Helper()
	if err := wait.PollUntilContextTimeout(ctx, 100*time.Millisecond, 10*time.Second, true, check); err != nil {
		t.Fatal(err)
	}
}
