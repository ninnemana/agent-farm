package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestWhyDiagnosesFirstBlockingFalseCondition(t *testing.T) {
	ns := "u-alice"
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|alice", Email: "alice@example.com"},
		Status: agentfarmv1alpha1.UserStatus{
			Namespace: ns,
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Reconciled", Message: "Namespace ready"},
			},
		},
	}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "broken-box", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "default", Owner: "okta|alice", OperatingMode: agentfarmv1alpha1.OperatingModeRunning},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseProvisioning,
			Conditions: []metav1.Condition{
				// Deliberately out of dependency order to verify deterministic dependency walk
				{Type: "Ready", Status: metav1.ConditionFalse, Reason: "DependenciesNotReady", Message: "Waiting on gateway key"},
				{Type: "PresetsReady", Status: metav1.ConditionFalse, Reason: "Waiting", Message: "Waiting"},
				{Type: "GatewayKeyReady", Status: metav1.ConditionFalse, Reason: "LLMNamespaceNotFound", Message: "namespace llm does not exist"},
				{Type: "CredentialsSynced", Status: metav1.ConditionTrue, Reason: "ExternalSecretReady", Message: "Synced"},
			},
		},
	}

	fakeClient := newFakeKubeClient(t, user, kennel)
	app, stdout, stderr := newTestApp(nil, nil)
	app.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	code := app.Run(context.Background(), []string{"why", "broken-box", "-n", ns})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderr.String())
	}
	out := stdout.String()

	// Verify dependency order in printed conditions
	credIdx := strings.Index(out, "CredentialsSynced")
	gwIdx := strings.Index(out, "GatewayKeyReady")
	presetIdx := strings.Index(out, "PresetsReady")
	readyIdx := strings.Index(out, "Ready")
	if credIdx < 0 || gwIdx < 0 || presetIdx < 0 || readyIdx < 0 {
		t.Fatalf("missing expected conditions in output:\n%s", out)
	}
	if !(credIdx < gwIdx && gwIdx < presetIdx) {
		t.Fatalf("conditions not printed in dependency order:\n%s", out)
	}
	if !strings.Contains(out, "Root Cause") || !strings.Contains(out, "LLMNamespaceNotFound") || !strings.Contains(out, "namespace llm does not exist") {
		t.Fatalf("expected GatewayKeyReady root cause highlighted in output:\n%s", out)
	}

	// Verify JSON output
	appJSON, stdoutJSON, stderrJSON := newTestApp(nil, nil)
	appJSON.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }
	code = appJSON.Run(context.Background(), []string{"why", "broken-box", "-n", ns, "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0 for --json, got %d; stderr=%q", code, stderrJSON.String())
	}
	var report whyReport
	if err := json.Unmarshal(stdoutJSON.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdoutJSON.String())
	}
	if report.Healthy {
		t.Fatalf("expected Healthy=false")
	}
	if report.RootCause == nil || report.RootCause.Type != "GatewayKeyReady" || report.RootCause.Reason != "LLMNamespaceNotFound" {
		t.Fatalf("unexpected RootCause: %+v", report.RootCause)
	}
	if !report.User.Found || report.User.Ready == nil || report.User.Ready.Status != "True" {
		t.Fatalf("unexpected User summary: %+v", report.User)
	}
}

func TestWhyHealthyKennelWithExpiringSoon(t *testing.T) {
	ns := "u-bob"
	exp := metav1.NewTime(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "healthy-box", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "default", Owner: "okta|bob", OperatingMode: agentfarmv1alpha1.OperatingModeRunning},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase:      agentfarmv1alpha1.KennelPhaseReady,
			ExpiresAt:  &exp,
			APIURL:     "https://router.example.com/healthy-box",
			SandboxRef: &corev1.LocalObjectReference{Name: "healthy-box"},
			Conditions: []metav1.Condition{
				{Type: "CredentialsSynced", Status: metav1.ConditionTrue, Reason: "ExternalSecretReady"},
				{Type: "GatewayKeyReady", Status: metav1.ConditionTrue, Reason: "GatewayKeyProvisioned"},
				{Type: "PresetsReady", Status: metav1.ConditionTrue, Reason: "PresetsSynced"},
				{Type: "SandboxReady", Status: metav1.ConditionTrue, Reason: "SandboxReady"},
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "SandboxReady"},
				{Type: "ExpiringSoon", Status: metav1.ConditionTrue, Reason: "ExpiresWithin24h", Message: "Extend shutdownTime"},
			},
		},
	}

	// Note: no User CR exists in cluster — why should still succeed (best-effort User fetch)
	fakeClient := newFakeKubeClient(t, kennel)
	app, stdout, stderr := newTestApp(nil, nil)
	app.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	code := app.Run(context.Background(), []string{"why", "healthy-box", "-n", ns})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "Healthy") {
		t.Fatalf("expected Healthy diagnosis in output:\n%s", out)
	}
	if !strings.Contains(out, "ExpiringSoon") || !strings.Contains(out, "https://router.example.com/healthy-box") {
		t.Fatalf("expected ExpiringSoon and APIURL in output:\n%s", out)
	}
}

func TestWhyUserUnreadyAndValidation(t *testing.T) {
	ns := "u-charlie"
	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|charlie", Email: "c@example.com"},
		Status: agentfarmv1alpha1.UserStatus{
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionFalse, Reason: "NamespaceTerminating", Message: "Namespace is terminating"},
			},
		},
	}
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "stuck-box", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "default", Owner: "okta|charlie"},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhasePending},
	}

	fakeClient := newFakeKubeClient(t, user, kennel)
	app, stdout, stderr := newTestApp(nil, nil)
	app.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	code := app.Run(context.Background(), []string{"why", "stuck-box", "-n", ns, "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderr.String())
	}
	var report whyReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if report.Healthy || report.RootCause == nil || report.RootCause.Source != "User" || report.RootCause.Reason != "NamespaceTerminating" {
		t.Fatalf("expected User NamespaceTerminating root cause, got %+v", report.RootCause)
	}

	// Kennel not found -> exit 1
	appMissing, _, _ := newTestApp(nil, nil)
	appMissing.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }
	if code := appMissing.Run(context.Background(), []string{"why", "nope", "-n", ns}); code != 1 {
		t.Fatalf("expected exit 1 when kennel not found, got %d", code)
	}

	// Missing kennel name -> exit 2
	appUsage, _, _ := newTestApp(nil, nil)
	if code := appUsage.Run(context.Background(), []string{"why", "-n", ns}); code != 2 {
		t.Fatalf("expected exit 2 when kennel name missing, got %d", code)
	}
}

func TestWhyPrefersSpecificExtraConditionOverReady(t *testing.T) {
	ns := "u-dana"
	kennel := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "extra-box", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "default", Owner: "okta|dana"},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseFailed,
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionFalse, Reason: "Failed", Message: "Not ready"},
				{Type: "ProfileValid", Status: metav1.ConditionFalse, Reason: "TemplateNotFound", Message: "SandboxTemplate missing"},
			},
		},
	}

	fakeClient := newFakeKubeClient(t, kennel)
	app, stdout, stderr := newTestApp(nil, nil)
	app.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	if code := app.Run(context.Background(), []string{"why", "extra-box", "-n", ns, "--json"}); code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderr.String())
	}
	var report whyReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if report.RootCause == nil || report.RootCause.Type != "ProfileValid" || report.RootCause.Reason != "TemplateNotFound" {
		t.Fatalf("expected ProfileValid root cause over Ready, got %+v", report.RootCause)
	}
}
