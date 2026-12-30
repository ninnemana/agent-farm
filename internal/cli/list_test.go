package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func newFakeKubeClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add agentfarmv1alpha1: %v", err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
}

func TestListTableSortedAndSubjectDerivation(t *testing.T) {
	subject := "okta|alice@example.com"
	ns := identity.NamespaceForSubject(subject)
	exp := metav1.NewTime(time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC))

	kBeta := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "zeta-box", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "default", Owner: subject, OperatingMode: agentfarmv1alpha1.OperatingModeSuspended},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase: agentfarmv1alpha1.KennelPhaseSuspended,
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionFalse, Reason: "Suspended"},
			},
		},
	}
	kAlpha := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "alpha-box", Namespace: ns},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "default", Owner: subject, OperatingMode: agentfarmv1alpha1.OperatingModeRunning},
		Status: agentfarmv1alpha1.KennelStatus{
			Phase:     agentfarmv1alpha1.KennelPhaseReady,
			ExpiresAt: &exp,
			APIURL:    "https://router.example.com/alpha-box",
			Conditions: []metav1.Condition{
				{Type: "Ready", Status: metav1.ConditionTrue, Reason: "SandboxReady"},
			},
		},
	}
	kOtherNS := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "other-box", Namespace: "u-someoneelse"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "default", Owner: "okta|bob"},
	}

	fakeClient := newFakeKubeClient(t, kBeta, kAlpha, kOtherNS)
	app, stdout, stderr := newTestApp(nil, nil)
	app.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }

	code := app.Run(context.Background(), []string{"list", "--subject", subject})
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stderr=%q", code, stderr.String())
	}
	out := stdout.String()
	for _, header := range []string{"NAME", "PHASE", "READY", "MODE", "EXPIRES", "API_URL"} {
		if !strings.Contains(out, header) {
			t.Errorf("expected table header %q in:\n%s", header, out)
		}
	}
	alphaIdx := strings.Index(out, "alpha-box")
	zetaIdx := strings.Index(out, "zeta-box")
	if alphaIdx < 0 || zetaIdx < 0 || alphaIdx > zetaIdx {
		t.Fatalf("expected alpha-box before zeta-box in sorted output:\n%s", out)
	}
	if strings.Contains(out, "other-box") {
		t.Fatalf("should not list kennels from another namespace:\n%s", out)
	}
	if !strings.Contains(out, "https://router.example.com/alpha-box") || !strings.Contains(out, "2026-02-01T12:00:00Z") {
		t.Fatalf("expected APIURL and ExpiresAt in output:\n%s", out)
	}

	// JSON output via -n
	appJSON, stdoutJSON, stderrJSON := newTestApp(nil, nil)
	appJSON.KubeClientFactory = func(string) (client.Client, error) { return fakeClient, nil }
	code = appJSON.Run(context.Background(), []string{"list", "-n", ns, "--json"})
	if code != 0 {
		t.Fatalf("expected exit 0 for --json, got %d; stderr=%q", code, stderrJSON.String())
	}
	var items []listItem
	if err := json.Unmarshal(stdoutJSON.Bytes(), &items); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, stdoutJSON.String())
	}
	if len(items) != 2 || items[0].Name != "alpha-box" || items[1].Name != "zeta-box" {
		t.Fatalf("unexpected JSON items: %+v", items)
	}
	if items[0].Ready != "True" || items[0].Phase != "Ready" || items[0].APIURL != "https://router.example.com/alpha-box" {
		t.Fatalf("unexpected first item: %+v", items[0])
	}
}

func TestListValidationAndKubeError(t *testing.T) {
	// Missing namespace and subject
	app, _, _ := newTestApp(nil, nil)
	if code := app.Run(context.Background(), []string{"list"}); code != 2 {
		t.Fatalf("expected exit 2 when neither --namespace nor --subject is set, got %d", code)
	}

	// Conflicting --namespace and --subject
	appConflict, _, _ := newTestApp(nil, nil)
	if code := appConflict.Run(context.Background(), []string{"list", "-n", "u-wrong", "--subject", "okta|alice"}); code != 2 {
		t.Fatalf("expected exit 2 on conflicting namespace/subject, got %d", code)
	}

	// Kube client failure returns exit 1
	appErr, _, stderr := newTestApp(nil, nil)
	appErr.KubeClientFactory = func(string) (client.Client, error) {
		return nil, errors.New("kubeconfig unreadable")
	}
	if code := appErr.Run(context.Background(), []string{"list", "-n", "u-alice"}); code != 1 {
		t.Fatalf("expected exit 1 on kube error, got %d; stderr=%q", code, stderr.String())
	}
}
