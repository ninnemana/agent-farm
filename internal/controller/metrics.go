package controller

import (
	"sync"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

const (
	reconcileResultSuccess = "success"
	reconcileResultError   = "error"
	reconcileResultRequeue = "requeue"
	reconcileResultDeleted = "deleted"

	maxObservedSyncUIDs = 10000
)

var (
	reconcileResultValues = []string{
		reconcileResultSuccess,
		reconcileResultError,
		reconcileResultRequeue,
		reconcileResultDeleted,
	}

	kennelPhaseValues = []agentfarmv1alpha1.KennelPhase{
		agentfarmv1alpha1.KennelPhasePending,
		agentfarmv1alpha1.KennelPhaseProvisioning,
		agentfarmv1alpha1.KennelPhaseReady,
		agentfarmv1alpha1.KennelPhaseSuspended,
		agentfarmv1alpha1.KennelPhaseFailed,
		agentfarmv1alpha1.KennelPhaseDeleting,
	}

	durationHistogramBuckets = []float64{0.1, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

	kennelReconcileTotal        *prometheus.CounterVec
	kennelPhaseGauge            *prometheus.GaugeVec
	externalSecretSyncSeconds   prometheus.Histogram
	gatewayKeyCreatedTotal      prometheus.Counter
	userReconcileTotal          *prometheus.CounterVec
	namespaceTerminatingSeconds prometheus.Histogram

	kennelPhaseMu sync.Mutex
	kennelPhases  = map[types.NamespacedName]agentfarmv1alpha1.KennelPhase{}

	externalSecretSyncMu sync.Mutex
	observedSyncUIDs     = map[types.UID]struct{}{}
	observedSyncOrder    []types.UID
)

func init() {
	registerOperatorMetrics()
}

func registerOperatorMetrics() {
	kennelReconcileTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "agentfarm_kennel_reconcile_total",
		Help: "Total number of Kennel reconciliations partitioned by result.",
	}, []string{"result"})

	kennelPhaseGauge = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "agentfarm_kennel_phase",
		Help: "Current number of Kennels in each lifecycle phase.",
	}, []string{"phase"})

	externalSecretSyncSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "agentfarm_externalsecret_sync_seconds",
		Help:    "Seconds from Kennel creation until ExternalSecret credentials first report CredentialsSynced=True.",
		Buckets: durationHistogramBuckets,
	})

	gatewayKeyCreatedTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "agentfarm_gatewaykey_created_total",
		Help: "Total number of gateway-key Secrets created or rotated.",
	})

	userReconcileTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "agentfarm_user_reconcile_total",
		Help: "Total number of User reconciliations partitioned by result.",
	}, []string{"result"})

	namespaceTerminatingSeconds = prometheus.NewHistogram(prometheus.HistogramOpts{
		Name:    "agentfarm_namespace_terminating_seconds",
		Help:    "Seconds from User deletion request until namespace cleanup completes and the User finalizer is removed.",
		Buckets: durationHistogramBuckets,
	})

	ctrlmetrics.Registry.MustRegister(
		kennelReconcileTotal,
		kennelPhaseGauge,
		externalSecretSyncSeconds,
		gatewayKeyCreatedTotal,
		userReconcileTotal,
		namespaceTerminatingSeconds,
	)

	initBoundedLabelSeries()
}

func initBoundedLabelSeries() {
	for _, r := range reconcileResultValues {
		kennelReconcileTotal.WithLabelValues(r).Add(0)
		userReconcileTotal.WithLabelValues(r).Add(0)
	}
	for _, p := range kennelPhaseValues {
		kennelPhaseGauge.WithLabelValues(string(p)).Set(0)
	}
}

func normalizeReconcileResult(result string) string {
	switch result {
	case reconcileResultSuccess, reconcileResultError, reconcileResultRequeue, reconcileResultDeleted:
		return result
	default:
		return reconcileResultError
	}
}

func validKennelPhase(phase agentfarmv1alpha1.KennelPhase) bool {
	switch phase {
	case agentfarmv1alpha1.KennelPhasePending,
		agentfarmv1alpha1.KennelPhaseProvisioning,
		agentfarmv1alpha1.KennelPhaseReady,
		agentfarmv1alpha1.KennelPhaseSuspended,
		agentfarmv1alpha1.KennelPhaseFailed,
		agentfarmv1alpha1.KennelPhaseDeleting:
		return true
	default:
		return false
	}
}

func classifyReconcileResult(res ctrl.Result, deleted bool, err error) string {
	switch {
	case err != nil:
		return reconcileResultError
	case deleted:
		return reconcileResultDeleted
	case res.RequeueAfter > 0:
		return reconcileResultRequeue
	default:
		return reconcileResultSuccess
	}
}

func recordKennelReconcile(result string) {
	kennelReconcileTotal.WithLabelValues(normalizeReconcileResult(result)).Inc()
}

func recordKennelPhase(key types.NamespacedName, phase agentfarmv1alpha1.KennelPhase) {
	if !validKennelPhase(phase) {
		return
	}
	kennelPhaseMu.Lock()
	defer kennelPhaseMu.Unlock()

	if prev, ok := kennelPhases[key]; ok {
		if prev == phase {
			return
		}
		kennelPhaseGauge.WithLabelValues(string(prev)).Dec()
	}
	kennelPhaseGauge.WithLabelValues(string(phase)).Inc()
	kennelPhases[key] = phase
}

func clearKennelPhase(key types.NamespacedName) {
	kennelPhaseMu.Lock()
	defer kennelPhaseMu.Unlock()

	if prev, ok := kennelPhases[key]; ok {
		kennelPhaseGauge.WithLabelValues(string(prev)).Dec()
		delete(kennelPhases, key)
	}
}

func observeExternalSecretSync(uid types.UID, d time.Duration) {
	if d < 0 {
		d = 0
	}
	if uid != "" {
		externalSecretSyncMu.Lock()
		if _, seen := observedSyncUIDs[uid]; seen {
			externalSecretSyncMu.Unlock()
			return
		}
		if len(observedSyncOrder) >= maxObservedSyncUIDs {
			compacted := observedSyncOrder[:0]
			for _, existing := range observedSyncOrder {
				if _, ok := observedSyncUIDs[existing]; ok {
					compacted = append(compacted, existing)
				}
			}
			observedSyncOrder = compacted
			for len(observedSyncUIDs) >= maxObservedSyncUIDs && len(observedSyncOrder) > 0 {
				oldest := observedSyncOrder[0]
				observedSyncOrder = observedSyncOrder[1:]
				delete(observedSyncUIDs, oldest)
			}
		}
		observedSyncUIDs[uid] = struct{}{}
		observedSyncOrder = append(observedSyncOrder, uid)
		externalSecretSyncMu.Unlock()
	}
	externalSecretSyncSeconds.Observe(d.Seconds())
}

func clearExternalSecretSync(uid types.UID) {
	if uid == "" {
		return
	}
	externalSecretSyncMu.Lock()
	defer externalSecretSyncMu.Unlock()
	delete(observedSyncUIDs, uid)
}

func incGatewayKeyCreated() {
	gatewayKeyCreatedTotal.Inc()
}

func recordUserReconcile(result string) {
	userReconcileTotal.WithLabelValues(normalizeReconcileResult(result)).Inc()
}

func observeNamespaceTerminating(d time.Duration) {
	if d < 0 {
		d = 0
	}
	namespaceTerminatingSeconds.Observe(d.Seconds())
}

func resetMetricsForTest() {
	kennelPhaseMu.Lock()
	kennelPhases = map[types.NamespacedName]agentfarmv1alpha1.KennelPhase{}
	kennelPhaseMu.Unlock()

	externalSecretSyncMu.Lock()
	observedSyncUIDs = map[types.UID]struct{}{}
	observedSyncOrder = nil
	externalSecretSyncMu.Unlock()

	for _, c := range []prometheus.Collector{
		kennelReconcileTotal,
		kennelPhaseGauge,
		externalSecretSyncSeconds,
		gatewayKeyCreatedTotal,
		userReconcileTotal,
		namespaceTerminatingSeconds,
	} {
		if c != nil {
			ctrlmetrics.Registry.Unregister(c)
		}
	}
	registerOperatorMetrics()
}
