package controlplane

import (
	"context"
	"errors"
	"strings"
	"testing"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type stubSecretsWriter struct {
	gotPath    string
	gotPayload map[string]string
	err        error
}

func (w *stubSecretsWriter) WriteMCPCredentials(_ context.Context, backendPath string, payload map[string]string) error {
	w.gotPath = backendPath
	w.gotPayload = make(map[string]string, len(payload))
	for k, v := range payload {
		w.gotPayload[k] = v
	}
	return w.err
}

func TestService_SetUserCredentials(t *testing.T) {
	svc, cl, _ := newTestService(t)
	ctx := context.Background()
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)

	// Validation errors (never echoing secret bytes).
	if err := svc.SetUserCredentials(ctx, Caller{}, "proj-1", []byte(`{"type":"service_account"}`)); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty subject err = %v, want ErrInvalidArgument", err)
	}
	if err := svc.SetUserCredentials(ctx, alice, "   ", []byte(`{"type":"service_account"}`)); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty projectID err = %v, want ErrInvalidArgument", err)
	}
	if err := svc.SetUserCredentials(ctx, alice, "proj-1", nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty json err = %v, want ErrInvalidArgument", err)
	}
	badSecret := []byte(`{not-valid-json-PRIVATE_KEY_SUPER_SECRET`)
	err := svc.SetUserCredentials(ctx, alice, "proj-1", badSecret)
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("invalid json err = %v, want ErrInvalidArgument", err)
	}
	if strings.Contains(err.Error(), "PRIVATE_KEY_SUPER_SECRET") {
		t.Fatal("CRITICAL: secret bytes leaked in validation error")
	}

	// Create secret.
	creds1 := []byte(`{"type":"service_account","private_key":"secret-v1"}`)
	if err := svc.SetUserCredentials(ctx, alice, "gcp-proj-1", creds1); err != nil {
		t.Fatalf("SetUserCredentials create failed: %v", err)
	}
	var sec corev1.Secret
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: UserCredentialsSecretName}, &sec); err != nil {
		t.Fatalf("Get user-credentials secret: %v", err)
	}
	if sec.Labels["agentfarm.dev/managed-by"] != "sandbox-controlplane" {
		t.Fatalf("unexpected secret labels: %+v", sec.Labels)
	}
	if string(sec.Data["projectID"]) != "gcp-proj-1" {
		t.Fatalf("projectID = %q, want gcp-proj-1", string(sec.Data["projectID"]))
	}
	if string(sec.Data["secret-access-credentials"]) != string(creds1) {
		t.Fatalf("unexpected secret-access-credentials data")
	}

	// Upsert updates existing secret.
	creds2 := []byte(`{"type":"service_account","private_key":"secret-v2"}`)
	if err := svc.SetUserCredentials(ctx, alice, "gcp-proj-2", creds2); err != nil {
		t.Fatalf("SetUserCredentials update failed: %v", err)
	}
	var sec2 corev1.Secret
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: UserCredentialsSecretName}, &sec2); err != nil {
		t.Fatalf("Get updated user-credentials secret: %v", err)
	}
	if string(sec2.Data["projectID"]) != "gcp-proj-2" || string(sec2.Data["secret-access-credentials"]) != string(creds2) {
		t.Fatalf("secret not updated cleanly: projectID=%q", string(sec2.Data["projectID"]))
	}
}

func TestService_WriteMCPCredentials(t *testing.T) {
	ctx := context.Background()
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	aliceHash := strings.TrimPrefix(aliceNS, "u-")

	bob := Caller{Subject: "okta|bob", Email: "bob@example.com"}
	bobNS := identity.NamespaceForSubject(bob.Subject)
	bobHash := strings.TrimPrefix(bobNS, "u-")

	aliceUser := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: aliceNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: alice.Subject, Email: alice.Email, Team: "Platform"},
	}
	bobUser := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: bobNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: bob.Subject, Email: bob.Email, Team: ""},
	}

	svc, _, _ := newTestService(t, aliceUser, bobUser)

	// Unconfigured writer -> ErrFailedPrecondition.
	if _, err := svc.WriteMCPCredentials(ctx, alice, map[string]string{"GITHUB_TOKEN": "ghp_secret"}); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("nil SecretsWriter err = %v, want ErrFailedPrecondition", err)
	}

	writer := &stubSecretsWriter{}
	svc.SecretsWriter = writer

	// Empty payload -> ErrInvalidArgument.
	if _, err := svc.WriteMCPCredentials(ctx, alice, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty payload err = %v, want ErrInvalidArgument", err)
	}
	// Missing User -> ErrNotFound.
	carol := Caller{Subject: "okta|carol", Email: "carol@example.com"}
	if _, err := svc.WriteMCPCredentials(ctx, carol, map[string]string{"TOKEN": "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user err = %v, want ErrNotFound", err)
	}

	// User with team -> teams/<lowercased-team>/users/<hash>/mcp (matching internal/controller/secrets.go).
	path, err := svc.WriteMCPCredentials(ctx, alice, map[string]string{"GITHUB_TOKEN": "ghp_secret"})
	if err != nil {
		t.Fatalf("WriteMCPCredentials alice failed: %v", err)
	}
	wantAlicePath := "teams/platform/users/" + aliceHash + "/mcp"
	if path != wantAlicePath || writer.gotPath != wantAlicePath {
		t.Fatalf("got path=%q (writer=%q), want %q", path, writer.gotPath, wantAlicePath)
	}
	if writer.gotPayload["GITHUB_TOKEN"] != "ghp_secret" {
		t.Fatalf("unexpected payload written: %+v", writer.gotPayload)
	}

	// User without team -> users/<hash>/mcp (matching internal/controller/secrets.go).
	bobPath, err := svc.WriteMCPCredentials(ctx, bob, map[string]string{"LINEAR_KEY": "lin_123"})
	if err != nil {
		t.Fatalf("WriteMCPCredentials bob failed: %v", err)
	}
	wantBobPath := "users/" + bobHash + "/mcp"
	if bobPath != wantBobPath || writer.gotPath != wantBobPath {
		t.Fatalf("got bob path=%q (writer=%q), want %q", bobPath, writer.gotPath, wantBobPath)
	}
}
