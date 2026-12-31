package controlplane

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	agentfarmv1alpha1 "github.com/agent-farm/agent-farm/api/v1alpha1"
	"github.com/agent-farm/agent-farm/internal/identity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
)

const (
	maxChatResponseBytes             = 16 << 20 // 16 MiB total SSE response cap
	maxChatSSELineBytes              = 1 << 20  // 1 MiB single SSE line cap
	defaultChatModel                 = "default"
	defaultChatResponseHeaderTimeout = 30 * time.Second
)

var defaultChatHTTPClient = NewChatHTTPClient()

// NewChatHTTPClient returns an HTTP client tuned for SSE chat streaming:
// it refuses redirects, sets a 30s ResponseHeaderTimeout on a cloned
// http.DefaultTransport, and leaves Timeout at 0 so active streams are not aborted.
func NewChatHTTPClient() *http.Client {
	var transport http.RoundTripper
	if dt, ok := http.DefaultTransport.(*http.Transport); ok && dt != nil {
		cloned := dt.Clone()
		cloned.ResponseHeaderTimeout = defaultChatResponseHeaderTimeout
		transport = cloned
	} else {
		transport = &http.Transport{
			ResponseHeaderTimeout: defaultChatResponseHeaderTimeout,
		}
	}
	return &http.Client{
		Transport: transport,
		Timeout:   0,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ChatTurn represents a single persisted user or assistant message in a sandbox conversation.
type ChatTurn struct {
	Role      string `json:"role"`
	Content   string `json:"content"`
	Timestamp string `json:"timestamp,omitempty"`
}

// ChatStreamRequest carries prompt, history, and sandbox coordinates to a ChatStreamer.
type ChatStreamRequest struct {
	Namespace    string
	KennelName   string
	Message      string
	SystemPrompt string
	History      []ChatTurn
}

// ChatStreamer streams assistant response chunks for a sandbox chat turn.
type ChatStreamer interface {
	Stream(ctx context.Context, req ChatStreamRequest, onChunk func(chunk string) error) error
}

// ConversationStore persists completed sandbox chat turns keyed by Kennel UID.
type ConversationStore interface {
	AppendCompletedTurn(ctx context.Context, kennelUID string, userMsg, assistantMsg string) error
	History(ctx context.Context, kennelUID string) ([]ChatTurn, error)
}

// MemoryConversationStore is a thread-safe in-memory ConversationStore.
type MemoryConversationStore struct {
	mu    sync.RWMutex
	turns map[string][]ChatTurn
}

// NewMemoryConversationStore constructs an initialized MemoryConversationStore.
func NewMemoryConversationStore() *MemoryConversationStore {
	return &MemoryConversationStore{
		turns: make(map[string][]ChatTurn),
	}
}

// AppendCompletedTurn records a completed user/assistant turn pair if ctx is still active.
func (m *MemoryConversationStore) AppendCompletedTurn(ctx context.Context, kennelUID string, userMsg, assistantMsg string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(kennelUID) == "" || strings.TrimSpace(userMsg) == "" || assistantMsg == "" {
		return fmt.Errorf("%w: kennelUID, userMsg, and assistantMsg are required", ErrInvalidArgument)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.turns == nil {
		m.turns = make(map[string][]ChatTurn)
	}
	m.turns[kennelUID] = append(m.turns[kennelUID],
		ChatTurn{Role: "user", Content: userMsg, Timestamp: now},
		ChatTurn{Role: "assistant", Content: assistantMsg, Timestamp: now},
	)
	return nil
}

// History returns a defensive copy of all completed turns for kennelUID.
func (m *MemoryConversationStore) History(ctx context.Context, kennelUID string) ([]ChatTurn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	existing := m.turns[kennelUID]
	out := make([]ChatTurn, len(existing))
	copy(out, existing)
	return out, nil
}

// HTTPChatStreamer streams OpenAI-compatible SSE responses from an LLM gateway endpoint.
type HTTPChatStreamer struct {
	Endpoint   string
	HTTPClient *http.Client
	APIKey     string
	Model      string
}

type openAIChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIChatRequest struct {
	Model    string              `json:"model"`
	Stream   bool                `json:"stream"`
	Messages []openAIChatMessage `json:"messages"`
}

type openAISSEChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
}

// Stream sends an OpenAI-compatible streaming chat completion request and forwards content deltas.
func (h *HTTPChatStreamer) Stream(ctx context.Context, req ChatStreamRequest, onChunk func(chunk string) error) error {
	if h == nil || strings.TrimSpace(h.Endpoint) == "" {
		return fmt.Errorf("%w: chat streamer endpoint is not configured", ErrFailedPrecondition)
	}
	if onChunk == nil {
		return fmt.Errorf("%w: onChunk callback is required", ErrInvalidArgument)
	}

	messages := make([]openAIChatMessage, 0, len(req.History)+2)
	if strings.TrimSpace(req.SystemPrompt) != "" {
		messages = append(messages, openAIChatMessage{Role: "system", Content: req.SystemPrompt})
	}
	for _, turn := range req.History {
		messages = append(messages, openAIChatMessage{Role: turn.Role, Content: turn.Content})
	}
	messages = append(messages, openAIChatMessage{Role: "user", Content: req.Message})

	model := strings.TrimSpace(h.Model)
	if model == "" {
		model = defaultChatModel
	}
	payload, err := json.Marshal(openAIChatRequest{
		Model:    model,
		Stream:   true,
		Messages: messages,
	})
	if err != nil {
		return fmt.Errorf("controlplane: encode chat request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, h.Endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("controlplane: build chat request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if h.APIKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+h.APIKey)
	}

	httpClient := h.HTTPClient
	if httpClient == nil {
		httpClient = defaultChatHTTPClient
	}
	resp, err := httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("controlplane: chat request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("controlplane: chat backend returned HTTP %d", resp.StatusCode)
	}

	limited := io.LimitReader(resp.Body, maxChatResponseBytes)
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 0, 64*1024), maxChatSSELineBytes)

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}

		var ev openAISSEChunk
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return fmt.Errorf("controlplane: decode chat sse event: %w", err)
		}
		for _, choice := range ev.Choices {
			if choice.Delta.Content != "" {
				if err := onChunk(choice.Delta.Content); err != nil {
					return err
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("controlplane: read chat stream: %w", err)
	}
	return ctx.Err()
}

// StreamSandboxChat streams an assistant reply for a Ready Kennel owned by caller.
// Persistence invariant: only completed, non-empty, non-cancelled turns are persisted.
func (s *Service) StreamSandboxChat(
	ctx context.Context,
	caller Caller,
	namespace string,
	kennelName string,
	message string,
	onChunk func(string) error,
) error {
	if s == nil || s.Client == nil {
		return errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	if strings.TrimSpace(namespace) == "" || strings.TrimSpace(kennelName) == "" {
		return fmt.Errorf("%w: namespace and kennelName are required", ErrInvalidArgument)
	}
	if strings.TrimSpace(message) == "" {
		return fmt.Errorf("%w: message is required", ErrInvalidArgument)
	}
	if onChunk == nil {
		return fmt.Errorf("%w: onChunk callback is required", ErrInvalidArgument)
	}
	if namespace != identity.NamespaceForSubject(caller.Subject) {
		return fmt.Errorf("%w: namespace does not match caller identity", ErrPermissionDenied)
	}

	var kennel agentfarmv1alpha1.Kennel
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: kennelName}, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, namespace, kennelName)
		}
		return fmt.Errorf("controlplane: get kennel: %w", err)
	}
	if kennel.Spec.Owner != caller.Subject {
		return fmt.Errorf("%w: caller does not own kennel", ErrPermissionDenied)
	}
	if !kennel.DeletionTimestamp.IsZero() {
		return fmt.Errorf("%w: kennel is being deleted", ErrFailedPrecondition)
	}
	if kennel.Status.Phase != agentfarmv1alpha1.KennelPhaseReady {
		return fmt.Errorf("%w: kennel phase is %q, must be Ready", ErrFailedPrecondition, kennel.Status.Phase)
	}
	if kennel.UID == "" {
		return errors.New("controlplane: kennel has empty UID")
	}
	if s.ChatStreamer == nil {
		return fmt.Errorf("%w: chat backend is not configured", ErrFailedPrecondition)
	}

	var history []ChatTurn
	if s.ConversationStore != nil {
		var err error
		history, err = s.ConversationStore.History(ctx, string(kennel.UID))
		if err != nil {
			return fmt.Errorf("controlplane: load conversation history: %w", err)
		}
	}

	var assistantBuf strings.Builder
	streamErr := s.ChatStreamer.Stream(ctx, ChatStreamRequest{
		Namespace:    kennel.Namespace,
		KennelName:   kennel.Name,
		Message:      message,
		SystemPrompt: s.OpenUISystemPrompt,
		History:      history,
	}, func(chunk string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		assistantBuf.WriteString(chunk)
		return onChunk(chunk)
	})
	if streamErr != nil {
		return streamErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	if s.ConversationStore != nil && assistantBuf.Len() > 0 {
		if err := s.ConversationStore.AppendCompletedTurn(ctx, string(kennel.UID), message, assistantBuf.String()); err != nil {
			return fmt.Errorf("controlplane: persist conversation turn: %w", err)
		}
	}
	return nil
}

// GetSandboxChatHistory returns persisted chat turns for a Kennel owned by caller.
func (s *Service) GetSandboxChatHistory(ctx context.Context, caller Caller, namespace, kennelName string) ([]ChatTurn, error) {
	if s == nil || s.Client == nil {
		return nil, errors.New("controlplane: service client is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return nil, fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	namespace = strings.TrimSpace(namespace)
	kennelName = strings.TrimSpace(kennelName)
	if namespace == "" || kennelName == "" {
		return nil, fmt.Errorf("%w: namespace and kennelName are required", ErrInvalidArgument)
	}
	if namespace != identity.NamespaceForSubject(caller.Subject) {
		return nil, fmt.Errorf("%w: namespace does not match caller identity", ErrPermissionDenied)
	}

	var kennel agentfarmv1alpha1.Kennel
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: kennelName}, &kennel); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("%w: kennel %s/%s not found", ErrNotFound, namespace, kennelName)
		}
		return nil, fmt.Errorf("controlplane: get kennel: %w", err)
	}
	if kennel.Spec.Owner != caller.Subject {
		return nil, fmt.Errorf("%w: caller does not own kennel", ErrPermissionDenied)
	}
	if kennel.UID == "" {
		return nil, errors.New("controlplane: kennel has empty UID")
	}
	if s.ConversationStore == nil {
		return []ChatTurn{}, nil
	}

	turns, err := s.ConversationStore.History(ctx, string(kennel.UID))
	if err != nil {
		return nil, fmt.Errorf("controlplane: load conversation history: %w", err)
	}
	if turns == nil {
		return []ChatTurn{}, nil
	}
	return turns, nil
}
