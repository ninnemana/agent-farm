//go:build e2e

package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/controller"
	"github.com/agent-farm/agent-farm/internal/identity"
	"github.com/agent-farm/agent-farm/internal/operator"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func newE2EScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme,
		networkingv1.AddToScheme,
		rbacv1.AddToScheme,
		agentfarmv1alpha1.AddToScheme,
		sandboxv1beta1.AddToScheme,
		extensionsv1beta1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatalf("register scheme: %v", err)
		}
	}
	return scheme
}

func fixtureSandboxTemplate(profile string) *extensionsv1beta1.SandboxTemplate {
	allowPrivilegeEscalation := false
	readOnlyRootFS := true
	runAsNonRoot := true
	runAsUser := int64(65532)
	return &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: controller.TemplateNamespace,
			Name:      profile,
		},
		Spec: extensionsv1beta1.SandboxTemplateSpec{
			SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
				PodTemplate: sandboxv1beta1.PodTemplate{
					Spec: corev1.PodSpec{
						SecurityContext: &corev1.PodSecurityContext{
							RunAsNonRoot: &runAsNonRoot,
							RunAsUser:    &runAsUser,
							SeccompProfile: &corev1.SeccompProfile{
								Type: corev1.SeccompProfileTypeRuntimeDefault,
							},
						},
						Containers: []corev1.Container{{
							Name:  "agent",
							Image: "registry.k8s.io/pause:3.10",
							Resources: corev1.ResourceRequirements{
								Requests: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("100m"),
									corev1.ResourceMemory: resource.MustParse("128Mi"),
								},
								Limits: corev1.ResourceList{
									corev1.ResourceCPU:    resource.MustParse("500m"),
									corev1.ResourceMemory: resource.MustParse("512Mi"),
								},
							},
							SecurityContext: &corev1.SecurityContext{
								AllowPrivilegeEscalation: &allowPrivilegeEscalation,
								ReadOnlyRootFilesystem:   &readOnlyRootFS,
								RunAsNonRoot:             &runAsNonRoot,
								RunAsUser:                &runAsUser,
								Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
							},
						}},
					},
				},
			},
		},
	}
}

func ensureNamespace(t *testing.T, ctx context.Context, c client.Client, name string) {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := c.Create(ctx, ns); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatalf("ensure namespace %s: %v", name, err)
	}
}

func ensureSandboxTemplate(t *testing.T, ctx context.Context, c client.Client, profile string) bool {
	t.Helper()
	tmpl := fixtureSandboxTemplate(profile)
	if err := c.Create(ctx, tmpl); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return false
		}
		t.Fatalf("ensure SandboxTemplate %s/%s: %v", controller.TemplateNamespace, profile, err)
	}
	return true
}

func pollUntil(t *testing.T, ctx context.Context, interval, timeout time.Duration, desc string, check wait.ConditionWithContextFunc) {
	t.Helper()
	if err := wait.PollUntilContextTimeout(ctx, interval, timeout, true, check); err != nil {
		t.Fatalf("timed out waiting for %s: %v", desc, err)
	}
}

func patchKennelSpec(
	t *testing.T,
	ctx context.Context,
	reader client.Reader,
	writer client.Client,
	key client.ObjectKey,
	mutate func(*agentfarmv1alpha1.Kennel),
) {
	t.Helper()
	pollUntil(t, ctx, 100*time.Millisecond, 10*time.Second, fmt.Sprintf("patch Kennel %s", key), func(ctx context.Context) (bool, error) {
		current := &agentfarmv1alpha1.Kennel{}
		if err := reader.Get(ctx, key, current); err != nil {
			return false, err
		}
		before := current.DeepCopy()
		mutate(current)
		if err := writer.Patch(ctx, current, client.MergeFrom(before)); err != nil {
			if apierrors.IsConflict(err) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	})
}

func expectedKeyHash(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func startStubSandboxController(t *testing.T, cfg *rest.Config, scheme *runtime.Scheme) {
	t.Helper()
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		LeaderElection:         false,
		HealthProbeBindAddress: "0",
		Metrics:                metricsserver.Options{BindAddress: "0"},
	})
	if err != nil {
		t.Fatalf("create stub sandbox manager: %v", err)
	}
	if err := (&StubSandboxReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		t.Fatalf("register StubSandboxReconciler: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- mgr.Start(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("stub sandbox manager exited with error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("stub sandbox manager did not shut down within 10s")
		}
	})
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		t.Fatal("stub sandbox manager cache failed to sync")
	}
}

func TestUserAndKennelLifecycleE2E(t *testing.T) {
	if os.Getenv("AGENTFARM_E2E") != "1" {
		t.Skip("set AGENTFARM_E2E=1 and KUBECONFIG to run live-cluster e2e tests")
	}
	cfg, err := ctrl.GetConfig()
	if err != nil {
		t.Fatalf("load kubeconfig: %v", err)
	}
	scheme := newE2EScheme(t)
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatalf("create kubernetes client: %v", err)
	}

	stubEnabled := os.Getenv("AGENTFARM_E2E_STUB_SANDBOX") == "1"
	if stubEnabled {
		startStubSandboxController(t, cfg, scheme)
	}

	ctx := t.Context()
	profile := os.Getenv("AGENTFARM_E2E_PROFILE")
	if profile == "" {
		profile = "default"
	}

	// Bootstrap or verify templates and llm namespaces + fixture SandboxTemplate.
	ensureNamespace(t, ctx, c, controller.TemplateNamespace)
	ensureNamespace(t, ctx, c, controller.LLMNamespace)
	createdTemplate := ensureSandboxTemplate(t, ctx, c, profile)
	if createdTemplate {
		t.Cleanup(func() {
			cleanCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = client.IgnoreNotFound(c.Delete(cleanCtx, fixtureSandboxTemplate(profile)))
		})
	}

	// 1. Create User and wait for active namespace + Ready=True.
	subject := fmt.Sprintf("e2e-%d", time.Now().UTC().UnixNano())
	nsName := identity.NamespaceForSubject(subject)
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: nsName},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: subject, Email: subject + "@example.org", Team: "e2e"},
	}
	if err := c.Create(ctx, user); err != nil {
		t.Fatalf("create User: %v", err)
	}
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = client.IgnoreNotFound(c.Delete(cleanCtx, user))
	})

	pollUntil(t, ctx, time.Second, 2*time.Minute, fmt.Sprintf("User %s active namespace and Ready=True", nsName), func(ctx context.Context) (bool, error) {
		ns := &corev1.Namespace{}
		if err := c.Get(ctx, client.ObjectKey{Name: nsName}, ns); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if ns.Status.Phase != corev1.NamespaceActive {
			return false, nil
		}
		currentUser := &agentfarmv1alpha1.User{}
		if err := c.Get(ctx, client.ObjectKey{Name: nsName}, currentUser); err != nil {
			return false, err
		}
		return currentUser.Status.Namespace == nsName && meta.IsStatusConditionTrue(currentUser.Status.Conditions, "Ready"), nil
	})

	// 2. Create Kennel and wait for SandboxRef + GatewayKeyConfigMapRef in llm.
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Namespace: nsName, Name: "smoke"},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:          subject,
			Profile:        profile,
			DeletionPolicy: agentfarmv1alpha1.DeletionPolicyDelete,
		},
	}
	if err := c.Create(ctx, kennel); err != nil {
		t.Fatalf("create Kennel: %v", err)
	}
	kennelKey := client.ObjectKeyFromObject(kennel)
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = client.IgnoreNotFound(c.Delete(cleanCtx, kennel))
	})

	var llmCMName string
	pollUntil(t, ctx, time.Second, 2*time.Minute, "Kennel SandboxRef and llm GatewayKeyConfigMapRef", func(ctx context.Context) (bool, error) {
		current := &agentfarmv1alpha1.Kennel{}
		if err := c.Get(ctx, kennelKey, current); err != nil {
			return false, err
		}
		if current.Status.SandboxRef == nil || current.Status.SandboxRef.Name != kennel.Name {
			return false, nil
		}
		if current.Status.GatewayKeyConfigMapRef == nil || current.Status.GatewayKeyConfigMapRef.Name == "" {
			return false, nil
		}
		if stubEnabled {
			if current.Status.Phase != agentfarmv1alpha1.KennelPhaseReady || !meta.IsStatusConditionTrue(current.Status.Conditions, "Ready") {
				return false, nil
			}
		}
		llmCMName = current.Status.GatewayKeyConfigMapRef.Name
		return true, nil
	})

	llmCMKey := client.ObjectKey{Namespace: controller.LLMNamespace, Name: llmCMName}
	llmCM := &corev1.ConfigMap{}
	if err := c.Get(ctx, llmCMKey, llmCM); err != nil {
		t.Fatalf("get llm gateway-key ConfigMap %s: %v", llmCMKey, err)
	}
	if !strings.HasPrefix(llmCM.Data["keyHash"], "sha256:") {
		t.Fatalf("expected sha256: prefix in llm ConfigMap keyHash, got %q", llmCM.Data["keyHash"])
	}
	if strings.Contains(llmCM.Data["keyHash"], controller.GatewayKeyPrefix) {
		t.Fatalf("llm ConfigMap leaked raw gateway key prefix")
	}

	// 3. Suspend (OperatingMode=Suspended).
	patchKennelSpec(t, ctx, c, c, kennelKey, func(k *agentfarmv1alpha1.Kennel) {
		k.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeSuspended
	})
	pollUntil(t, ctx, time.Second, 2*time.Minute, "Kennel suspended", func(ctx context.Context) (bool, error) {
		current := &agentfarmv1alpha1.Kennel{}
		if err := c.Get(ctx, kennelKey, current); err != nil {
			return false, err
		}
		sb := &sandboxv1beta1.Sandbox{}
		if err := c.Get(ctx, kennelKey, sb); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if current.Status.Phase != agentfarmv1alpha1.KennelPhaseSuspended || sb.Spec.OperatingMode != sandboxv1beta1.SandboxOperatingModeSuspended {
			return false, nil
		}
		if stubEnabled {
			pod := &corev1.Pod{}
			err := c.Get(ctx, client.ObjectKey{Namespace: nsName, Name: stubPodName(kennel.Name)}, pod)
			return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
		}
		return true, nil
	})

	// 4. Resume (OperatingMode=Running).
	patchKennelSpec(t, ctx, c, c, kennelKey, func(k *agentfarmv1alpha1.Kennel) {
		k.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeRunning
	})
	pollUntil(t, ctx, time.Second, 2*time.Minute, "Kennel resumed", func(ctx context.Context) (bool, error) {
		current := &agentfarmv1alpha1.Kennel{}
		if err := c.Get(ctx, kennelKey, current); err != nil {
			return false, err
		}
		sb := &sandboxv1beta1.Sandbox{}
		if err := c.Get(ctx, kennelKey, sb); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if sb.Spec.OperatingMode != sandboxv1beta1.SandboxOperatingModeRunning {
			return false, nil
		}
		if stubEnabled {
			return current.Status.Phase == agentfarmv1alpha1.KennelPhaseReady && meta.IsStatusConditionTrue(current.Status.Conditions, "Ready"), nil
		}
		return current.Status.Phase != agentfarmv1alpha1.KennelPhaseSuspended, nil
	})

	// 5. Trigger TTL expiry by setting ShutdownTime to the past with DeletionPolicy=Delete,
	//    and verify Kennel AND llm gateway-key hash ConfigMap are removed cleanly.
	past := metav1.NewTime(time.Now().Add(-time.Minute))
	patchKennelSpec(t, ctx, c, c, kennelKey, func(k *agentfarmv1alpha1.Kennel) {
		k.Spec.DeletionPolicy = agentfarmv1alpha1.DeletionPolicyDelete
		k.Spec.ShutdownTime = &past
	})
	pollUntil(t, ctx, time.Second, 2*time.Minute, "Kennel and llm ConfigMap cleanup after TTL expiry", func(ctx context.Context) (bool, error) {
		kErr := c.Get(ctx, kennelKey, &agentfarmv1alpha1.Kennel{})
		if !apierrors.IsNotFound(kErr) {
			return false, client.IgnoreNotFound(kErr)
		}
		cmErr := c.Get(ctx, llmCMKey, &corev1.ConfigMap{})
		return apierrors.IsNotFound(cmErr), client.IgnoreNotFound(cmErr)
	})
}

func TestFullLifecycleEnvtestE2E(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("set KUBEBUILDER_ASSETS to run envtest full-lifecycle e2e test")
	}

	upstream, err := exec.CommandContext(t.Context(), "go", "list", "-m", "-f", "{{.Dir}}", "sigs.k8s.io/agent-sandbox").Output()
	if err != nil {
		t.Fatalf("locate pinned upstream agent-sandbox CRDs: %v", err)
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
	cfg, err := environment.Start()
	if err != nil {
		t.Fatalf("start envtest environment: %v", err)
	}
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Errorf("stop envtest environment: %v", err)
		}
	})

	mgr, err := operator.NewManager(cfg, operator.Options{
		HealthProbeBindAddress:      "0",
		MetricsBindAddress:          "0",
		EnableProvisioning:          true,
		EnableTenantRBAC:            true,
		EnableInternalNetworkPolicy: true,
	})
	if err != nil {
		t.Fatalf("create operator manager: %v", err)
	}
	if err := (&StubSandboxReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		t.Fatalf("register StubSandboxReconciler: %v", err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- mgr.Start(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("operator manager exited with error: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("operator manager did not shut down within 10s")
		}
	})

	if !mgr.GetCache().WaitForCacheSync(ctx) {
		t.Fatal("manager cache failed to sync")
	}

	reader := mgr.GetAPIReader()
	writer := mgr.GetClient()

	// Bootstrap templates + llm namespaces and a SandboxTemplate fixture.
	const profile = "e2e-profile"
	ensureNamespace(t, ctx, writer, controller.TemplateNamespace)
	ensureNamespace(t, ctx, writer, controller.LLMNamespace)
	ensureSandboxTemplate(t, ctx, writer, profile)

	// Step 1: Create User -> wait for namespace u-<hash>, ResourceQuota, LimitRange, NetworkPolicies,
	// tenant Role/RoleBinding, and User Ready=True.
	const subject = "e2e-lifecycle-user"
	nsName := identity.NamespaceForSubject(subject)
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: nsName},
		Spec: agentfarmv1alpha1.UserSpec{
			Subject: subject,
			Email:   "e2e-lifecycle@example.org",
			Team:    "platform",
		},
	}
	if err := writer.Create(ctx, user); err != nil {
		t.Fatalf("create User: %v", err)
	}

	pollUntil(t, ctx, 100*time.Millisecond, 15*time.Second, "User Ready=True and namespace resources", func(ctx context.Context) (bool, error) {
		currentUser := &agentfarmv1alpha1.User{}
		if err := reader.Get(ctx, client.ObjectKey{Name: nsName}, currentUser); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		if currentUser.Status.Namespace != nsName || !meta.IsStatusConditionTrue(currentUser.Status.Conditions, "Ready") {
			return false, nil
		}

		checks := []struct {
			key client.ObjectKey
			obj client.Object
		}{
			{client.ObjectKey{Name: nsName}, &corev1.Namespace{}},
			{client.ObjectKey{Namespace: nsName, Name: "agentfarm-quota"}, &corev1.ResourceQuota{}},
			{client.ObjectKey{Namespace: nsName, Name: "agentfarm-limits"}, &corev1.LimitRange{}},
			{client.ObjectKey{Namespace: nsName, Name: "agentfarm-default-deny"}, &networkingv1.NetworkPolicy{}},
			{client.ObjectKey{Namespace: nsName, Name: controller.InternalAllowPolicyName}, &networkingv1.NetworkPolicy{}},
			{client.ObjectKey{Namespace: nsName, Name: controller.TenantRoleName}, &rbacv1.Role{}},
			{client.ObjectKey{Namespace: nsName, Name: controller.TenantRoleName}, &rbacv1.RoleBinding{}},
			{client.ObjectKey{Namespace: nsName, Name: controller.TeamLeadRoleName}, &rbacv1.Role{}},
			{client.ObjectKey{Namespace: nsName, Name: controller.TeamLeadRoleName}, &rbacv1.RoleBinding{}},
		}
		for _, chk := range checks {
			if err := reader.Get(ctx, chk.key, chk.obj); err != nil {
				return false, client.IgnoreNotFound(err)
			}
		}
		return true, nil
	})

	// Step 2: Create Kennel -> wait for gateway-key Secret, llm hash ConfigMap (sha256:...),
	// upstream Sandbox, stub Pod, Kennel.Status.Phase == Ready, Ready=True, and APIURL.
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: nsName,
			Name:      "work",
		},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:          subject,
			Profile:        profile,
			DeletionPolicy: agentfarmv1alpha1.DeletionPolicyDelete,
		},
	}
	if err := writer.Create(ctx, kennel); err != nil {
		t.Fatalf("create Kennel: %v", err)
	}
	kennelKey := client.ObjectKeyFromObject(kennel)
	expectedAPIURL := fmt.Sprintf("http://%s.%s.svc.cluster.local", kennel.Name, nsName)
	stubPodKey := client.ObjectKey{Namespace: nsName, Name: stubPodName(kennel.Name)}

	var (
		gatewaySecretName string
		llmCMName         string
	)
	pollUntil(t, ctx, 100*time.Millisecond, 15*time.Second, "Kennel Ready with Sandbox, stub Pod, Secret, llm ConfigMap, and APIURL", func(ctx context.Context) (bool, error) {
		current := &agentfarmv1alpha1.Kennel{}
		if err := reader.Get(ctx, kennelKey, current); err != nil {
			return false, err
		}
		if current.Status.Phase != agentfarmv1alpha1.KennelPhaseReady {
			return false, nil
		}
		if !meta.IsStatusConditionTrue(current.Status.Conditions, "Ready") ||
			!meta.IsStatusConditionTrue(current.Status.Conditions, "SandboxReady") ||
			!meta.IsStatusConditionTrue(current.Status.Conditions, controller.GatewayKeyReadyCondition) {
			return false, nil
		}
		if current.Status.APIURL != expectedAPIURL {
			return false, nil
		}
		if current.Status.SandboxRef == nil || current.Status.SandboxRef.Name != kennel.Name {
			return false, nil
		}
		if current.Status.GatewayKeySecretRef == nil || current.Status.GatewayKeyConfigMapRef == nil {
			return false, nil
		}
		gatewaySecretName = current.Status.GatewayKeySecretRef.Name
		llmCMName = current.Status.GatewayKeyConfigMapRef.Name
		return true, nil
	})

	// Verify gateway-key Secret and llm hash ConfigMap contents.
	secretKey := client.ObjectKey{Namespace: nsName, Name: gatewaySecretName}
	secret := &corev1.Secret{}
	if err := reader.Get(ctx, secretKey, secret); err != nil {
		t.Fatalf("get gateway-key Secret %s: %v", secretKey, err)
	}
	rawKey := string(secret.Data[controller.GatewayKeySecretField])
	if !strings.HasPrefix(rawKey, controller.GatewayKeyPrefix) {
		t.Fatalf("expected gateway key Secret to have prefix %q", controller.GatewayKeyPrefix)
	}

	llmCMKey := client.ObjectKey{Namespace: controller.LLMNamespace, Name: llmCMName}
	llmCM := &corev1.ConfigMap{}
	if err := reader.Get(ctx, llmCMKey, llmCM); err != nil {
		t.Fatalf("get llm gateway-key ConfigMap %s: %v", llmCMKey, err)
	}
	wantHash := expectedKeyHash(rawKey)
	if llmCM.Data["keyHash"] != wantHash {
		t.Fatalf("llm ConfigMap keyHash = %q, want %q", llmCM.Data["keyHash"], wantHash)
	}
	if strings.Contains(llmCM.Data["keyHash"], rawKey) {
		t.Fatal("llm ConfigMap must never contain the raw gateway key")
	}

	// Verify upstream Sandbox and owned stub Pod exist.
	sb := &sandboxv1beta1.Sandbox{}
	if err := reader.Get(ctx, kennelKey, sb); err != nil {
		t.Fatalf("get upstream Sandbox %s: %v", kennelKey, err)
	}
	pod := &corev1.Pod{}
	if err := reader.Get(ctx, stubPodKey, pod); err != nil {
		t.Fatalf("get stub Pod %s: %v", stubPodKey, err)
	}
	if !metav1.IsControlledBy(pod, sb) {
		t.Fatalf("expected stub Pod %s to be controlled by Sandbox %s", stubPodKey, kennelKey)
	}

	initialPodUID := pod.UID

	// Step 3: Patch OperatingMode = Suspended -> wait for Kennel.Status.Phase == Suspended and stub pod removed.
	patchKennelSpec(t, ctx, reader, writer, kennelKey, func(k *agentfarmv1alpha1.Kennel) {
		k.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeSuspended
	})

	pollUntil(t, ctx, 100*time.Millisecond, 15*time.Second, "Kennel Suspended and stub pod removed", func(ctx context.Context) (bool, error) {
		current := &agentfarmv1alpha1.Kennel{}
		if err := reader.Get(ctx, kennelKey, current); err != nil {
			return false, err
		}
		if current.Status.Phase != agentfarmv1alpha1.KennelPhaseSuspended {
			return false, nil
		}
		if meta.IsStatusConditionTrue(current.Status.Conditions, "Ready") {
			return false, nil
		}
		currentSB := &sandboxv1beta1.Sandbox{}
		if err := reader.Get(ctx, kennelKey, currentSB); err != nil {
			return false, err
		}
		rc := meta.FindStatusCondition(currentSB.Status.Conditions, sandboxv1beta1.SandboxConditionReady.String())
		if rc == nil || rc.Status != metav1.ConditionFalse || rc.Reason != "Suspended" || rc.ObservedGeneration != currentSB.Generation {
			return false, nil
		}
		podErr := reader.Get(ctx, stubPodKey, &corev1.Pod{})
		return apierrors.IsNotFound(podErr), client.IgnoreNotFound(podErr)
	})

	// Step 4: Patch OperatingMode = Running -> wait for Kennel.Status.Phase == Ready again and stub pod recreated.
	patchKennelSpec(t, ctx, reader, writer, kennelKey, func(k *agentfarmv1alpha1.Kennel) {
		k.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeRunning
	})

	pollUntil(t, ctx, 100*time.Millisecond, 15*time.Second, "Kennel Ready again after resume", func(ctx context.Context) (bool, error) {
		current := &agentfarmv1alpha1.Kennel{}
		if err := reader.Get(ctx, kennelKey, current); err != nil {
			return false, err
		}
		if current.Status.Phase != agentfarmv1alpha1.KennelPhaseReady ||
			!meta.IsStatusConditionTrue(current.Status.Conditions, "Ready") ||
			current.Status.APIURL != expectedAPIURL {
			return false, nil
		}
		resumedPod := &corev1.Pod{}
		if err := reader.Get(ctx, stubPodKey, resumedPod); err != nil {
			return false, client.IgnoreNotFound(err)
		}
		resumedSB := &sandboxv1beta1.Sandbox{}
		if err := reader.Get(ctx, kennelKey, resumedSB); err != nil {
			return false, err
		}
		return resumedPod.UID != initialPodUID && metav1.IsControlledBy(resumedPod, resumedSB), nil
	})

	// Step 5: Patch ShutdownTime to the past with DeletionPolicy = Delete -> wait for TTL expiry to
	// delete the Kennel, its llm hash ConfigMap, and its gateway-key Secret cleanly.
	past := metav1.NewTime(time.Now().Add(-time.Minute))
	patchKennelSpec(t, ctx, reader, writer, kennelKey, func(k *agentfarmv1alpha1.Kennel) {
		k.Spec.DeletionPolicy = agentfarmv1alpha1.DeletionPolicyDelete
		k.Spec.ShutdownTime = &past
	})

	pollUntil(t, ctx, 100*time.Millisecond, 15*time.Second, "Kennel, llm ConfigMap, and gateway-key Secret deleted by TTL expiry", func(ctx context.Context) (bool, error) {
		if err := reader.Get(ctx, kennelKey, &agentfarmv1alpha1.Kennel{}); !apierrors.IsNotFound(err) {
			return false, client.IgnoreNotFound(err)
		}
		if err := reader.Get(ctx, llmCMKey, &corev1.ConfigMap{}); !apierrors.IsNotFound(err) {
			return false, client.IgnoreNotFound(err)
		}
		if err := reader.Get(ctx, secretKey, &corev1.Secret{}); !apierrors.IsNotFound(err) {
			return false, client.IgnoreNotFound(err)
		}
		return true, nil
	})
}
