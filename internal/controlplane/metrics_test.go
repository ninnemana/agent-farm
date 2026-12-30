package controlplane

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func counterValue(t *testing.T, c prometheus.Counter) float64 {
	t.Helper()
	var pb dto.Metric
	if err := c.Write(&pb); err != nil {
		t.Fatalf("write counter: %v", err)
	}
	return pb.GetCounter().GetValue()
}

func TestTokenMintMetricsByResult(t *testing.T) {
	resetMetricsForTest()
	ctx := context.Background()

	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	bobNS := identity.NamespaceForSubject("okta|bob")
	now := metav1.NewTime(time.Now())

	readyKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "work", Namespace: aliceNS, UID: types.UID("uid-work")},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: alice.Subject, Profile: "default"},
	}
	foreignOwnerKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: aliceNS, UID: types.UID("uid-foreign")},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: "okta|other", Profile: "default"},
	}
	deletingKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "dying",
			Namespace:         aliceNS,
			UID:               types.UID("uid-dying"),
			DeletionTimestamp: &now,
			Finalizers:        []string{"control-plane.agentfarm.dev/kennel-cleanup"},
		},
		Spec: agentfarmv1alpha1.KennelSpec{Owner: alice.Subject, Profile: "default"},
	}
	emptyUIDKennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "nouid", Namespace: aliceNS},
		Spec:       agentfarmv1alpha1.KennelSpec{Owner: alice.Subject, Profile: "default"},
	}

	svc, _, _ := newTestService(t, readyKennel, foreignOwnerKennel, deletingKennel, emptyUIDKennel)

	// success: sandbox-scoped + route-scoped (2)
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "work"}); err != nil {
		t.Fatalf("MintToken sandbox-scoped: %v", err)
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{
		Namespace: aliceNS, KennelName: "work", Port: 8080, Method: "GET", Path: "/api/status",
	}); err != nil {
		t.Fatalf("MintToken route-scoped: %v", err)
	}

	// denied: wrong namespace + foreign owner (2)
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: bobNS, KennelName: "work"}); err == nil {
		t.Fatal("expected denied for wrong namespace")
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "foreign"}); err == nil {
		t.Fatal("expected denied for foreign owner")
	}

	// invalid: missing subject, bad port, missing method/path (3)
	if _, err := svc.MintToken(ctx, Caller{}, MintTokenRequest{Namespace: aliceNS, KennelName: "work"}); err == nil {
		t.Fatal("expected invalid for missing subject")
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "work", Port: 70000, Method: "GET", Path: "/"}); err == nil {
		t.Fatal("expected invalid for port out of range")
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "work", Port: 8080}); err == nil {
		t.Fatal("expected invalid for missing method/path")
	}

	// not_found (1)
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "missing"}); err == nil {
		t.Fatal("expected not_found")
	}

	// precondition_failed (1)
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "dying"}); err == nil {
		t.Fatal("expected precondition_failed")
	}

	// error (1)
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "nouid"}); err == nil {
		t.Fatal("expected error for empty UID kennel")
	}

	want := map[string]float64{
		TokenMintResultSuccess:            2,
		TokenMintResultDenied:             2,
		TokenMintResultInvalid:            3,
		TokenMintResultNotFound:           1,
		TokenMintResultPreconditionFailed: 1,
		TokenMintResultError:              1,
	}
	for res, expected := range want {
		if got := counterValue(t, tokenMintTotal.WithLabelValues(res)); got != expected {
			t.Errorf("agentfarm_token_mint_total{result=%q} = %v, want %v", res, got, expected)
		}
	}

	// CreateSandbox and ResumeSandbox also mint sandbox tokens and record success.
	if _, err := svc.CreateSandbox(ctx, alice, CreateSandboxRequest{Profile: "default", Name: "created"}); err != nil {
		t.Fatalf("CreateSandbox: %v", err)
	}
	if _, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: aliceNS, KennelName: "created"}); err != nil {
		t.Fatalf("ResumeSandbox: %v", err)
	}
	if got := counterValue(t, tokenMintTotal.WithLabelValues(TokenMintResultSuccess)); got != 4 {
		t.Errorf("agentfarm_token_mint_total{result=\"success\"} after Create+Resume = %v, want 4", got)
	}

	// Verify metric is registered on DefaultGatherer with bounded result label only.
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("DefaultGatherer.Gather: %v", err)
	}
	found := false
	for _, mf := range families {
		if mf.GetName() != "agentfarm_token_mint_total" {
			continue
		}
		found = true
		for _, m := range mf.GetMetric() {
			if len(m.GetLabel()) != 1 || m.GetLabel()[0].GetName() != "result" {
				t.Errorf("unexpected labels on agentfarm_token_mint_total: %v", m.GetLabel())
			}
			if _, ok := want[m.GetLabel()[0].GetValue()]; !ok {
				t.Errorf("unbounded result label value: %q", m.GetLabel()[0].GetValue())
			}
		}
	}
	if !found {
		t.Fatal("agentfarm_token_mint_total not registered on prometheus.DefaultRegisterer")
	}
}

func TestMetricsHandlerServesPrometheusText(t *testing.T) {
	resetMetricsForTest()
	RecordTokenMint(TokenMintResultSuccess)
	RecordTokenMint("unexpected-unbounded-value")

	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	rec := httptest.NewRecorder()
	MetricsHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `agentfarm_token_mint_total{result="success"} 1`) {
		t.Fatalf("metrics response missing expected success counter:\n%s", body)
	}
	if !strings.Contains(body, `agentfarm_token_mint_total{result="error"} 1`) {
		t.Fatalf("metrics response missing normalized error counter:\n%s", body)
	}
	if strings.Contains(body, "unexpected-unbounded-value") {
		t.Fatalf("metrics response leaked unbounded label value:\n%s", body)
	}
}
