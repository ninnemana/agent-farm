package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHealthService_ActivitySummaryAndRequestLookup(t *testing.T) {
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "platform"}
	bob := Caller{Subject: "okta|bob", Email: "bob@example.com", Team: "ml"}
	admin := Caller{Subject: "okta|admin", Email: "admin@example.com", Groups: []string{"platform-admins"}}

	aliceNS := identity.NamespaceForSubject(alice.Subject)
	bobNS := identity.NamespaceForSubject(bob.Subject)
	now := metav1.NewTime(time.Now().UTC())
	delTime := metav1.NewTime(time.Now().UTC().Add(-2 * time.Minute))

	kAliceReady := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "payments-api", Namespace: aliceNS},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject, RequestID: "req_alice_001"},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseReady,
			Conditions: []metav1.Condition{
				{Type: "CredentialsSynced", Status: metav1.ConditionTrue, Reason: "ExternalSecretReady", LastTransitionTime: now},
				{Type: "GatewayKeyReady", Status: metav1.ConditionTrue, Reason: "KeyIssued", LastTransitionTime: now},
				{Type: "PresetsReady", Status: metav1.ConditionTrue, Reason: "ConfigMapReady", LastTransitionTime: now},
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "SandboxReady", Message: "Sandbox ready", LastTransitionTime: now},
			},
		},
	}
	kAliceStuck := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "ml-eval",
			Namespace:         aliceNS,
			DeletionTimestamp: &delTime,
			Finalizers:        []string{"control-plane.agentfarm.dev/kennel-cleanup"},
		},
		Spec: agentfarmv1alpha1.KennelSpec{Profile: "python-ml", Owner: alice.Subject, RequestID: "req_alice_stuck"},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseDeleting,
			Conditions: []metav1.Condition{
				{
					Type:               "CredentialsSynced",
					Status:             metav1.ConditionFalse,
					Reason:             "BackendAuthExpired",
					Message:            "failed with Bearer supersecrettoken123 and af_k_1234567890abcdef",
					LastTransitionTime: now,
				},
				{
					Type:               "PresetsReady",
					Status:             metav1.ConditionUnknown,
					Reason:             "PresetsFailed",
					Message:            "dsn=postgres://user:topsecret@db.internal:5432/presets",
					LastTransitionTime: now,
				},
			},
		},
	}
	kBob := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "bob-job", Namespace: bobNS},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: bob.Subject, RequestID: "req_bob_001"},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseFailed,
			Conditions: []metav1.Condition{
				{Type: "GatewayKeyReady", Status: metav1.ConditionFalse, Reason: "LLMNamespaceNotFound", Message: "agw_sk_secret999 missing", LastTransitionTime: now},
			},
		},
	}

	evAlice := &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "ev-alice-1",
			Namespace:   aliceNS,
			Annotations: map[string]string{RequestIDAnnotationKey: "req_alice_stuck"},
		},
		InvolvedObject: corev1.ObjectReference{Kind: "Kennel", Name: "ml-eval", Namespace: aliceNS},
		Reason:         "QuotaExceeded",
		Message:        "blocked token=v2.k1.payload.sig and password=mysecretpass",
		LastTimestamp:  now,
		Source:         corev1.EventSource{Component: "kennel-operator"},
	}

	rqAlice := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "kennel-quota", Namespace: aliceNS},
		Spec: corev1.ResourceQuotaSpec{
			Hard: corev1.ResourceList{
				kennelCountResourceName: resource.MustParse("7"),
			},
		},
	}

	svc, _, _ := newTestService(t, kAliceReady, kAliceStuck, kBob, evAlice, rqAlice)
	svc.AdminGroups = []string{"platform-admins"}
	svc.OTelTraceURLTemplate = "https://otel.example.com/trace?requestId={requestID}"

	ctx := context.Background()

	// Alice sees only her namespace scope.
	aliceSummary, err := svc.GetActivitySummary(ctx, alice)
	if err != nil {
		t.Fatalf("GetActivitySummary alice: %v", err)
	}
	if aliceSummary.Scope != "namespace" {
		t.Fatalf("alice scope = %q, want namespace", aliceSummary.Scope)
	}
	if aliceSummary.Quota.Used != 2 || aliceSummary.Quota.Active != 1 || aliceSummary.Quota.Terminating != 1 || aliceSummary.Quota.Limit != 7 {
		t.Fatalf("unexpected alice quota: %+v", aliceSummary.Quota)
	}
	stuckMap := make(map[string]int)
	for _, s := range aliceSummary.StuckDependencies {
		stuckMap[s.Dependency] = s.Count
	}
	if stuckMap["CredentialsSynced"] != 1 || stuckMap["GatewayKeyReady"] != 0 || stuckMap["PresetsReady"] != 1 {
		t.Fatalf("unexpected alice stuck deps: %+v", stuckMap)
	}
	// Verify all secrets are redacted in events.
	for _, ev := range aliceSummary.Events {
		for _, forbidden := range []string{"supersecrettoken123", "af_k_1234567890abcdef", "topsecret", "v2.k1.payload.sig", "mysecretpass"} {
			if strings.Contains(ev.Message, forbidden) {
				t.Fatalf("event message leaked secret %q: %q", forbidden, ev.Message)
			}
		}
		if ev.Namespace != aliceNS {
			t.Fatalf("alice received foreign namespace event: %+v", ev)
		}
	}

	// Admin sees cluster-wide summary including Bob's stuck GatewayKeyReady.
	adminSummary, err := svc.GetActivitySummary(ctx, admin)
	if err != nil {
		t.Fatalf("GetActivitySummary admin: %v", err)
	}
	if adminSummary.Scope != "cluster" || adminSummary.Quota.Used != 3 {
		t.Fatalf("unexpected admin summary: scope=%q quota=%+v", adminSummary.Scope, adminSummary.Quota)
	}

	// RequestID lookup validation and escaping.
	if _, err := svc.LookupRequestID(ctx, alice, "bad id with spaces"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid requestID err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.LookupRequestID(ctx, alice, strings.Repeat("a", 129)); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("oversized requestID err = %v, want ErrInvalidArgument", err)
	}

	lookup, err := svc.LookupRequestID(ctx, alice, "req_alice_stuck")
	if err != nil {
		t.Fatalf("LookupRequestID: %v", err)
	}
	if lookup.OTelTraceURL != "https://otel.example.com/trace?requestId=req_alice_stuck" {
		t.Fatalf("otelTraceURL = %q", lookup.OTelTraceURL)
	}
	if len(lookup.Events) < 2 {
		t.Fatalf("expected >=2 correlated events, got %d: %+v", len(lookup.Events), lookup.Events)
	}

	// Alice cannot look up Bob's requestID.
	bobLookupByAlice, err := svc.LookupRequestID(ctx, alice, "req_bob_001")
	if err != nil {
		t.Fatalf("LookupRequestID bob by alice: %v", err)
	}
	if len(bobLookupByAlice.Events) != 0 {
		t.Fatalf("alice should not see bob's events: %+v", bobLookupByAlice.Events)
	}

	// Reject javascript: scheme in OTel template.
	if got := buildOTelTraceURL("javascript:alert({requestID})", "req_1"); got != "" {
		t.Fatalf("expected empty URL for javascript: template, got %q", got)
	}
}

func TestRedactSensitiveMessage_QuotedJSONAndCookies(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		forbidden []string
	}{
		{
			name:      "double-quoted password",
			input:     `login failed password="supersecret" user=alice`,
			forbidden: []string{"supersecret"},
		},
		{
			name:      "single-quoted client_secret",
			input:     `oauth exchange client_secret='abc-top-secret' failed`,
			forbidden: []string{"abc-top-secret"},
		},
		{
			name:      "json secret and token",
			input:     `{"secret":"json-secret-val","token":"secret123","ok":true}`,
			forbidden: []string{"json-secret-val", "secret123"},
		},
		{
			name:      "session cookie",
			input:     `Cookie: agentfarm_session=eyJhbGciOiJkaXIifQ.abc; agentfarm_csrf=csrf123`,
			forbidden: []string{"eyJhbGciOiJkaXIifQ.abc"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSensitiveMessage(tc.input)
			if !strings.Contains(got, redactedPlaceholder) {
				t.Fatalf("expected %q in redacted output, got %q", redactedPlaceholder, got)
			}
			for _, f := range tc.forbidden {
				if strings.Contains(got, f) {
					t.Fatalf("redacted output leaked %q: %q", f, got)
				}
			}
		})
	}
}
