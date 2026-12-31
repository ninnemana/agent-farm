package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/agent-farm/agent-farm/internal/controlplane"
)

const maxResponseBodyBytes = 1 << 20 // 1 MiB

// OnboardUserResponse matches the JSON response of POST /v1/users/onboard.
type OnboardUserResponse struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Subject     string `json:"subject"`
	Email       string `json:"email"`
	Team        string `json:"team,omitempty"`
	DisplayName string `json:"displayName,omitempty"`
}

// APIError represents an HTTP error response returned by sandbox-controlplane.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("controlplane returned HTTP %d: %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("controlplane returned HTTP %d", e.StatusCode)
}

// ControlPlaneClient is a thin HTTP client for sandbox-controlplane endpoints.
type ControlPlaneClient struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// NewControlPlaneClient validates baseURL and returns a ready ControlPlaneClient.
func NewControlPlaneClient(baseURL, token string, httpClient *http.Client) (*ControlPlaneClient, error) {
	trimmedURL := strings.TrimSpace(baseURL)
	if trimmedURL == "" {
		return nil, errors.New("controlplane URL is required")
	}
	parsed, err := url.Parse(trimmedURL)
	if err != nil {
		return nil, fmt.Errorf("invalid controlplane URL: %w", err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("controlplane URL must use http or https with a host")
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &ControlPlaneClient{
		BaseURL:    strings.TrimRight(trimmedURL, "/"),
		Token:      strings.TrimSpace(token),
		HTTPClient: httpClient,
	}, nil
}

// OnboardUser calls POST /v1/users/onboard.
func (c *ControlPlaneClient) OnboardUser(ctx context.Context) (*OnboardUserResponse, error) {
	var resp OnboardUserResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/users/onboard", true, struct{}{}, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// CreateSandbox calls POST /v1/sandboxes.
func (c *ControlPlaneClient) CreateSandbox(ctx context.Context, req controlplane.CreateSandboxRequest) (*controlplane.CreateSandboxResponse, error) {
	var resp controlplane.CreateSandboxResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/sandboxes", true, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// MintToken calls POST /v1/tokens/mint.
func (c *ControlPlaneClient) MintToken(ctx context.Context, req controlplane.MintTokenRequest) (*controlplane.MintTokenResponse, error) {
	var resp controlplane.MintTokenResponse
	if err := c.doJSON(ctx, http.MethodPost, "/v1/tokens/mint", true, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// Healthz calls GET /healthz without sending a bearer token.
func (c *ControlPlaneClient) Healthz(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodGet, "/healthz", false, nil, nil)
}

// Readyz calls GET /readyz without sending a bearer token.
func (c *ControlPlaneClient) Readyz(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodGet, "/readyz", false, nil, nil)
}

func (c *ControlPlaneClient) doJSON(ctx context.Context, method, path string, requireAuth bool, reqBody any, out any) error {
	if requireAuth && c.Token == "" {
		return errors.New("bearer token is required")
	}

	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, bodyReader)
	if err != nil {
		return errors.New(sanitizeSecret(fmt.Sprintf("build request: %v", err), c.Token))
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if requireAuth {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return errors.New(sanitizeSecret(fmt.Sprintf("request %s %s failed: %v", method, path, err), c.Token))
	}
	defer func() { _ = resp.Body.Close() }()

	limited := io.LimitReader(resp.Body, maxResponseBodyBytes+1)
	rawBody, err := io.ReadAll(limited)
	if err != nil {
		return errors.New(sanitizeSecret(fmt.Sprintf("read response: %v", err), c.Token))
	}
	if len(rawBody) > maxResponseBodyBytes {
		return fmt.Errorf("controlplane response exceeded %d bytes", maxResponseBodyBytes)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := extractAPIErrorMessage(rawBody, resp.StatusCode)
		return &APIError{
			StatusCode: resp.StatusCode,
			Message:    sanitizeSecret(msg, c.Token),
		}
	}

	if out != nil {
		if err := json.Unmarshal(rawBody, out); err != nil {
			return errors.New(sanitizeSecret(fmt.Sprintf("decode response: %v", err), c.Token))
		}
	}
	return nil
}

func extractAPIErrorMessage(body []byte, statusCode int) string {
	var envelope struct {
		Error string `json:"error"`
	}
	if len(body) > 0 && json.Unmarshal(body, &envelope) == nil && strings.TrimSpace(envelope.Error) != "" {
		return strings.TrimSpace(envelope.Error)
	}
	return http.StatusText(statusCode)
}

func sanitizeSecret(text, secret string) string {
	if secret == "" || text == "" {
		return text
	}
	return strings.ReplaceAll(text, secret, "[REDACTED]")
}
