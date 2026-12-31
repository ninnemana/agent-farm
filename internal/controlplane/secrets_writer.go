package controlplane

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// MCPBackendPathAnnotation records the canonical MCP secret backend path on managed Secrets.
	MCPBackendPathAnnotation = "agentfarm.dev/backend-path"

	defaultSecretsHTTPTimeout = 10 * time.Second
	maxKubeSecretNameLen      = 63
	kubeSecretHashSuffixLen   = 12
)

// KubeSecretSecretsWriter persists per-user MCP credentials into Kubernetes Secrets.
// When Namespace is empty, the target namespace is derived from canonical user backend paths
// ("users/<hash>/mcp" or "teams/<team>/users/<hash>/mcp" -> "u-<hash>").
type KubeSecretSecretsWriter struct {
	Client    client.Client
	Namespace string
}

var _ SecretsWriter = (*KubeSecretSecretsWriter)(nil)

// NewKubeSecretSecretsWriter constructs a KubeSecretSecretsWriter with upfront validation.
func NewKubeSecretSecretsWriter(cl client.Client, namespace string) (*KubeSecretSecretsWriter, error) {
	if cl == nil {
		return nil, errors.New("controlplane: kube secrets writer client is nil")
	}
	ns := strings.TrimSpace(namespace)
	if ns != "" && len(validation.IsDNS1123Label(ns)) > 0 {
		return nil, fmt.Errorf("%w: kube secrets namespace %q must be a valid DNS-1123 label", ErrInvalidArgument, ns)
	}
	return &KubeSecretSecretsWriter{
		Client:    cl,
		Namespace: ns,
	}, nil
}

// WriteMCPCredentials upserts a Kubernetes Secret containing payload for backendPath.
// Errors never echo secret values.
func (w *KubeSecretSecretsWriter) WriteMCPCredentials(ctx context.Context, backendPath string, payload map[string]string) error {
	if w == nil || w.Client == nil {
		return errors.New("controlplane: kube secrets writer client is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateMCPBackendPath(backendPath); err != nil {
		return err
	}
	if len(payload) == 0 {
		return fmt.Errorf("%w: credentials payload must not be empty", ErrInvalidArgument)
	}

	data := make(map[string][]byte, len(payload))
	rawSecrets := make([]string, 0, len(payload))
	for k, v := range payload {
		if strings.TrimSpace(k) == "" || len(validation.IsConfigMapKey(k)) > 0 {
			return fmt.Errorf("%w: invalid credential key %q", ErrInvalidArgument, k)
		}
		data[k] = []byte(v)
		rawSecrets = append(rawSecrets, v)
	}
	redactValues := prepareSecretRedactionList(rawSecrets...)

	ns, err := resolveKubeSecretsNamespace(w.Namespace, backendPath)
	if err != nil {
		return err
	}
	name := kubeSecretNameForBackendPath(backendPath)
	key := types.NamespacedName{Namespace: ns, Name: name}

	var existing corev1.Secret
	err = w.Client.Get(ctx, key, &existing)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return sanitizeSecretWriterError("controlplane: get mcp credentials secret", err, redactValues)
		}
		sec := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: ns,
				Name:      name,
				Labels: map[string]string{
					managedByLabelKey: managedByControlPlane,
				},
				Annotations: map[string]string{
					MCPBackendPathAnnotation: backendPath,
				},
			},
			Type: corev1.SecretTypeOpaque,
			Data: data,
		}
		if err := w.Client.Create(ctx, sec); err != nil {
			return sanitizeSecretWriterError("controlplane: create mcp credentials secret", err, redactValues)
		}
		return nil
	}

	if !existing.DeletionTimestamp.IsZero() {
		return fmt.Errorf("%w: mcp credentials secret is being deleted", ErrFailedPrecondition)
	}

	before := existing.DeepCopy()
	if existing.Labels == nil {
		existing.Labels = map[string]string{}
	}
	existing.Labels[managedByLabelKey] = managedByControlPlane
	if existing.Annotations == nil {
		existing.Annotations = map[string]string{}
	}
	existing.Annotations[MCPBackendPathAnnotation] = backendPath
	existing.Data = data

	if err := w.Client.Patch(ctx, &existing, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return sanitizeSecretWriterError("controlplane: update mcp credentials secret", err, redactValues)
	}
	return nil
}

// HTTPSecretsWriter writes per-user MCP credential payloads via HTTP PUT/POST JSON
// to a secret-manager bridge endpoint.
type HTTPSecretsWriter struct {
	Endpoint          string
	BearerToken       string
	Method            string
	HTTPClient        *http.Client
	AllowInsecureHTTP bool
}

var _ SecretsWriter = (*HTTPSecretsWriter)(nil)

type httpSecretsWriteRequest struct {
	Path string            `json:"path"`
	Data map[string]string `json:"data"`
}

// NewHTTPSecretsWriter constructs an HTTPSecretsWriter after validating the endpoint URL.
func NewHTTPSecretsWriter(endpoint, bearerToken string, allowInsecureHTTP bool) (*HTTPSecretsWriter, error) {
	endpoint = strings.TrimSpace(endpoint)
	if err := validateSecretsEndpointURL(endpoint, allowInsecureHTTP); err != nil {
		return nil, err
	}
	return &HTTPSecretsWriter{
		Endpoint:          endpoint,
		BearerToken:       strings.TrimSpace(bearerToken),
		Method:            http.MethodPut,
		HTTPClient:        buildSecretsNoRedirectClient(nil),
		AllowInsecureHTTP: allowInsecureHTTP,
	}, nil
}

// WriteMCPCredentials sends a JSON {path, data} PUT/POST request to the configured endpoint.
// Redirects are refused and errors never echo secret values or bearer tokens.
func (w *HTTPSecretsWriter) WriteMCPCredentials(ctx context.Context, backendPath string, payload map[string]string) error {
	if w == nil {
		return errors.New("controlplane: http secrets writer is not initialized")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	endpoint := strings.TrimSpace(w.Endpoint)
	if err := validateSecretsEndpointURL(endpoint, w.AllowInsecureHTTP); err != nil {
		return err
	}
	if err := validateMCPBackendPath(backendPath); err != nil {
		return err
	}
	if len(payload) == 0 {
		return fmt.Errorf("%w: credentials payload must not be empty", ErrInvalidArgument)
	}

	method := strings.ToUpper(strings.TrimSpace(w.Method))
	if method == "" {
		method = http.MethodPut
	}
	if method != http.MethodPut && method != http.MethodPost {
		return fmt.Errorf("%w: http secrets writer method %q must be PUT or POST", ErrInvalidArgument, method)
	}

	payloadCopy := make(map[string]string, len(payload))
	rawSecrets := make([]string, 0, len(payload)+1)
	if tok := strings.TrimSpace(w.BearerToken); tok != "" {
		rawSecrets = append(rawSecrets, tok)
	}
	for k, v := range payload {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("%w: credential key must not be empty", ErrInvalidArgument)
		}
		payloadCopy[k] = v
		rawSecrets = append(rawSecrets, v)
	}
	redactValues := prepareSecretRedactionList(rawSecrets...)

	body, err := json.Marshal(httpSecretsWriteRequest{
		Path: backendPath,
		Data: payloadCopy,
	})
	if err != nil {
		return errors.New("controlplane: encode mcp credentials request failed")
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return sanitizeSecretWriterError("controlplane: build secrets backend request", err, redactValues)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if tok := strings.TrimSpace(w.BearerToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	httpClient := buildSecretsNoRedirectClient(w.HTTPClient)
	resp, err := httpClient.Do(req)
	if err != nil {
		return sanitizeSecretWriterError("controlplane: secrets backend request failed", err, redactValues)
	}
	defer func() { _ = resp.Body.Close() }()

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("controlplane: secrets backend returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func buildSecretsNoRedirectClient(base *http.Client) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	}
	if c.Timeout <= 0 {
		c.Timeout = defaultSecretsHTTPTimeout
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &c
}

func validateSecretsEndpointURL(rawURL string, allowInsecureHTTP bool) error {
	if rawURL == "" {
		return fmt.Errorf("%w: secrets backend endpoint URL is required", ErrInvalidArgument)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: invalid secrets backend endpoint URL", ErrInvalidArgument)
	}
	if u.Host == "" {
		return fmt.Errorf("%w: secrets backend endpoint URL must include a host", ErrInvalidArgument)
	}
	if u.User != nil {
		return fmt.Errorf("%w: secrets backend endpoint URL must not embed credentials", ErrInvalidArgument)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		if allowInsecureHTTP && isLoopbackHostname(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("%w: secrets backend endpoint must use https", ErrInvalidArgument)
	default:
		return fmt.Errorf("%w: secrets backend endpoint must use https", ErrInvalidArgument)
	}
}

func validateMCPBackendPath(backendPath string) error {
	if backendPath == "" {
		return fmt.Errorf("%w: backendPath must not be empty", ErrInvalidArgument)
	}
	if strings.HasPrefix(backendPath, "/") || strings.HasSuffix(backendPath, "/") {
		return fmt.Errorf("%w: backendPath must not start or end with '/'", ErrInvalidArgument)
	}
	if strings.Contains(backendPath, "..") {
		return fmt.Errorf("%w: backendPath must not contain '..'", ErrInvalidArgument)
	}
	for _, r := range backendPath {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == '\\' {
			return fmt.Errorf("%w: backendPath contains forbidden characters", ErrInvalidArgument)
		}
	}
	segments := strings.Split(backendPath, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: backendPath contains invalid path segment", ErrInvalidArgument)
		}
	}
	return nil
}

func resolveKubeSecretsNamespace(configuredNamespace, backendPath string) (string, error) {
	ns := strings.TrimSpace(configuredNamespace)
	if ns != "" {
		if len(validation.IsDNS1123Label(ns)) > 0 {
			return "", fmt.Errorf("%w: kube secrets namespace %q must be a valid DNS-1123 label", ErrInvalidArgument, ns)
		}
		return ns, nil
	}

	segments := strings.Split(backendPath, "/")
	var userHash string
	switch {
	case len(segments) == 3 && segments[0] == "users" && segments[2] == "mcp":
		userHash = segments[1]
	case len(segments) == 5 && segments[0] == "teams" && segments[2] == "users" && segments[4] == "mcp":
		userHash = segments[3]
	}
	if userHash == "" {
		return "", fmt.Errorf("%w: target namespace cannot be derived from backendPath %q", ErrInvalidArgument, backendPath)
	}
	derived := "u-" + userHash
	if len(validation.IsDNS1123Label(derived)) > 0 {
		return "", fmt.Errorf("%w: derived user namespace %q is not a valid DNS-1123 label", ErrInvalidArgument, derived)
	}
	return derived, nil
}

func kubeSecretNameForBackendPath(backendPath string) string {
	sum := sha256.Sum256([]byte(backendPath))
	hashSuffix := hex.EncodeToString(sum[:])[:kubeSecretHashSuffixLen]

	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(backendPath) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	sanitized := strings.Trim(b.String(), "-")

	const prefix = "mcp-"
	maxSanitizedLen := maxKubeSecretNameLen - len(prefix) - 1 - len(hashSuffix)
	if len(sanitized) > maxSanitizedLen {
		sanitized = strings.TrimRight(sanitized[:maxSanitizedLen], "-")
	}
	if sanitized == "" {
		return prefix + hashSuffix
	}
	return prefix + sanitized + "-" + hashSuffix
}

const minRedactSecretLen = 3

func prepareSecretRedactionList(values ...string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if len(v) < minRedactSecretLen {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func sanitizeSecretWriterError(prefix string, err error, secrets []string) error {
	if err == nil {
		return nil
	}
	raw := err.Error()
	redacted := redactConversationString(raw, secrets)
	if redacted != raw {
		var statusErr *apierrors.StatusError
		if errors.As(err, &statusErr) && statusErr != nil {
			cloned := *statusErr
			cloned.ErrStatus.Message = redactConversationString(cloned.ErrStatus.Message, secrets)
			if cloned.ErrStatus.Details != nil {
				detailsCopy := *cloned.ErrStatus.Details
				if len(detailsCopy.Causes) > 0 {
					detailsCopy.Causes = append([]metav1.StatusCause(nil), detailsCopy.Causes...)
					for i := range detailsCopy.Causes {
						detailsCopy.Causes[i].Message = redactConversationString(detailsCopy.Causes[i].Message, secrets)
					}
				}
				cloned.ErrStatus.Details = &detailsCopy
			}
			return fmt.Errorf("%s: %w", prefix, &cloned)
		}
		return fmt.Errorf("%s: %s", prefix, redacted)
	}
	return fmt.Errorf("%s: %w", prefix, err)
}
