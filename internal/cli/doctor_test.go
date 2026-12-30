package cli

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestDoctorAllPassAndWarnDoesNotFail(t *testing.T) {
	subject := "okta|alice@example.com"
	ns := identity.NamespaceForSubject(subject)

	nsObj := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
	userObj := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: subject, Email: "alice@example.com"},
		Status: agentfarmv1alpha1.UserStatus{
			Namespace: ns,
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Reconciled"},
			},
		},
	}
	fakeClient := newFakeKubeClient(t, nsObj, userObj)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("health probes should not send Authorization header")
		}
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/readyz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ready"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// All checks PASS including auth-token (never printing token value!)
	const secretToken = "doctor-super-secret-token"
	app, stdout, stderr := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            secretToken,
	}, srv.Client())
	app.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	code := app.Run(context.Background(), []string{"doctor", "--subject", subject})
	if code != 0 {
		t.Fatalf("expected exit 0 when all checks pass, got %d; stderr=%q\nstdout=%s", code, stderr.String(), stdout.String())
	}
	out := stdout.String()
	if strings.Contains(out, secretToken) {
		t.Fatalf("doctor must never print token value")
	}
	for _, checkName := range []string{"kubeconfig", "namespace", "user", "controlplane-healthz", "controlplane-readyz", "auth-token"} {
		if !strings.Contains(out, checkName) {
			t.Errorf("expected check %q in doctor output:\n%s", checkName, out)
		}
	}

	// Missing token produces WARN but STILL exits 0
	appWarn, stdoutWarn, stderrWarn := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
	}, srv.Client())
	appWarn.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	code = appWarn.Run(context.Background(), []string{"doctor", "-n", ns, "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0 when auth-token is WARN, got %d; stderr=%q", code, stderrWarn.String())
	}
	var report doctorReport
	if err := json.Unmarshal(stdoutWarn.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdoutWarn.String())
	}
	if !report.Healthy {
		t.Fatalf("expected Healthy=true when only WARN occurred: %+v", report)
	}
	var foundWarn bool
	for _, c := range report.Checks {
		if c.Name == "auth-token" && c.Status == "WARN" {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected auth-token WARN in checks: %+v", report.Checks)
	}
}

func TestDoctorFailuresReturnExit1(t *testing.T) {
	ns := "u-broken"
	nsObj := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
		Status:     corev1.NamespaceStatus{Phase: corev1.NamespaceTerminating},
	}
	userObj := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: ns},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|broken", Email: "b@example.com"},
		Status: agentfarmv1alpha1.UserStatus{
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionFalse, Reason: "NamespaceTerminating"},
			},
		},
	}
	fakeClient := newFakeKubeClient(t, nsObj, userObj)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		case "/readyz":
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"not ready"}`))
		}
	}))
	defer srv.Close()

	app, stdout, _ := newTestApp(map[string]string{
		"AGENTFARM_CONTROLPLANE_URL": srv.URL,
		"AGENTFARM_TOKEN":            "tok",
	}, srv.Client())
	app.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	code := app.Run(context.Background(), []string{"doctor", "-n", ns, "--json"})
	if code != 1 {
		t.Fatalf("expected exit 1 on failing checks, got %d", code)
	}
	var report doctorReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdout.String())
	}
	if report.Healthy {
		t.Fatalf("expected Healthy=false")
	}
	statusByCheck := map[string]string{}
	for _, c := range report.Checks {
		statusByCheck[c.Name] = c.Status
	}
	if statusByCheck["kubeconfig"] != "PASS" {
		t.Errorf("expected kubeconfig PASS, got %q", statusByCheck["kubeconfig"])
	}
	if statusByCheck["namespace"] != "FAIL" {
		t.Errorf("expected namespace FAIL, got %q", statusByCheck["namespace"])
	}
	if statusByCheck["user"] != "FAIL" {
		t.Errorf("expected user FAIL, got %q", statusByCheck["user"])
	}
	if statusByCheck["controlplane-healthz"] != "PASS" {
		t.Errorf("expected controlplane-healthz PASS, got %q", statusByCheck["controlplane-healthz"])
	}
	if statusByCheck["controlplane-readyz"] != "FAIL" {
		t.Errorf("expected controlplane-readyz FAIL, got %q", statusByCheck["controlplane-readyz"])
	}

	// Kube client factory error -> exit 1
	appKubeErr, stdoutKubeErr, _ := newTestApp(nil, nil)
	appKubeErr.KubeClientFactory = func(string) (client.Client, error) {
		return nil, errors.New("no kubeconfig found")
	}
	if code := appKubeErr.Run(context.Background(), []string{"doctor"}); code != 1 {
		t.Fatalf("expected exit 1 on kubeconfig error, got %d", code)
	}
	if !strings.Contains(stdoutKubeErr.String(), "FAIL") {
		t.Fatalf("expected FAIL in doctor output:\n%s", stdoutKubeErr.String())
	}

	// Minimal doctor without namespace or controlplane URL forwards --kubeconfig and passes with WARN
	var gotKubeconfigPath string
	appMin, stdoutMin, stderrMin := newTestApp(nil, nil)
	appMin.KubeClientFactory = func(path string) (client.Client, error) {
		gotKubeconfigPath = path
		return fakeClient, nil
	}
	if code := appMin.Run(context.Background(), []string{"doctor", "--kubeconfig", "/tmp/custom-kubeconfig"}); code != 0 {
		t.Fatalf("expected exit 0 for minimal doctor, got %d; stderr=%q\nstdout=%s", code, stderrMin.String(), stdoutMin.String())
	}
	if gotKubeconfigPath != "/tmp/custom-kubeconfig" {
		t.Fatalf("expected kubeconfig path forwarded, got %q", gotKubeconfigPath)
	}
}
