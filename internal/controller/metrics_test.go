package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	sandboxv1beta1 "sigs.k8s.io/agent-sandbox/api/v1beta1"
	extensionsv1beta1 "sigs.k8s.io/agent-sandbox/extensions/api/v1beta1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

func metricValue(t *testing.T, m prometheus.Metric) float64 {
	t.Helper()
	var pb dto.Metric
	if err := m.Write(&pb); err != nil {
		t.Fatalf("write metric: %v", err)
	}
	switch {
	case pb.Counter != nil:
		return pb.Counter.GetValue()
	case pb.Gauge != nil:
		return pb.Gauge.GetValue()
	default:
		t.Fatalf("unsupported metric type: %+v", &pb)
		return 0
	}
}

func gatherMetricFamily(t *testing.T, name string) *dto.MetricFamily {
	t.Helper()
	families, err := ctrlmetrics.Registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, mf := range families {
		if mf.GetName() == name {
			return mf
		}
	}
	return nil
}

func histogramStats(t *testing.T, name string) (uint64, float64) {
	t.Helper()
	mf := gatherMetricFamily(t, name)
	if mf == nil {
		t.Fatalf("metric %q not found in registry", name)
	}
	if len(mf.GetMetric()) != 1 {
		t.Fatalf("expected 1 metric series for %q, got %d", name, len(mf.GetMetric()))
	}
	h := mf.GetMetric()[0].GetHistogram()
	if h == nil {
		t.Fatalf("metric %q is not a histogram", name)
	}
	return h.GetSampleCount(), h.GetSampleSum()
}

func TestOperatorMetricsRegisteredAndBounded(t *testing.T) {
	resetMetricsForTest()

	type expectation struct {
		metricType dto.MetricType
		labelName  string
		allowed    map[string]bool
	}
	expected := map[string]expectation{
		"agentfarm_kennel_reconcile_total": {
			metricType: dto.MetricType_COUNTER,
			labelName:  "result",
			allowed:    map[string]bool{"success": true, "error": true, "requeue": true, "deleted": true},
		},
		"agentfarm_kennel_phase": {
			metricType: dto.MetricType_GAUGE,
			labelName:  "phase",
			allowed: map[string]bool{
				"Pending": true, "Provisioning": true, "Ready": true,
				"Suspended": true, "Failed": true, "Deleting": true,
			},
		},
		"agentfarm_externalsecret_sync_seconds": {
			metricType: dto.MetricType_HISTOGRAM,
		},
		"agentfarm_gatewaykey_created_total": {
			metricType: dto.MetricType_COUNTER,
		},
		"agentfarm_user_reconcile_total": {
			metricType: dto.MetricType_COUNTER,
			labelName:  "result",
			allowed:    map[string]bool{"success": true, "error": true, "requeue": true, "deleted": true},
		},
		"agentfarm_namespace_terminating_seconds": {
			metricType: dto.MetricType_HISTOGRAM,
		},
	}

	for name, exp := range expected {
		mf := gatherMetricFamily(t, name)
		if mf == nil {
			t.Fatalf("expected metric %q to be registered on controller-runtime metrics.Registry", name)
		}
		if mf.GetType() != exp.metricType {
			t.Errorf("metric %q type = %v, want %v", name, mf.GetType(), exp.metricType)
		}
		for _, m := range mf.GetMetric() {
			if exp.labelName == "" {
				if len(m.GetLabel()) != 0 {
					t.Errorf("metric %q has unexpected labels: %v", name, m.GetLabel())
				}
				continue
			}
			if len(m.GetLabel()) != 1 || m.GetLabel()[0].GetName() != exp.labelName {
				t.Errorf("metric %q labels = %v, want single label %q", name, m.GetLabel(), exp.labelName)
				continue
			}
			val := m.GetLabel()[0].GetValue()
			if !exp.allowed[val] {
				t.Errorf("metric %q has disallowed label value %q", name, val)
			}
		}
	}
}

func TestKennelMetricsReconcilePhaseTransitionsAndDelete(t *testing.T) {
	resetMetricsForTest()
	ctx := t.Context()
	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	template := &extensionsv1beta1.SandboxTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "dev", Namespace: TemplateNamespace},
		Spec: extensionsv1beta1.SandboxTemplateSpec{
			SandboxBlueprint: sandboxv1beta1.SandboxBlueprint{
				PodTemplate: sandboxv1beta1.PodTemplate{
					Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "agent", Image: "registry.example.org/agent:v1"}},
					},
				},
			},
		},
	}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:          user.Spec.Subject,
			Profile:        "dev",
			DeletionPolicy: agentfarmv1alpha1.DeletionPolicyRetain,
		},
	}
	c := testClient(t, user, llmNS, template, kennel)
	r := &KennelReconciler{Client: c, EnableProvisioning: true}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}

	assertPhases := func(want agentfarmv1alpha1.KennelPhase, count float64) {
		t.Helper()
		for _, p := range []agentfarmv1alpha1.KennelPhase{
			agentfarmv1alpha1.KennelPhasePending,
			agentfarmv1alpha1.KennelPhaseProvisioning,
			agentfarmv1alpha1.KennelPhaseReady,
			agentfarmv1alpha1.KennelPhaseSuspended,
			agentfarmv1alpha1.KennelPhaseFailed,
			agentfarmv1alpha1.KennelPhaseDeleting,
		} {
			expectedVal := 0.0
			if p == want {
				expectedVal = count
			}
			if got := metricValue(t, kennelPhaseGauge.WithLabelValues(string(p))); got != expectedVal {
				t.Fatalf("phase %q gauge = %v, want %v", p, got, expectedVal)
			}
		}
	}

	// Reconcile 1: Provisioning.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	assertPhases(agentfarmv1alpha1.KennelPhaseProvisioning, 1)
	if got := metricValue(t, kennelReconcileTotal.WithLabelValues("success")); got != 1 {
		t.Fatalf("reconcile success = %v, want 1", got)
	}

	// Reconcile 2: No-op in Provisioning must not double-count phase gauge.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	assertPhases(agentfarmv1alpha1.KennelPhaseProvisioning, 1)
	if got := metricValue(t, kennelReconcileTotal.WithLabelValues("success")); got != 2 {
		t.Fatalf("reconcile success = %v, want 2", got)
	}

	// Transition Sandbox to Ready -> Kennel phase Ready.
	sb := &sandboxv1beta1.Sandbox{}
	if err := c.Get(ctx, req.NamespacedName, sb); err != nil {
		t.Fatal(err)
	}
	sb.Status.Conditions = []metav1.Condition{{
		Type: string(sandboxv1beta1.SandboxConditionReady), Status: metav1.ConditionTrue,
		Reason: "Ready", Message: "Sandbox ready",
	}}
	if err := c.Status().Update(ctx, sb); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	assertPhases(agentfarmv1alpha1.KennelPhaseReady, 1)

	// Transition Kennel to Suspended.
	if err := c.Get(ctx, req.NamespacedName, kennel); err != nil {
		t.Fatal(err)
	}
	kennel.Spec.OperatingMode = agentfarmv1alpha1.OperatingModeSuspended
	if err := c.Update(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	assertPhases(agentfarmv1alpha1.KennelPhaseSuspended, 1)

	// Delete Kennel -> finalizer cleaned up -> gauge decremented to 0, deleted counter incremented.
	if err := c.Delete(ctx, kennel); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	assertPhases("", 0)
	if got := metricValue(t, kennelReconcileTotal.WithLabelValues("deleted")); got != 1 {
		t.Fatalf("reconcile deleted = %v, want 1", got)
	}

	// Reconciling a NotFound Kennel keeps gauges at 0 and counts deleted.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	assertPhases("", 0)
	if got := metricValue(t, kennelReconcileTotal.WithLabelValues("deleted")); got != 2 {
		t.Fatalf("reconcile deleted after NotFound = %v, want 2", got)
	}

	// Missing User triggers requeue result.
	orphan := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "orphan", Namespace: "u-missing", UID: "orphan-uid"},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "dev"},
	}
	// Create orphan in user's namespace after deleting user so OwnerMatches but UserNotFound.
	if err := c.Delete(ctx, user); err != nil {
		t.Fatal(err)
	}
	orphan.Namespace = user.Name
	if err := c.Create(ctx, orphan); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(orphan)}); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, kennelReconcileTotal.WithLabelValues("requeue")); got != 1 {
		t.Fatalf("reconcile requeue = %v, want 1", got)
	}
	assertPhases(agentfarmv1alpha1.KennelPhasePending, 1)

	// Client error increments error result.
	scheme := runtime.NewScheme()
	_ = agentfarmv1alpha1.AddToScheme(scheme)
	errClient := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			return errors.New("apiserver unavailable")
		},
	}).Build()
	errR := &KennelReconciler{Client: errClient}
	if _, err := errR.Reconcile(ctx, req); err == nil {
		t.Fatal("expected error from failing client")
	}
	if got := metricValue(t, kennelReconcileTotal.WithLabelValues("error")); got != 1 {
		t.Fatalf("reconcile error = %v, want 1", got)
	}
}

func TestGatewayKeyCreatedMetric(t *testing.T) {
	resetMetricsForTest()
	ctx := t.Context()
	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: user.Name, UID: "kennel-uid", Generation: 1},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: user.Spec.Subject, Profile: "missing"},
	}
	c := testClient(t, user, llmNS, kennel)
	r := &KennelReconciler{Client: c, rand: bytes.NewReader(bytes.Repeat([]byte{0x42}, 256))}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}

	// First reconcile creates the gateway-key Secret -> counter = 1.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, gatewayKeyCreatedTotal); got != 1 {
		t.Fatalf("gatewaykey_created_total after create = %v, want 1", got)
	}

	// Second reconcile (no-op) must NOT increment counter.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, gatewayKeyCreatedTotal); got != 1 {
		t.Fatalf("gatewaykey_created_total after no-op = %v, want 1", got)
	}

	// Deleting llm ConfigMap repairs drift using existing Secret -> must NOT increment counter.
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Namespace: LLMNamespace,
		Name:      gatewayKeyConfigMapName(kennel.Namespace, kennel.Name),
	}}
	if err := c.Delete(ctx, cm); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, gatewayKeyCreatedTotal); got != 1 {
		t.Fatalf("gatewaykey_created_total after ConfigMap repair = %v, want 1", got)
	}

	// Team change rotates the gateway-key Secret -> counter = 2.
	if err := c.Get(ctx, client.ObjectKeyFromObject(user), user); err != nil {
		t.Fatal(err)
	}
	user.Spec.Team = "platform"
	if err := c.Update(ctx, user); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, gatewayKeyCreatedTotal); got != 2 {
		t.Fatalf("gatewaykey_created_total after rotation = %v, want 2", got)
	}
}

func TestExternalSecretSyncSecondsMetric(t *testing.T) {
	resetMetricsForTest()
	ctx := t.Context()
	created := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	now := created.Add(2 * time.Second)

	user := testUser()
	llmNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: LLMNamespace}}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "work",
			Namespace:         user.Name,
			UID:               types.UID("kennel-eso-uid"),
			Generation:        1,
			CreationTimestamp: metav1.NewTime(created),
		},
		Spec: agentfarmv1alpha1.KennelSpec{
			Owner:          user.Spec.Subject,
			Profile:        "missing",
			DeletionPolicy: agentfarmv1alpha1.DeletionPolicyRetain,
			Credentials:    &agentfarmv1alpha1.CredentialsSpec{MCPServerNames: []string{"github"}},
		},
	}
	c := testClient(t, user, llmNS, kennel)
	r := &KennelReconciler{
		Client:    c,
		EnableESO: true,
		now:       func() time.Time { return now },
	}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(kennel)}

	// Reconcile 1: creates ExternalSecret, CredentialsSynced=False -> 0 observations.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if count, _ := histogramStats(t, "agentfarm_externalsecret_sync_seconds"); count != 0 {
		t.Fatalf("sync histogram count before sync = %d, want 0", count)
	}

	// Mark ExternalSecret Ready/SecretSynced.
	es := externalSecretObject(kennel.Namespace, externalSecretNameForKennel(kennel.Name))
	if err := c.Get(ctx, client.ObjectKeyFromObject(es), es); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedSlice(es.Object, []any{
		map[string]any{"type": "Ready", "status": "True", "reason": "SecretSynced"},
	}, "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	if err := c.Update(ctx, es); err != nil {
		t.Fatal(err)
	}

	// Reconcile 2 at created + 12s -> transitions CredentialsSynced=True -> 1 observation of 12s.
	now = created.Add(12 * time.Second)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	count, sum := histogramStats(t, "agentfarm_externalsecret_sync_seconds")
	if count != 1 || sum != 12.0 {
		t.Fatalf("sync histogram after first sync = (count=%d, sum=%v), want (1, 12)", count, sum)
	}

	// Reconcile 3 at created + 30s -> repeated reconcile must NOT double-observe.
	now = created.Add(30 * time.Second)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	count, sum = histogramStats(t, "agentfarm_externalsecret_sync_seconds")
	if count != 1 || sum != 12.0 {
		t.Fatalf("sync histogram after repeat reconcile = (count=%d, sum=%v), want (1, 12)", count, sum)
	}
}

func TestUserMetricsReconcileAndNamespaceTerminating(t *testing.T) {
	resetMetricsForTest()
	ctx := t.Context()
	user := testUser()
	c := testClient(t, user)
	var now time.Time
	r := &UserReconciler{
		Client:                      c,
		EnableTenantRBAC:            true,
		EnableInternalNetworkPolicy: true,
		now:                         func() time.Time { return now },
	}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(user)}

	// Reconcile 1: creates Namespace and adds finalizer.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, userReconcileTotal.WithLabelValues("success")); got != 1 {
		t.Fatalf("user_reconcile_total success = %v, want 1", got)
	}

	// Activate Namespace, Reconcile 2: Ready.
	ns := &corev1.Namespace{}
	if err := c.Get(ctx, client.ObjectKey{Name: user.Name}, ns); err != nil {
		t.Fatal(err)
	}
	ns.Status.Phase = corev1.NamespaceActive
	if err := c.Status().Update(ctx, ns); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, userReconcileTotal.WithLabelValues("success")); got != 2 {
		t.Fatalf("user_reconcile_total success = %v, want 2", got)
	}

	// Delete User -> Reconcile 3 deletes Namespace and requeues.
	if err := c.Delete(ctx, user); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, req.NamespacedName, user); err != nil {
		t.Fatal(err)
	}
	now = user.DeletionTimestamp.Add(5 * time.Second)
	res, err := r.Reconcile(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter == 0 {
		t.Fatal("expected RequeueAfter while waiting for namespace deletion")
	}
	if got := metricValue(t, userReconcileTotal.WithLabelValues("requeue")); got != 1 {
		t.Fatalf("user_reconcile_total requeue = %v, want 1", got)
	}
	if count, _ := histogramStats(t, "agentfarm_namespace_terminating_seconds"); count != 0 {
		t.Fatalf("namespace_terminating_seconds count before completion = %d, want 0", count)
	}

	// Reconcile 4: Namespace is gone -> finalizer removed, histogram observed at 15s, deleted = 1.
	now = user.DeletionTimestamp.Add(15 * time.Second)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, userReconcileTotal.WithLabelValues("deleted")); got != 1 {
		t.Fatalf("user_reconcile_total deleted = %v, want 1", got)
	}
	count, sum := histogramStats(t, "agentfarm_namespace_terminating_seconds")
	if count != 1 || sum != 15.0 {
		t.Fatalf("namespace_terminating_seconds = (count=%d, sum=%v), want (1, 15)", count, sum)
	}

	// Reconcile 5: User is NotFound -> deleted = 2, histogram still 1.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := metricValue(t, userReconcileTotal.WithLabelValues("deleted")); got != 2 {
		t.Fatalf("user_reconcile_total deleted after NotFound = %v, want 2", got)
	}
	count, _ = histogramStats(t, "agentfarm_namespace_terminating_seconds")
	if count != 1 {
		t.Fatalf("namespace_terminating_seconds count after NotFound = %d, want 1", count)
	}

	// Client error increments user_reconcile_total{result="error"}.
	scheme := runtime.NewScheme()
	_ = agentfarmv1alpha1.AddToScheme(scheme)
	errClient := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			return errors.New("apiserver unavailable")
		},
	}).Build()
	errR := &UserReconciler{Client: errClient}
	if _, err := errR.Reconcile(ctx, req); err == nil {
		t.Fatal("expected error from failing client")
	}
	if got := metricValue(t, userReconcileTotal.WithLabelValues("error")); got != 1 {
		t.Fatalf("user_reconcile_total error = %v, want 1", got)
	}
}

func TestMetricsTrackersConcurrentSafety(t *testing.T) {
	resetMetricsForTest()

	const workers = 16
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			key := types.NamespacedName{Namespace: "u-test", Name: fmt.Sprintf("k-%d", id)}
			uid := types.UID(fmt.Sprintf("uid-%d", id))
			recordKennelPhase(key, agentfarmv1alpha1.KennelPhasePending)
			recordKennelPhase(key, agentfarmv1alpha1.KennelPhaseProvisioning)
			recordKennelPhase(key, agentfarmv1alpha1.KennelPhaseReady)
			recordKennelPhase(key, agentfarmv1alpha1.KennelPhaseReady)
			observeExternalSecretSync(uid, 5*time.Second)
			observeExternalSecretSync(uid, 10*time.Second)
			if id%2 == 0 {
				clearKennelPhase(key)
				clearExternalSecretSync(uid)
			}
		}(i)
	}
	wg.Wait()

	if got := metricValue(t, kennelPhaseGauge.WithLabelValues(string(agentfarmv1alpha1.KennelPhaseReady))); got != workers/2 {
		t.Fatalf("Ready phase gauge = %v, want %d", got, workers/2)
	}
	if got := metricValue(t, kennelPhaseGauge.WithLabelValues(string(agentfarmv1alpha1.KennelPhasePending))); got != 0 {
		t.Fatalf("Pending phase gauge = %v, want 0", got)
	}
	if count, sum := histogramStats(t, "agentfarm_externalsecret_sync_seconds"); count != workers || sum != float64(workers*5) {
		t.Fatalf("sync histogram = (count=%d, sum=%v), want (%d, %d)", count, sum, workers, workers*5)
	}
}
