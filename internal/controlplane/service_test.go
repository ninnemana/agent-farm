package controlplane

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/agent-sandbox/sandbox-router/authz"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func newTestService(t *testing.T, objs ...client.Object) (*Service, client.Client, *authz.ScopedTokenAuthorizer) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}

	var uidSeq atomic.Int64
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetUID() == "" {
					obj.SetUID(types.UID(fmt.Sprintf("uid-%d", uidSeq.Add(1))))
				}
				return c.Create(ctx, obj, opts...)
			},
		}).
		Build()

	minter, err := GenerateTokenMinter("test-kid", time.Hour)
	if err != nil {
		t.Fatalf("GenerateTokenMinter: %v", err)
	}
	keySet, err := minter.KeySetJSON()
	if err != nil {
		t.Fatalf("KeySetJSON: %v", err)
	}
	keys, err := authz.ParseScopedTokenVerificationKeys(keySet)
	if err != nil {
		t.Fatalf("ParseScopedTokenVerificationKeys: %v", err)
	}
	authorizer, err := authz.NewScopedTokenAuthorizer(authz.ScopedTokenOptions{
		VerificationKeys: keys,
	})
	if err != nil {
		t.Fatalf("NewScopedTokenAuthorizer: %v", err)
	}

	return &Service{Client: cl, Minter: minter}, cl, authorizer
}

func TestService_OnboardUser(t *testing.T) {
	svc, cl, _ := newTestService(t)
	ctx := context.Background()
	alice := Caller{
		Subject:     "okta|alice",
		Email:       "alice@example.com",
		Team:        "platform",
		DisplayName: "Alice",
	}

	// Validation errors.
	if _, err := svc.OnboardUser(ctx, Caller{Email: "alice@example.com"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("missing subject err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.OnboardUser(ctx, Caller{Subject: "okta|alice"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("missing email err = %v, want ErrInvalidArgument", err)
	}

	// Create User.
	u, err := svc.OnboardUser(ctx, alice)
	if err != nil {
		t.Fatalf("OnboardUser failed: %v", err)
	}
	wantNS := identity.NamespaceForSubject(alice.Subject)
	if u.Name != wantNS {
		t.Fatalf("User.Name = %q, want %q", u.Name, wantNS)
	}
	if u.Spec.Subject != alice.Subject || u.Spec.Email != alice.Email || u.Spec.Team != alice.Team || u.Spec.DisplayName != alice.DisplayName {
		t.Fatalf("unexpected User.Spec: %+v", u.Spec)
	}

	// Idempotent second call.
	u2, err := svc.OnboardUser(ctx, alice)
	if err != nil {
		t.Fatalf("second OnboardUser failed: %v", err)
	}
	if u2.UID != u.UID {
		t.Fatalf("second OnboardUser UID = %q, want %q", u2.UID, u.UID)
	}

	// Conflict if pre-existing User with same name has a different Subject.
	bob := Caller{Subject: "okta|bob", Email: "bob@example.com"}
	bobNS := identity.NamespaceForSubject(bob.Subject)
	conflict := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: bobNS},
		Spec:       agentfarmv1alpha1.UserSpec{Subject: "okta|other", Email: "other@example.com"},
	}
	if err := cl.Create(ctx, conflict); err != nil {
		t.Fatalf("seed conflict user: %v", err)
	}
	if _, err := svc.OnboardUser(ctx, bob); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("subject collision err = %v, want ErrAlreadyExists", err)
	}
}

func TestService_CreateSandbox(t *testing.T) {
	svc, cl, authorizer := newTestService(t)
	ctx := context.Background()
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)

	// Validation cases.
	for _, tc := range []struct {
		name   string
		caller Caller
		req    CreateSandboxRequest
	}{
		{name: "empty subject", caller: Caller{}, req: CreateSandboxRequest{Profile: "go", Name: "box"}},
		{name: "empty profile", caller: alice, req: CreateSandboxRequest{Name: "box"}},
		{name: "empty name", caller: alice, req: CreateSandboxRequest{Profile: "go"}},
		{name: "invalid DNS-1123 name", caller: alice, req: CreateSandboxRequest{Profile: "go", Name: "Invalid_Name!"}},
		{name: "gitRef without repoURL", caller: alice, req: CreateSandboxRequest{Profile: "go", Name: "box", GitRef: "main"}},
	} {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if _, err := svc.CreateSandbox(ctx, tc.caller, tc.req); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err = %v, want ErrInvalidArgument", err)
			}
		})
	}

	// Happy path with MCPServerNames and Presets.
	req := CreateSandboxRequest{
		Profile:        "golang-1.27",
		Name:           "dev-box",
		RepoURL:        "https://github.com/agent-farm/agent-farm",
		GitRef:         "main",
		MCPServerNames: []string{"github", "linear"},
		Presets:        []string{"preset-1"},
	}
	resp, err := svc.CreateSandbox(ctx, alice, req)
	if err != nil {
		t.Fatalf("CreateSandbox failed: %v", err)
	}
	if resp.Namespace != aliceNS || resp.KennelName != "dev-box" {
		t.Fatalf("unexpected resp: %+v", resp)
	}
	if resp.Token == "" || resp.ExpiresAtUnix <= time.Now().Unix() {
		t.Fatalf("invalid token/expiry in resp: %+v", resp)
	}

	// Verify Kennel CR persisted properly.
	var k agentfarmv1alpha1.Kennel
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: "dev-box"}, &k); err != nil {
		t.Fatalf("Get Kennel: %v", err)
	}
	if k.Spec.Owner != alice.Subject || k.Spec.Profile != "golang-1.27" || k.Spec.OperatingMode != agentfarmv1alpha1.OperatingModeRunning {
		t.Fatalf("unexpected Kennel.Spec: %+v", k.Spec)
	}
	if k.Spec.Credentials == nil || len(k.Spec.Credentials.MCPServerNames) != 2 {
		t.Fatalf("expected Credentials.MCPServerNames populated, got %+v", k.Spec.Credentials)
	}

	// Verify minted token authorizes against router authorizer for this Kennel UID.
	httpReq := httptest.NewRequest(http.MethodGet, "http://router.local/health", nil)
	httpReq.Header.Set("Authorization", "Bearer "+resp.Token)
	if err := authorizer.Authorize(ctx, httpReq, authz.AuthorizationTarget{
		Namespace:   aliceNS,
		SandboxName: "dev-box",
		SandboxUID:  string(k.UID),
		Port:        8080,
		Method:      http.MethodGet,
		Path:        "/health",
	}); err != nil {
		t.Fatalf("Authorize CreateSandbox token failed: %v", err)
	}

	// Idempotent second call for same owner.
	resp2, err := svc.CreateSandbox(ctx, alice, req)
	if err != nil {
		t.Fatalf("idempotent CreateSandbox failed: %v", err)
	}
	if resp2.Namespace != aliceNS || resp2.KennelName != "dev-box" || resp2.Token == "" {
		t.Fatalf("unexpected idempotent resp: %+v", resp2)
	}

	// Existing Kennel owned by someone else returns ErrAlreadyExists.
	foreign := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "taken-box", Namespace: aliceNS, UID: "uid-foreign"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|mallory"},
	}
	if err := cl.Create(ctx, foreign); err != nil {
		t.Fatalf("seed foreign kennel: %v", err)
	}
	if _, err := svc.CreateSandbox(ctx, alice, CreateSandboxRequest{Profile: "go", Name: "taken-box"}); !errors.Is(err, ErrAlreadyExists) {
		t.Fatalf("foreign owner err = %v, want ErrAlreadyExists", err)
	}

	// Without MCPServerNames, Credentials remains nil.
	if _, err := svc.CreateSandbox(ctx, alice, CreateSandboxRequest{Profile: "go", Name: "minimal-box"}); err != nil {
		t.Fatalf("minimal CreateSandbox failed: %v", err)
	}
	var minimal agentfarmv1alpha1.Kennel
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: "minimal-box"}, &minimal); err != nil {
		t.Fatalf("Get minimal Kennel: %v", err)
	}
	if minimal.Spec.Credentials != nil {
		t.Fatalf("expected nil Credentials when MCPServerNames empty, got %+v", minimal.Spec.Credentials)
	}

	// Empty UID after Create must fail rather than minting an unbound token.
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = agentfarmv1alpha1.AddToScheme(scheme)
	noUIDClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	noUIDSvc := &Service{Client: noUIDClient, Minter: svc.Minter}
	if _, err := noUIDSvc.CreateSandbox(ctx, alice, CreateSandboxRequest{Profile: "go", Name: "no-uid"}); err == nil {
		t.Fatal("expected error when created kennel has empty UID")
	}
}

func TestService_ResumeSandbox(t *testing.T) {
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	bobNS := identity.NamespaceForSubject("okta|bob")
	now := metav1.Now()

	suspended := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "sleepy", Namespace: aliceNS, UID: "uid-sleepy"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: alice.Subject, OperatingMode: agentfarmv1alpha1.OperatingModeSuspended},
	}
	foreignOwner := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "not-mine", Namespace: aliceNS, UID: "uid-not-mine"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|other", OperatingMode: agentfarmv1alpha1.OperatingModeSuspended},
	}
	deleting := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "dying", Namespace: aliceNS, UID: "uid-dying", DeletionTimestamp: &now, Finalizers: []string{"test/finalizer"}},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: alice.Subject, OperatingMode: agentfarmv1alpha1.OperatingModeSuspended},
	}

	svc, cl, authorizer := newTestService(t, suspended, foreignOwner, deleting)
	ctx := context.Background()

	// Validation & authz checks.
	if _, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: "", KennelName: "sleepy"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty ns err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: bobNS, KennelName: "sleepy"}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong ns err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: aliceNS, KennelName: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing kennel err = %v, want ErrNotFound", err)
	}
	if _, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: aliceNS, KennelName: "not-mine"}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong owner err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: aliceNS, KennelName: "dying"}); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("deleting kennel err = %v, want ErrFailedPrecondition", err)
	}

	// Happy path patches OperatingMode to Running and returns valid token.
	resp, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: aliceNS, KennelName: "sleepy"})
	if err != nil {
		t.Fatalf("ResumeSandbox failed: %v", err)
	}
	var updated agentfarmv1alpha1.Kennel
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: "sleepy"}, &updated); err != nil {
		t.Fatalf("Get sleepy: %v", err)
	}
	if updated.Spec.OperatingMode != agentfarmv1alpha1.OperatingModeRunning {
		t.Fatalf("OperatingMode = %q, want Running", updated.Spec.OperatingMode)
	}
	httpReq := httptest.NewRequest(http.MethodGet, "http://router.local/", nil)
	httpReq.Header.Set("Authorization", "Bearer "+resp.Token)
	if err := authorizer.Authorize(ctx, httpReq, authz.AuthorizationTarget{
		Namespace:   aliceNS,
		SandboxName: "sleepy",
		SandboxUID:  "uid-sleepy",
		Port:        8080,
		Method:      http.MethodGet,
		Path:        "/",
	}); err != nil {
		t.Fatalf("Authorize ResumeSandbox token failed: %v", err)
	}

	// Second call is idempotent.
	if _, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: aliceNS, KennelName: "sleepy"}); err != nil {
		t.Fatalf("idempotent ResumeSandbox failed: %v", err)
	}
}

func TestService_MintToken(t *testing.T) {
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	bobNS := identity.NamespaceForSubject("okta|bob")
	now := metav1.Now()

	live := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "box", Namespace: aliceNS, UID: "uid-box"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: alice.Subject},
	}
	wrongOwner := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: aliceNS, UID: "uid-foreign"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: "okta|bob"},
	}
	deleting := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "deleting", Namespace: aliceNS, UID: "uid-deleting", DeletionTimestamp: &now, Finalizers: []string{"test/finalizer"}},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: alice.Subject},
	}

	svc, _, authorizer := newTestService(t, live, wrongOwner, deleting)
	ctx := context.Background()

	// Authz / precondition / validation errors.
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: bobNS, KennelName: "box"}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong namespace err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "foreign"}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong owner err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing kennel err = %v, want ErrNotFound", err)
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "deleting"}); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("deleting kennel err = %v, want ErrFailedPrecondition", err)
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "box", Port: 8080}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("partial route fields err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "box", Port: 70000, Method: "GET", Path: "/"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("out-of-range port err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "box", Port: 8080, Method: "GET", Path: "relative"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("relative path err = %v, want ErrInvalidArgument", err)
	}

	// Sandbox-scoped token when port/method/path are zero.
	sandboxResp, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "box"})
	if err != nil {
		t.Fatalf("MintToken sandbox-scoped failed: %v", err)
	}
	req1 := httptest.NewRequest(http.MethodDelete, "http://router.local/anything", nil)
	req1.Header.Set("Authorization", "Bearer "+sandboxResp.Token)
	if err := authorizer.Authorize(ctx, req1, authz.AuthorizationTarget{
		Namespace:   aliceNS,
		SandboxName: "box",
		SandboxUID:  "uid-box",
		Port:        9090,
		Method:      http.MethodDelete,
		Path:        "/anything",
	}); err != nil {
		t.Fatalf("Authorize sandbox-scoped token failed: %v", err)
	}

	// Route-scoped token when port/method/path are provided.
	routeResp, err := svc.MintToken(ctx, alice, MintTokenRequest{
		Namespace:  aliceNS,
		KennelName: "box",
		Port:       8080,
		Method:     http.MethodPost,
		Path:       "/v1/exec",
	})
	if err != nil {
		t.Fatalf("MintToken route-scoped failed: %v", err)
	}
	req2 := httptest.NewRequest(http.MethodPost, "http://router.local/v1/exec", nil)
	req2.Header.Set("Authorization", "Bearer "+routeResp.Token)
	if err := authorizer.Authorize(ctx, req2, authz.AuthorizationTarget{
		Namespace:   aliceNS,
		SandboxName: "box",
		SandboxUID:  "uid-box",
		Port:        8080,
		Method:      http.MethodPost,
		Path:        "/v1/exec",
	}); err != nil {
		t.Fatalf("Authorize route-scoped token failed: %v", err)
	}
	// Route-scoped token rejected on different method.
	if err := authorizer.Authorize(ctx, req2, authz.AuthorizationTarget{
		Namespace:   aliceNS,
		SandboxName: "box",
		SandboxUID:  "uid-box",
		Port:        8080,
		Method:      http.MethodGet,
		Path:        "/v1/exec",
	}); !errors.Is(err, authz.ErrForbidden) {
		t.Fatalf("Authorize route token with wrong method err = %v, want ErrForbidden", err)
	}
}

func TestService_TerminatingUserPatchNotFoundAndImpersonation(t *testing.T) {
	ctx := context.Background()
	carol := Caller{Subject: "okta|carol", Email: "carol@example.com", Groups: []string{"eng"}}
	carolNS := identity.NamespaceForSubject(carol.Subject)
	now := metav1.Now()

	// 1. OnboardUser rejects a terminating User CR with ErrFailedPrecondition.
	terminatingUser := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{
			Name:              carolNS,
			DeletionTimestamp: &now,
			Finalizers:        []string{"control-plane.agentfarm.dev/user-cleanup"},
		},
		Spec: agentfarmv1alpha1.UserSpec{Subject: carol.Subject, Email: carol.Email},
	}
	svc, _, _ := newTestService(t, terminatingUser)
	if _, err := svc.OnboardUser(ctx, carol); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("terminating User err = %v, want ErrFailedPrecondition", err)
	}

	// 2. ResumeSandbox maps NotFound returned by Patch to ErrNotFound.
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme corev1: %v", err)
	}
	if err := agentfarmv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme v1alpha1: %v", err)
	}
	suspended := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "vanishing", Namespace: carolNS, UID: "uid-vanishing"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "go", Owner: carol.Subject, OperatingMode: agentfarmv1alpha1.OperatingModeSuspended},
	}
	patchGoneClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(suspended).
		WithInterceptorFuncs(interceptor.Funcs{
			Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
				return apierrors.NewNotFound(agentfarmv1alpha1.GroupVersion.WithResource("kennels").GroupResource(), obj.GetName())
			},
		}).Build()
	minter, err := GenerateTokenMinter("test-kid", DefaultTokenTTL)
	if err != nil {
		t.Fatalf("GenerateTokenMinter: %v", err)
	}
	svcGone := &Service{Client: patchGoneClient, Minter: minter}
	if _, err := svcGone.ResumeSandbox(ctx, carol, ResumeSandboxRequest{Namespace: carolNS, KennelName: "vanishing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Patch NotFound err = %v, want ErrNotFound", err)
	}

	// 3. UserClient hook is used for Kennel writes while OnboardUser stays on admin Client.
	adminSvc, adminCl, _ := newTestService(t)
	var userClientCalls []string
	adminSvc.UserClient = func(caller Caller) (client.Client, error) {
		userClientCalls = append(userClientCalls, caller.Subject)
		return adminCl, nil
	}
	if _, err := adminSvc.OnboardUser(ctx, carol); err != nil {
		t.Fatalf("OnboardUser failed: %v", err)
	}
	if len(userClientCalls) != 0 {
		t.Fatalf("OnboardUser unexpectedly invoked UserClient: %v", userClientCalls)
	}
	if _, err := adminSvc.CreateSandbox(ctx, carol, CreateSandboxRequest{Profile: "go", Name: "imp-box"}); err != nil {
		t.Fatalf("CreateSandbox with UserClient failed: %v", err)
	}
	if _, err := adminSvc.ResumeSandbox(ctx, carol, ResumeSandboxRequest{Namespace: carolNS, KennelName: "imp-box"}); err != nil {
		t.Fatalf("ResumeSandbox with UserClient failed: %v", err)
	}
	if len(userClientCalls) != 2 || userClientCalls[0] != carol.Subject || userClientCalls[1] != carol.Subject {
		t.Fatalf("UserClient calls = %v, want [%q, %q]", userClientCalls, carol.Subject, carol.Subject)
	}

	// 4. Impersonated RBAC / webhook 403 Forbidden errors map to ErrPermissionDenied.
	forbiddenClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				return apierrors.NewForbidden(agentfarmv1alpha1.GroupVersion.WithResource("kennels").GroupResource(), obj.GetName(), errors.New("denied by webhook"))
			},
		}).Build()
	svcForbidden := &Service{
		Client: adminCl,
		UserClient: func(Caller) (client.Client, error) {
			return forbiddenClient, nil
		},
		Minter: minter,
	}
	if _, err := svcForbidden.CreateSandbox(ctx, carol, CreateSandboxRequest{Profile: "go", Name: "denied-box"}); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("CreateSandbox Forbidden err = %v, want ErrPermissionDenied", err)
	}
}

func TestService_GetUser(t *testing.T) {
	ctx := context.Background()
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "platform", DisplayName: "Alice"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	now := metav1.NewTime(time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC))

	user := &agentfarmv1alpha1.User{
		ObjectMeta: metav1.ObjectMeta{Name: aliceNS},
		Spec: agentfarmv1alpha1.UserSpec{
			Subject:     alice.Subject,
			Email:       alice.Email,
			Team:        alice.Team,
			DisplayName: alice.DisplayName,
		},
		Status: agentfarmv1alpha1.UserStatus{
			Namespace: aliceNS,
			Conditions: []metav1.Condition{
				{
					Type:               "Ready",
					Status:             metav1.ConditionTrue,
					Reason:             "UserReady",
					Message:            "Namespace and RBAC reconciled",
					LastTransitionTime: now,
					ObservedGeneration: 2,
				},
			},
		},
	}

	svc, _, _ := newTestService(t, user)

	if _, err := svc.GetUser(ctx, Caller{}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty subject err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.GetUser(ctx, Caller{Subject: "okta|missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing user err = %v, want ErrNotFound", err)
	}

	got, err := svc.GetUser(ctx, alice)
	if err != nil {
		t.Fatalf("GetUser failed: %v", err)
	}
	if got.Name != aliceNS || got.Namespace != aliceNS || got.Subject != alice.Subject || got.Email != alice.Email || got.Team != "platform" || got.DisplayName != "Alice" {
		t.Fatalf("unexpected GetUserResponse: %+v", got)
	}
	if len(got.Conditions) != 1 || got.Conditions[0].Type != "Ready" || got.Conditions[0].Status != "True" || got.Conditions[0].ObservedGeneration != 2 {
		t.Fatalf("unexpected GetUser conditions: %+v", got.Conditions)
	}
}

func TestService_CreateSandbox_ExpandedFieldsAndBrowserURL(t *testing.T) {
	svc, cl, _ := newTestService(t)
	svc.RouterBaseURL = "https://router.agentfarm.local/"
	ctx := context.Background()
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)

	// Validation checks on new fields.
	for _, tc := range []struct {
		name string
		req  CreateSandboxRequest
	}{
		{name: "bad failedPodPolicy", req: CreateSandboxRequest{Profile: "go", Name: "b1", FailedPodPolicy: "Invalid"}},
		{name: "bad deletionPolicy", req: CreateSandboxRequest{Profile: "go", Name: "b1", DeletionPolicy: "Invalid"}},
		{name: "bad shutdownTime", req: CreateSandboxRequest{Profile: "go", Name: "b1", ShutdownTime: "not-rfc3339"}},
		{name: "reserved AGENTFARM_ env", req: CreateSandboxRequest{Profile: "go", Name: "b1", Overrides: &SandboxOverridesRequest{Env: map[string]string{"AGENTFARM_TOKEN": "nope"}}}},
		{name: "invalid env var name", req: CreateSandboxRequest{Profile: "go", Name: "b1", Overrides: &SandboxOverridesRequest{Env: map[string]string{"1BAD": "nope"}}}},
		{name: "port below range", req: CreateSandboxRequest{Profile: "go", Name: "b1", Overrides: &SandboxOverridesRequest{Ports: []int32{0}}}},
		{name: "port above range", req: CreateSandboxRequest{Profile: "go", Name: "b1", Overrides: &SandboxOverridesRequest{Ports: []int32{70000}}}},
		{name: "negative cpu", req: CreateSandboxRequest{Profile: "go", Name: "b1", Overrides: &SandboxOverridesRequest{CPU: -1}}},
		{name: "negative memory", req: CreateSandboxRequest{Profile: "go", Name: "b1", Overrides: &SandboxOverridesRequest{MemoryGi: -2}}},
	} {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			if _, err := svc.CreateSandbox(ctx, alice, tc.req); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err = %v, want ErrInvalidArgument", err)
			}
		})
	}

	shutdown := "2027-01-15T10:30:00Z"
	resp, err := svc.CreateSandbox(ctx, alice, CreateSandboxRequest{
		Profile:         "terminal",
		Name:            "rich-box",
		DisplayName:     "Payments API",
		RequestID:       "req-123",
		FailedPodPolicy: "Retain",
		DeletionPolicy:  "Retain",
		ShutdownTime:    shutdown,
		Overrides: &SandboxOverridesRequest{
			CPU:      2.5,
			MemoryGi: 4,
			Ports:    []int32{7681, 8080},
			Env:      map[string]string{"LOG_LEVEL": "debug"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSandbox expanded failed: %v", err)
	}
	wantBrowserURL := "https://router.agentfarm.local/sandbox/" + aliceNS + "/rich-box/"
	if resp.BrowserURL != wantBrowserURL {
		t.Fatalf("CreateSandbox BrowserURL = %q, want %q", resp.BrowserURL, wantBrowserURL)
	}
	if resp.Phase != string(agentfarmv1alpha1.KennelPhasePending) {
		t.Fatalf("CreateSandbox Phase = %q, want Pending", resp.Phase)
	}

	var k agentfarmv1alpha1.Kennel
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: "rich-box"}, &k); err != nil {
		t.Fatalf("Get Kennel: %v", err)
	}
	if k.Spec.DisplayName != "Payments API" || k.Spec.RequestID != "req-123" {
		t.Fatalf("unexpected metadata spec fields: %+v", k.Spec)
	}
	if k.Spec.FailedPodPolicy != agentfarmv1alpha1.FailedPodPolicyRetain || k.Spec.DeletionPolicy != agentfarmv1alpha1.DeletionPolicyRetain {
		t.Fatalf("unexpected policies: failed=%q deletion=%q", k.Spec.FailedPodPolicy, k.Spec.DeletionPolicy)
	}
	if k.Spec.ShutdownTime == nil || k.Spec.ShutdownTime.UTC().Format(time.RFC3339) != shutdown {
		t.Fatalf("unexpected ShutdownTime: %v", k.Spec.ShutdownTime)
	}
	if k.Spec.Overrides.Env["LOG_LEVEL"] != "debug" || len(k.Spec.Overrides.Ports) != 2 || k.Spec.Overrides.Ports[1] != 8080 {
		t.Fatalf("unexpected overrides env/ports: %+v", k.Spec.Overrides)
	}
	if k.Spec.Overrides.Resources == nil {
		t.Fatal("expected Overrides.Resources populated")
	}
	cpuQty := k.Spec.Overrides.Resources.Limits[corev1.ResourceCPU]
	memQty := k.Spec.Overrides.Resources.Limits[corev1.ResourceMemory]
	if cpuQty.MilliValue() != 2500 {
		t.Fatalf("CPU limit milli = %d, want 2500", cpuQty.MilliValue())
	}
	if memQty.Value() != 4*(1<<30) {
		t.Fatalf("Memory limit bytes = %d, want %d", memQty.Value(), 4*(1<<30))
	}

	// ResumeSandbox and sandbox-scoped MintToken include BrowserURL; route-scoped MintToken does NOT.
	resumeResp, err := svc.ResumeSandbox(ctx, alice, ResumeSandboxRequest{Namespace: aliceNS, KennelName: "rich-box"})
	if err != nil {
		t.Fatalf("ResumeSandbox failed: %v", err)
	}
	if resumeResp.BrowserURL != wantBrowserURL {
		t.Fatalf("ResumeSandbox BrowserURL = %q, want %q", resumeResp.BrowserURL, wantBrowserURL)
	}
	mintSandboxResp, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "rich-box"})
	if err != nil {
		t.Fatalf("MintToken sandbox failed: %v", err)
	}
	if mintSandboxResp.BrowserURL != wantBrowserURL {
		t.Fatalf("MintToken sandbox BrowserURL = %q, want %q", mintSandboxResp.BrowserURL, wantBrowserURL)
	}
	mintRouteResp, err := svc.MintToken(ctx, alice, MintTokenRequest{Namespace: aliceNS, KennelName: "rich-box", Port: 8080, Method: http.MethodGet, Path: "/"})
	if err != nil {
		t.Fatalf("MintToken route failed: %v", err)
	}
	if mintRouteResp.BrowserURL != "" {
		t.Fatalf("MintToken route BrowserURL = %q, want empty", mintRouteResp.BrowserURL)
	}
}

func TestService_DeleteSandboxWithDryRun(t *testing.T) {
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	aliceHash := strings.TrimPrefix(aliceNS, "u-")

	full := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "full-box", Namespace: aliceNS, UID: "uid-full"},
		Spec: agentfarmv1alpha1.KennelSpec{
			Profile:     "terminal",
			Owner:       alice.Subject,
			Credentials: &agentfarmv1alpha1.CredentialsSpec{MCPServerNames: []string{"github"}},
			Presets:     []string{"go-dev"},
		},
	}
	minimal := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "min-box", Namespace: aliceNS, UID: "uid-min"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject},
	}
	foreign := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "foreign-box", Namespace: aliceNS, UID: "uid-foreign"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: "okta|other"},
	}

	svc, cl, _ := newTestService(t, full, minimal, foreign)
	ctx := context.Background()

	// Ownership & not found checks.
	if _, err := svc.DeleteSandboxWithDryRun(ctx, alice, aliceNS, "foreign-box", true); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("foreign dryRun err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.DeleteSandboxWithDryRun(ctx, alice, aliceNS, "missing", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing dryRun err = %v, want ErrNotFound", err)
	}

	// Dry-run on full kennel returns all 6 impacted resources and does NOT delete.
	dryResp, err := svc.DeleteSandboxWithDryRun(ctx, alice, aliceNS, "full-box", true)
	if err != nil {
		t.Fatalf("dryRun failed: %v", err)
	}
	if dryResp.Status != "dry-run" {
		t.Fatalf("Status = %q, want dry-run", dryResp.Status)
	}
	wantFull := []string{
		"Kennel " + aliceNS + "/full-box",
		"Sandbox " + aliceNS + "/full-box",
		"Secret " + aliceNS + "/full-box-gateway-key",
		"ConfigMap llm/" + aliceHash + "-full-box-gateway-key",
		"ExternalSecret " + aliceNS + "/full-box-mcp",
		"ConfigMap " + aliceNS + "/full-box-presets",
	}
	if len(dryResp.ImpactedResources) != len(wantFull) {
		t.Fatalf("ImpactedResources = %v, want %v", dryResp.ImpactedResources, wantFull)
	}
	for i := range wantFull {
		if dryResp.ImpactedResources[i] != wantFull[i] {
			t.Fatalf("ImpactedResources[%d] = %q, want %q", i, dryResp.ImpactedResources[i], wantFull[i])
		}
	}
	var stillThere agentfarmv1alpha1.Kennel
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: "full-box"}, &stillThere); err != nil {
		t.Fatalf("dryRun unexpectedly deleted kennel: %v", err)
	}

	// Dry-run on minimal kennel omits ExternalSecret and presets ConfigMap.
	minDry, err := svc.DeleteSandboxWithDryRun(ctx, alice, aliceNS, "min-box", true)
	if err != nil {
		t.Fatalf("minimal dryRun failed: %v", err)
	}
	if len(minDry.ImpactedResources) != 4 {
		t.Fatalf("minimal ImpactedResources = %v, want 4 items", minDry.ImpactedResources)
	}

	// Live delete deletes the Kennel and returns status=deleted with impacted resources.
	delResp, err := svc.DeleteSandboxWithDryRun(ctx, alice, aliceNS, "full-box", false)
	if err != nil {
		t.Fatalf("live delete failed: %v", err)
	}
	if delResp.Status != "deleted" || len(delResp.ImpactedResources) != 6 {
		t.Fatalf("unexpected live delete resp: %+v", delResp)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: "full-box"}, &stillThere); !apierrors.IsNotFound(err) {
		t.Fatalf("expected kennel deleted, Get err = %v", err)
	}

	// Legacy DeleteSandbox delegates to DeleteSandboxWithDryRun(dryRun=false).
	if err := svc.DeleteSandbox(ctx, alice, DeleteSandboxRequest{Namespace: aliceNS, KennelName: "min-box"}); err != nil {
		t.Fatalf("legacy DeleteSandbox failed: %v", err)
	}
	if err := cl.Get(ctx, types.NamespacedName{Namespace: aliceNS, Name: "min-box"}, &stillThere); !apierrors.IsNotFound(err) {
		t.Fatalf("expected min-box deleted, Get err = %v", err)
	}
}
