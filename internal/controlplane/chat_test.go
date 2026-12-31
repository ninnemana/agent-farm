package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type stubChatStreamer struct {
	fn func(ctx context.Context, req ChatStreamRequest, onChunk func(string) error) error
}

func (s stubChatStreamer) Stream(ctx context.Context, req ChatStreamRequest, onChunk func(string) error) error {
	return s.fn(ctx, req, onChunk)
}

func TestService_StreamSandboxChat_PreconditionsAndPersistence(t *testing.T) {
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	bobNS := identity.NamespaceForSubject("okta|bob")
	now := metav1.Now()

	ready := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "ready-box", Namespace: aliceNS, UID: "uid-ready"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseReady},
	}
	provisioning := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "booting-box", Namespace: aliceNS, UID: "uid-booting"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseProvisioning},
	}
	deleting := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "dying-box", Namespace: aliceNS, UID: "uid-dying", DeletionTimestamp: &now, Finalizers: []string{"test/fin"}},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseReady},
	}
	foreign := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "foreign-box", Namespace: aliceNS, UID: "uid-foreign"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: "okta|other"},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseReady},
	}

	svc, _, _ := newTestService(t, ready, provisioning, deleting, foreign)
	store := NewMemoryConversationStore()
	svc.ConversationStore = store
	svc.OpenUISystemPrompt = "OPENUI_SYSTEM_PROMPT"
	ctx := context.Background()
	noop := func(string) error { return nil }

	// Unconfigured streamer returns ErrFailedPrecondition.
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "ready-box", "hello", noop); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("nil ChatStreamer err = %v, want ErrFailedPrecondition", err)
	}

	var gotReqs []ChatStreamRequest
	svc.ChatStreamer = stubChatStreamer{
		fn: func(ctx context.Context, req ChatStreamRequest, onChunk func(string) error) error {
			gotReqs = append(gotReqs, req)
			if err := onChunk("Hello "); err != nil {
				return err
			}
			return onChunk("world!")
		},
	}

	// Validation & precondition checks.
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "ready-box", "   ", noop); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty message err = %v, want ErrInvalidArgument", err)
	}
	if err := svc.StreamSandboxChat(ctx, alice, bobNS, "ready-box", "hi", noop); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong ns err = %v, want ErrPermissionDenied", err)
	}
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "foreign-box", "hi", noop); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("foreign owner err = %v, want ErrPermissionDenied", err)
	}
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "missing-box", "hi", noop); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing kennel err = %v, want ErrNotFound", err)
	}
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "booting-box", "hi", noop); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("non-ready kennel err = %v, want ErrFailedPrecondition", err)
	}
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "dying-box", "hi", noop); !errors.Is(err, ErrFailedPrecondition) {
		t.Fatalf("deleting kennel err = %v, want ErrFailedPrecondition", err)
	}

	// Happy path streams chunks and persists completed turn.
	var chunks []string
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "ready-box", "Check status", func(c string) error {
		chunks = append(chunks, c)
		return nil
	}); err != nil {
		t.Fatalf("StreamSandboxChat failed: %v", err)
	}
	if strings.Join(chunks, "") != "Hello world!" {
		t.Fatalf("got chunks %q, want %q", strings.Join(chunks, ""), "Hello world!")
	}
	if len(gotReqs) != 1 || gotReqs[0].SystemPrompt != "OPENUI_SYSTEM_PROMPT" || len(gotReqs[0].History) != 0 {
		t.Fatalf("unexpected first ChatStreamRequest: %+v", gotReqs)
	}

	history, err := store.History(ctx, "uid-ready")
	if err != nil {
		t.Fatalf("History failed: %v", err)
	}
	if len(history) != 2 || history[0].Role != "user" || history[0].Content != "Check status" || history[1].Role != "assistant" || history[1].Content != "Hello world!" {
		t.Fatalf("unexpected persisted history: %+v", history)
	}

	// Second turn sees prior history.
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "ready-box", "Follow up", noop); err != nil {
		t.Fatalf("second StreamSandboxChat failed: %v", err)
	}
	if len(gotReqs[1].History) != 2 {
		t.Fatalf("expected 2 prior history turns on second call, got %+v", gotReqs[1].History)
	}

	// Cancelled stream MUST NOT persist partial turn.
	cancelCtx, cancel := context.WithCancel(ctx)
	svc.ChatStreamer = stubChatStreamer{
		fn: func(ctx context.Context, req ChatStreamRequest, onChunk func(string) error) error {
			_ = onChunk("partial")
			cancel()
			return ctx.Err()
		},
	}
	if err := svc.StreamSandboxChat(cancelCtx, alice, aliceNS, "ready-box", "Cancel me", noop); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled stream err = %v, want context.Canceled", err)
	}
	historyAfterCancel, _ := store.History(ctx, "uid-ready")
	if len(historyAfterCancel) != 4 {
		t.Fatalf("cancelled stream mutated history: got %d turns, want 4", len(historyAfterCancel))
	}

	// Streamer returning nil AFTER context was cancelled MUST NOT persist!
	cancelCtx2, cancel2 := context.WithCancel(ctx)
	svc.ChatStreamer = stubChatStreamer{
		fn: func(ctx context.Context, req ChatStreamRequest, onChunk func(string) error) error {
			_ = onChunk("sneaky partial")
			cancel2()
			return nil
		},
	}
	if err := svc.StreamSandboxChat(cancelCtx2, alice, aliceNS, "ready-box", "Cancel sneaky", noop); !errors.Is(err, context.Canceled) {
		t.Fatalf("sneaky cancel err = %v, want context.Canceled", err)
	}
	historyAfterSneaky, _ := store.History(ctx, "uid-ready")
	if len(historyAfterSneaky) != 4 {
		t.Fatalf("sneaky cancel mutated history: got %d turns, want 4", len(historyAfterSneaky))
	}

	// Failed stream MUST NOT persist.
	svc.ChatStreamer = stubChatStreamer{
		fn: func(ctx context.Context, req ChatStreamRequest, onChunk func(string) error) error {
			_ = onChunk("before error")
			return errors.New("upstream 502")
		},
	}
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "ready-box", "Fail me", noop); err == nil {
		t.Fatal("expected error from failed stream")
	}
	historyAfterFail, _ := store.History(ctx, "uid-ready")
	if len(historyAfterFail) != 4 {
		t.Fatalf("failed stream mutated history: got %d turns, want 4", len(historyAfterFail))
	}

	// Empty assistant response MUST NOT persist.
	svc.ChatStreamer = stubChatStreamer{
		fn: func(ctx context.Context, req ChatStreamRequest, onChunk func(string) error) error {
			return nil
		},
	}
	if err := svc.StreamSandboxChat(ctx, alice, aliceNS, "ready-box", "Empty reply", noop); err != nil {
		t.Fatalf("empty reply err = %v", err)
	}
	historyAfterEmpty, _ := store.History(ctx, "uid-ready")
	if len(historyAfterEmpty) != 4 {
		t.Fatalf("empty assistant response mutated history: got %d turns, want 4", len(historyAfterEmpty))
	}
}

func TestHTTPChatStreamer_OpenAISSEAndCancellation(t *testing.T) {
	type capturedReq struct {
		Auth     string
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		Stream bool
	}
	var (
		mu       sync.Mutex
		captured capturedReq
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		captured = capturedReq{
			Auth:     r.Header.Get("Authorization"),
			Messages: body.Messages,
			Stream:   body.Stream,
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		events := []string{
			`: keep-alive comment`,
			`data: {"choices":[{"delta":{"content":"root = Stack(["}}]}`,
			``,
			`data: {"choices":[{"delta":{"content":"title])"}}]}`,
			``,
			`data: [DONE]`,
			``,
		}
		for _, line := range events {
			_, _ = fmt.Fprintln(w, line)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	streamer := &HTTPChatStreamer{
		Endpoint:   srv.URL,
		HTTPClient: srv.Client(),
		APIKey:     "secret-gateway-key",
	}

	var got strings.Builder
	err := streamer.Stream(context.Background(), ChatStreamRequest{
		Namespace:    "u-abc",
		KennelName:   "dev-box",
		SystemPrompt: "Use OpenUI Lang",
		History: []ChatTurn{
			{Role: "user", Content: "prior q"},
			{Role: "assistant", Content: "prior a"},
		},
		Message: "new q",
	}, func(chunk string) error {
		got.WriteString(chunk)
		return nil
	})
	if err != nil {
		t.Fatalf("HTTPChatStreamer.Stream failed: %v", err)
	}
	if got.String() != "root = Stack([title])" {
		t.Fatalf("streamed output = %q, want %q", got.String(), "root = Stack([title])")
	}

	mu.Lock()
	defer mu.Unlock()
	if !captured.Stream {
		t.Fatal("expected stream=true in request payload")
	}
	if captured.Auth != "Bearer secret-gateway-key" {
		t.Fatalf("Authorization = %q, want Bearer secret-gateway-key", captured.Auth)
	}
	if len(captured.Messages) != 4 ||
		captured.Messages[0].Role != "system" || captured.Messages[0].Content != "Use OpenUI Lang" ||
		captured.Messages[1].Role != "user" || captured.Messages[1].Content != "prior q" ||
		captured.Messages[2].Role != "assistant" || captured.Messages[2].Content != "prior a" ||
		captured.Messages[3].Role != "user" || captured.Messages[3].Content != "new q" {
		t.Fatalf("unexpected OpenAI messages payload: %+v", captured.Messages)
	}
}

func TestHTTPChatStreamer_CancellationAndErrorRedaction(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"first"}}]}`)
		if flusher != nil {
			flusher.Flush()
		}
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	streamer := &HTTPChatStreamer{Endpoint: srv.URL, HTTPClient: srv.Client(), APIKey: "super-secret-api-key"}

	done := make(chan error, 1)
	go func() {
		done <- streamer.Stream(ctx, ChatStreamRequest{Message: "wait"}, func(string) error { return nil })
	}()
	<-started
	cancel()
	if err := <-done; err == nil {
		t.Fatal("expected cancellation error")
	}

	// Non-200 status returns error without leaking APIKey.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer errSrv.Close()
	errStreamer := &HTTPChatStreamer{Endpoint: errSrv.URL, HTTPClient: errSrv.Client(), APIKey: "super-secret-api-key"}
	err := errStreamer.Stream(context.Background(), ChatStreamRequest{Message: "hi"}, func(string) error { return nil })
	if err == nil {
		t.Fatal("expected error for 401 upstream")
	}
	if strings.Contains(err.Error(), "super-secret-api-key") {
		t.Fatal("CRITICAL: API key leaked in HTTPChatStreamer error")
	}
}

func TestMemoryConversationStore_Concurrency(t *testing.T) {
	store := NewMemoryConversationStore()
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			uid := fmt.Sprintf("uid-%d", i%3)
			_ = store.AppendCompletedTurn(ctx, uid, fmt.Sprintf("q-%d", i), fmt.Sprintf("a-%d", i))
			_, _ = store.History(ctx, uid)
		}(i)
	}
	wg.Wait()
}

func TestNewChatHTTPClient_AndDefaultNoRedirect(t *testing.T) {
	c := NewChatHTTPClient()
	if c.Timeout != 0 {
		t.Fatalf("NewChatHTTPClient().Timeout = %v, want 0", c.Timeout)
	}
	tr, ok := c.Transport.(*http.Transport)
	if !ok || tr == nil {
		t.Fatalf("expected *http.Transport, got %T", c.Transport)
	}
	if tr.ResponseHeaderTimeout != 30*time.Second {
		t.Fatalf("ResponseHeaderTimeout = %v, want 30s", tr.ResponseHeaderTimeout)
	}
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && tr == dt {
		t.Fatal("NewChatHTTPClient must clone http.DefaultTransport, not mutate it in place")
	}

	// Default client (when HTTPClient == nil) refuses redirects instead of following them.
	var targetHit atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/target" {
			targetHit.Store(true)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, "/target", http.StatusFound)
	}))
	defer srv.Close()

	streamer := &HTTPChatStreamer{
		Endpoint: srv.URL + "/start",
		APIKey:   "do-not-forward-on-redirect",
	}
	err := streamer.Stream(context.Background(), ChatStreamRequest{Message: "hi"}, func(string) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("expected HTTP 302 error when redirect refused, got %v", err)
	}
	if targetHit.Load() {
		t.Fatal("HTTPChatStreamer followed redirect instead of refusing it")
	}
}

func TestService_GetSandboxChatHistory(t *testing.T) {
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
	aliceNS := identity.NamespaceForSubject(alice.Subject)
	bobNS := identity.NamespaceForSubject("okta|bob")

	ready := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "ready-box", Namespace: aliceNS, UID: "uid-hist-1"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseReady},
	}
	suspended := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "paused-box", Namespace: aliceNS, UID: "uid-hist-2"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: alice.Subject},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseSuspended},
	}
	foreign := &agentfarmv1alpha1.Kennel{
		ObjectMeta: metav1.ObjectMeta{Name: "foreign-box", Namespace: aliceNS, UID: "uid-hist-3"},
		Spec:       agentfarmv1alpha1.KennelSpec{Profile: "terminal", Owner: "okta|other"},
		Status:     agentfarmv1alpha1.KennelStatus{Phase: agentfarmv1alpha1.KennelPhaseReady},
	}

	svc, _, _ := newTestService(t, ready, suspended, foreign)
	ctx := context.Background()

	// Nil ConversationStore returns empty non-nil slice.
	turns, err := svc.GetSandboxChatHistory(ctx, alice, aliceNS, "ready-box")
	if err != nil {
		t.Fatalf("GetSandboxChatHistory nil store: %v", err)
	}
	if turns == nil || len(turns) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", turns)
	}

	store := NewMemoryConversationStore()
	_ = store.AppendCompletedTurn(ctx, "uid-hist-1", "hello", "world")
	_ = store.AppendCompletedTurn(ctx, "uid-hist-2", "before sleep", "saved reply")
	svc.ConversationStore = store

	// Validation & ownership checks.
	if _, err := svc.GetSandboxChatHistory(ctx, Caller{}, aliceNS, "ready-box"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("empty subject err = %v, want ErrInvalidArgument", err)
	}
	if _, err := svc.GetSandboxChatHistory(ctx, alice, bobNS, "ready-box"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("wrong namespace err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.GetSandboxChatHistory(ctx, alice, aliceNS, "foreign-box"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("foreign owner err = %v, want ErrPermissionDenied", err)
	}
	if _, err := svc.GetSandboxChatHistory(ctx, alice, aliceNS, "missing-box"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing kennel err = %v, want ErrNotFound", err)
	}

	// Happy path for ready and suspended sandboxes.
	gotReady, err := svc.GetSandboxChatHistory(ctx, alice, aliceNS, "ready-box")
	if err != nil {
		t.Fatalf("GetSandboxChatHistory ready-box: %v", err)
	}
	if len(gotReady) != 2 || gotReady[0].Content != "hello" || gotReady[1].Content != "world" {
		t.Fatalf("unexpected ready history: %+v", gotReady)
	}
	gotSuspended, err := svc.GetSandboxChatHistory(ctx, alice, aliceNS, "paused-box")
	if err != nil {
		t.Fatalf("GetSandboxChatHistory paused-box: %v", err)
	}
	if len(gotSuspended) != 2 || gotSuspended[0].Content != "before sleep" {
		t.Fatalf("unexpected suspended history: %+v", gotSuspended)
	}
}
