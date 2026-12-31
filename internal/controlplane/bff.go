package controlplane

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// SessionCookieName is the HttpOnly AES-256-GCM encrypted browser session cookie.
	SessionCookieName = "agentfarm_session"

	// CSRFCookieName is the same-origin readable double-submit CSRF cookie.
	CSRFCookieName = "agentfarm_csrf"

	// CSRFHeaderName is the required header on cookie-authenticated mutating requests.
	CSRFHeaderName = "X-AgentFarm-CSRF"

	// StateCookieName stores encrypted short-lived OIDC state and PKCE verifier during login.
	StateCookieName = "agentfarm_oidc_state"

	// DefaultSessionTTL is used when NewSessionManager is called with ttl == 0.
	DefaultSessionTTL = 8 * time.Hour

	minSessionSecretBytes = 32
	csrfTokenBytes        = 32
	oidcStateBytes        = 32
	oidcNonceBytes        = 32
	pkceVerifierBytes     = 32
	oidcStateTTL          = 5 * time.Minute
	defaultBFFHTTPTimeout = 10 * time.Second
	maxOIDCBodyBytes      = 1 << 20 // 1 MiB
	maxCookieValueBytes   = 16 << 10
)

var (
	strictBase64URL = base64.RawURLEncoding.Strict()

	sessionCookieAAD   = []byte("agentfarm:session:v1")
	oidcStateCookieAAD = []byte("agentfarm:oidc_state:v1")

	defaultBFFScopes = []string{"openid", "profile", "email", "groups"}
)

// SessionManager issues, authenticates, clears, and CSRF-validates AES-256-GCM browser sessions.
type SessionManager struct {
	aead            cipher.AEAD
	ttl             time.Duration
	insecureCookies bool
	// Now optionally overrides the clock (defaults to time.Now).
	Now func() time.Time
}

type sessionPayload struct {
	Caller        Caller `json:"caller"`
	ExpiresAtUnix int64  `json:"expiresAtUnix"`
	CSRFToken     string `json:"csrfToken"`
}

type oidcStatePayload struct {
	State         string `json:"state"`
	Verifier      string `json:"verifier"`
	Nonce         string `json:"nonce,omitempty"`
	ReturnTo      string `json:"returnTo"`
	ExpiresAtUnix int64  `json:"expiresAtUnix"`
}

// NewSessionManager creates a SessionManager deriving a 32-byte AES-256-GCM key via SHA-256.
// secret must be at least 32 bytes long.
func NewSessionManager(secret []byte, ttl time.Duration, insecureCookies bool) (*SessionManager, error) {
	if len(secret) < minSessionSecretBytes {
		return nil, fmt.Errorf("controlplane: session secret must be at least %d bytes", minSessionSecretBytes)
	}
	if ttl < 0 {
		return nil, errors.New("controlplane: session TTL must not be negative")
	}
	if ttl == 0 {
		ttl = DefaultSessionTTL
	}
	key := sha256.Sum256(secret)
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, fmt.Errorf("controlplane: init session cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("controlplane: init session gcm: %w", err)
	}
	return &SessionManager{
		aead:            aead,
		ttl:             ttl,
		insecureCookies: insecureCookies,
		Now:             time.Now,
	}, nil
}

func (sm *SessionManager) currentTime() time.Time {
	if sm != nil && sm.Now != nil {
		return sm.Now()
	}
	return time.Now()
}

func (sm *SessionManager) seal(plaintext, aad []byte) (string, error) {
	nonce := make([]byte, sm.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("controlplane: generate nonce: %w", err)
	}
	sealed := sm.aead.Seal(nonce, nonce, plaintext, aad)
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (sm *SessionManager) open(encoded string, aad []byte) ([]byte, error) {
	if encoded == "" || len(encoded) > maxCookieValueBytes {
		return nil, errors.New("controlplane: invalid cookie length")
	}
	raw, err := strictBase64URL.DecodeString(encoded)
	if err != nil {
		return nil, errors.New("controlplane: invalid cookie encoding")
	}
	nonceSize := sm.aead.NonceSize()
	if len(raw) < nonceSize+sm.aead.Overhead() {
		return nil, errors.New("controlplane: cookie ciphertext too short")
	}
	nonce, ciphertext := raw[:nonceSize], raw[nonceSize:]
	plaintext, err := sm.aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, errors.New("controlplane: cookie authentication failed")
	}
	return plaintext, nil
}

func randomBase64URL(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// IssueSession sets the encrypted HttpOnly session cookie and readable double-submit CSRF cookie.
func (sm *SessionManager) IssueSession(w http.ResponseWriter, caller Caller) (string, error) {
	if sm == nil || sm.aead == nil {
		return "", errors.New("controlplane: session manager is not initialized")
	}
	if strings.TrimSpace(caller.Subject) == "" {
		return "", fmt.Errorf("%w: caller subject is required", ErrInvalidArgument)
	}
	csrfToken, err := randomBase64URL(csrfTokenBytes)
	if err != nil {
		return "", fmt.Errorf("controlplane: generate csrf token: %w", err)
	}

	expiresAt := sm.currentTime().UTC().Add(sm.ttl)
	payload, err := json.Marshal(sessionPayload{
		Caller:        caller,
		ExpiresAtUnix: expiresAt.Unix(),
		CSRFToken:     csrfToken,
	})
	if err != nil {
		return "", fmt.Errorf("controlplane: encode session payload: %w", err)
	}
	sealed, err := sm.seal(payload, sessionCookieAAD)
	if err != nil {
		return "", err
	}

	maxAge := int(sm.ttl.Seconds())
	if maxAge <= 0 {
		maxAge = 1
	}

	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    sealed,
		Path:     "/",
		HttpOnly: true,
		Secure:   !sm.insecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
		Expires:  expiresAt,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    csrfToken,
		Path:     "/",
		HttpOnly: false,
		Secure:   !sm.insecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   maxAge,
		Expires:  expiresAt,
	})
	return csrfToken, nil
}

// ClearSession expires both the session and CSRF cookies immediately.
func (sm *SessionManager) ClearSession(w http.ResponseWriter) {
	secure := true
	if sm != nil {
		secure = !sm.insecureCookies
	}
	epoch := time.Unix(0, 0).UTC()
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  epoch,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  epoch,
	})
}

// AuthenticateRequest decrypts and validates the session cookie on r.
func (sm *SessionManager) AuthenticateRequest(r *http.Request) (Caller, string, bool) {
	if sm == nil || sm.aead == nil || r == nil {
		return Caller{}, "", false
	}
	cookies := r.CookiesNamed(SessionCookieName)
	if len(cookies) != 1 || cookies[0].Value == "" {
		return Caller{}, "", false
	}
	plaintext, err := sm.open(cookies[0].Value, sessionCookieAAD)
	if err != nil {
		return Caller{}, "", false
	}
	var payload sessionPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return Caller{}, "", false
	}
	if strings.TrimSpace(payload.Caller.Subject) == "" || payload.CSRFToken == "" || payload.ExpiresAtUnix <= 0 {
		return Caller{}, "", false
	}
	if sm.currentTime().Unix() > payload.ExpiresAtUnix {
		return Caller{}, "", false
	}
	return payload.Caller, payload.CSRFToken, true
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

// ValidateCSRF enforces double-submit CSRF token verification and Origin/Referer host matching
// on mutating HTTP methods (POST, PUT, PATCH, DELETE).
func (sm *SessionManager) ValidateCSRF(r *http.Request, sessionCSRF string) error {
	if r == nil {
		return fmt.Errorf("%w: request is required", ErrPermissionDenied)
	}
	if !isMutatingMethod(r.Method) {
		return nil
	}
	if sessionCSRF == "" {
		return fmt.Errorf("%w: missing session csrf token", ErrPermissionDenied)
	}

	headerVals := r.Header.Values(CSRFHeaderName)
	if len(headerVals) != 1 || headerVals[0] == "" {
		return fmt.Errorf("%w: missing csrf header", ErrPermissionDenied)
	}
	csrfCookies := r.CookiesNamed(CSRFCookieName)
	if len(csrfCookies) != 1 || csrfCookies[0].Value == "" {
		return fmt.Errorf("%w: missing csrf cookie", ErrPermissionDenied)
	}

	expected := []byte(sessionCSRF)
	headerOK := subtle.ConstantTimeCompare([]byte(headerVals[0]), expected) == 1
	cookieOK := subtle.ConstantTimeCompare([]byte(csrfCookies[0].Value), expected) == 1
	if !headerOK || !cookieOK {
		return fmt.Errorf("%w: csrf token mismatch", ErrPermissionDenied)
	}

	originVals := r.Header.Values("Origin")
	if len(originVals) > 1 {
		return fmt.Errorf("%w: duplicate origin header", ErrPermissionDenied)
	}
	if len(originVals) == 1 {
		if err := validateSameOriginURL(originVals[0], r.Host); err != nil {
			return fmt.Errorf("%w: origin mismatch", ErrPermissionDenied)
		}
		return nil
	}

	refererVals := r.Header.Values("Referer")
	if len(refererVals) > 1 {
		return fmt.Errorf("%w: duplicate referer header", ErrPermissionDenied)
	}
	if len(refererVals) == 1 {
		if err := validateSameOriginURL(refererVals[0], r.Host); err != nil {
			return fmt.Errorf("%w: referer mismatch", ErrPermissionDenied)
		}
	}
	return nil
}

func validateSameOriginURL(rawURL, reqHost string) error {
	if rawURL == "" || rawURL == "null" || strings.TrimSpace(reqHost) == "" {
		return errors.New("missing origin or host")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("invalid origin scheme or host")
	}
	if !strings.EqualFold(u.Host, reqHost) {
		return errors.New("origin host does not match request host")
	}
	return nil
}

// TokenVerifier validates an OIDC id_token or access_token and returns the verified Caller.
type TokenVerifier interface {
	Authenticate(ctx context.Context, rawToken string) (Caller, error)
}

// BFFConfig configures OIDC Authorization Code + PKCE S256 browser authentication.
type BFFConfig struct {
	Issuer                        string
	ClientID                      string
	ClientSecret                  string
	RedirectURL                   string
	Scopes                        []string
	Sessions                      *SessionManager
	Verifier                      TokenVerifier
	IDTokenVerifier               TokenVerifier
	HTTPClient                    *http.Client
	AllowInsecureHTTP             bool
	AllowInsecureLoopbackRedirect bool
	Now                           func() time.Time
	// IsAdmin optionally reports whether an authenticated caller holds platform admin privileges
	// for GET /auth/me. Nil fails closed (isAdmin=false).
	IsAdmin func(Caller) bool
}

type bffDiscoveryDoc struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
}

type oidcTokenResponse struct {
	IDToken     string `json:"id_token"`
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
}

// BFFHandler implements /auth/login, /auth/callback, /auth/logout, and /auth/me using
// OIDC Authorization Code + PKCE S256 and AES-256-GCM HttpOnly session cookies.
type BFFHandler struct {
	issuer                string
	authorizationEndpoint string
	tokenEndpoint         string
	clientID              string
	clientSecret          string
	redirectURL           string
	scopes                []string
	sessions              *SessionManager
	verifier              TokenVerifier
	idTokenVerifier       TokenVerifier
	httpClient            *http.Client
	now                   func() time.Time
	isAdmin               func(Caller) bool
}

// NewBFFHandler validates cfg, performs OIDC discovery, and constructs a BFFHandler.
func NewBFFHandler(cfg BFFConfig) (*BFFHandler, error) {
	if err := validateOIDCEndpointURL(cfg.Issuer, cfg.AllowInsecureHTTP, true); err != nil {
		return nil, fmt.Errorf("controlplane: bff invalid issuer: %w", err)
	}
	if strings.TrimSpace(cfg.ClientID) == "" || strings.TrimSpace(cfg.ClientID) != cfg.ClientID {
		return nil, errors.New("controlplane: bff client ID is required")
	}
	if err := validateOIDCEndpointURL(cfg.RedirectURL, cfg.AllowInsecureHTTP || cfg.AllowInsecureLoopbackRedirect, false); err != nil {
		return nil, fmt.Errorf("controlplane: bff invalid redirect URL: %w", err)
	}
	if cfg.Sessions == nil {
		return nil, errors.New("controlplane: bff session manager is required")
	}
	if cfg.Verifier == nil {
		return nil, errors.New("controlplane: bff token verifier is required")
	}

	scopes := cfg.Scopes
	if len(scopes) == 0 {
		scopes = append([]string(nil), defaultBFFScopes...)
	} else {
		scopes = append([]string(nil), scopes...)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	httpClient := buildBFFNoRedirectClient(cfg.HTTPClient)

	discoveryURL := strings.TrimRight(cfg.Issuer, "/") + "/.well-known/openid-configuration"
	discCtx, cancel := context.WithTimeout(context.Background(), httpClient.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(discCtx, http.MethodGet, discoveryURL, nil)
	if err != nil {
		return nil, fmt.Errorf("controlplane: bff build discovery request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("controlplane: bff discovery fetch failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("controlplane: bff discovery returned HTTP %d", resp.StatusCode)
	}
	body, err := readBoundedBody(resp.Body, maxOIDCBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("controlplane: bff read discovery document: %w", err)
	}
	var doc bffDiscoveryDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("controlplane: bff decode discovery document: %w", err)
	}
	if doc.Issuer != cfg.Issuer {
		return nil, fmt.Errorf("controlplane: bff discovered issuer %q does not match configured issuer %q", doc.Issuer, cfg.Issuer)
	}
	if err := validateOIDCEndpointURL(doc.AuthorizationEndpoint, cfg.AllowInsecureHTTP, false); err != nil {
		return nil, fmt.Errorf("controlplane: bff invalid authorization_endpoint: %w", err)
	}
	if err := validateOIDCEndpointURL(doc.TokenEndpoint, cfg.AllowInsecureHTTP, false); err != nil {
		return nil, fmt.Errorf("controlplane: bff invalid token_endpoint: %w", err)
	}

	idTokenVerifier := cfg.IDTokenVerifier
	if idTokenVerifier == nil {
		idTokenVerifier = cfg.Verifier
	}

	return &BFFHandler{
		issuer:                cfg.Issuer,
		authorizationEndpoint: doc.AuthorizationEndpoint,
		tokenEndpoint:         doc.TokenEndpoint,
		clientID:              cfg.ClientID,
		clientSecret:          cfg.ClientSecret,
		redirectURL:           cfg.RedirectURL,
		scopes:                scopes,
		sessions:              cfg.Sessions,
		verifier:              cfg.Verifier,
		idTokenVerifier:       idTokenVerifier,
		httpClient:            httpClient,
		now:                   nowFn,
		isAdmin:               cfg.IsAdmin,
	}, nil
}

// Sessions returns the SessionManager backing this BFFHandler.
func (h *BFFHandler) Sessions() *SessionManager {
	if h == nil {
		return nil
	}
	return h.sessions
}

func buildBFFNoRedirectClient(base *http.Client) *http.Client {
	noRedirect := func(*http.Request, []*http.Request) error {
		return errors.New("controlplane: bff HTTP redirects are not allowed")
	}
	if base == nil {
		return &http.Client{
			Timeout:       defaultBFFHTTPTimeout,
			CheckRedirect: noRedirect,
		}
	}
	cloned := *base
	if cloned.Timeout <= 0 {
		cloned.Timeout = defaultBFFHTTPTimeout
	}
	cloned.CheckRedirect = noRedirect
	return &cloned
}

func validateOIDCEndpointURL(raw string, allowInsecureHTTP bool, strictIssuer bool) error {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return errors.New("URL must not be empty or contain surrounding whitespace")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("parse URL: %w", err)
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("URL must include a host")
	}
	if u.User != nil {
		return errors.New("URL must not include userinfo")
	}
	if u.Fragment != "" {
		return errors.New("URL must not contain a fragment")
	}
	if strictIssuer && u.RawQuery != "" {
		return errors.New("issuer URL must not contain query parameters")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if !allowInsecureHTTP {
			return errors.New("https scheme is required")
		}
		if !isLoopbackHostname(u.Hostname()) {
			return errors.New("insecure http is only allowed for loopback hosts (127.0.0.1, localhost, ::1)")
		}
		return nil
	default:
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
}

func isLoopbackHostname(host string) bool {
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func readBoundedBody(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("response body exceeds maximum allowed size")
	}
	return data, nil
}

// sanitizeReturnTo prevents open redirects by permitting only strictly relative paths starting
// with "/" and never "//", backslashes, control characters, or explicit schemes/hosts.
func sanitizeReturnTo(raw string) string {
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	if strings.ContainsAny(raw, "\\\r\n\x00") {
		return "/"
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x20 || raw[i] == 0x7f {
			return "/"
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return "/"
	}
	if !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return "/"
	}
	return raw
}

func (h *BFFHandler) clearStateCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     StateCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   !h.sessions.insecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0).UTC(),
	})
}

// HandleLogin starts the OIDC Authorization Code + PKCE S256 flow (GET /auth/login).
func (h *BFFHandler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h == nil || h.sessions == nil {
		writeBFFJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth not configured"})
		return
	}

	state, err := randomBase64URL(oidcStateBytes)
	if err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	nonce, err := randomBase64URL(oidcNonceBytes)
	if err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	verifier, err := randomBase64URL(pkceVerifierBytes)
	if err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	challengeSum := sha256.Sum256([]byte(verifier))
	codeChallenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])

	returnTo := sanitizeReturnTo(r.URL.Query().Get("returnTo"))
	expiresAt := h.now().UTC().Add(oidcStateTTL)

	stateBytes, err := json.Marshal(oidcStatePayload{
		State:         state,
		Verifier:      verifier,
		Nonce:         nonce,
		ReturnTo:      returnTo,
		ExpiresAtUnix: expiresAt.Unix(),
	})
	if err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	sealedState, err := h.sessions.seal(stateBytes, oidcStateCookieAAD)
	if err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}

	http.SetCookie(w, &http.Cookie{
		Name:     StateCookieName,
		Value:    sealedState,
		Path:     "/",
		HttpOnly: true,
		Secure:   !h.sessions.insecureCookies,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(oidcStateTTL.Seconds()),
		Expires:  expiresAt,
	})

	authURL, err := url.Parse(h.authorizationEndpoint)
	if err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", h.clientID)
	q.Set("redirect_uri", h.redirectURL)
	q.Set("scope", strings.Join(h.scopes, " "))
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	authURL.RawQuery = q.Encode()

	http.Redirect(w, r, authURL.String(), http.StatusFound)
}

// HandleCallback validates OIDC state, exchanges the authorization code with PKCE,
// verifies the returned token, issues an encrypted session cookie, and redirects (GET /auth/callback).
func (h *BFFHandler) HandleCallback(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h == nil || h.sessions == nil || h.verifier == nil {
		writeBFFJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth not configured"})
		return
	}

	// State cookie is strictly single-use; clear it regardless of outcome.
	h.clearStateCookie(w)

	if r.URL.Query().Get("error") != "" {
		writeBFFJSON(w, http.StatusBadRequest, map[string]string{"error": "oidc authorization failed"})
		return
	}
	code := r.URL.Query().Get("code")
	gotState := r.URL.Query().Get("state")
	if code == "" || gotState == "" {
		writeBFFJSON(w, http.StatusBadRequest, map[string]string{"error": "missing authorization code or state"})
		return
	}

	stateCookies := r.CookiesNamed(StateCookieName)
	if len(stateCookies) != 1 || stateCookies[0].Value == "" {
		writeBFFJSON(w, http.StatusBadRequest, map[string]string{"error": "missing oauth state cookie"})
		return
	}
	statePlain, err := h.sessions.open(stateCookies[0].Value, oidcStateCookieAAD)
	if err != nil {
		writeBFFJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid oauth state cookie"})
		return
	}
	var savedState oidcStatePayload
	if err := json.Unmarshal(statePlain, &savedState); err != nil {
		writeBFFJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid oauth state payload"})
		return
	}
	if savedState.State == "" || savedState.Verifier == "" || savedState.ExpiresAtUnix <= 0 || h.now().Unix() > savedState.ExpiresAtUnix {
		writeBFFJSON(w, http.StatusBadRequest, map[string]string{"error": "expired oauth state"})
		return
	}
	if subtle.ConstantTimeCompare([]byte(gotState), []byte(savedState.State)) != 1 {
		writeBFFJSON(w, http.StatusBadRequest, map[string]string{"error": "oauth state mismatch"})
		return
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", h.clientID)
	if h.clientSecret != "" {
		form.Set("client_secret", h.clientSecret)
	}
	form.Set("code", code)
	form.Set("redirect_uri", h.redirectURL)
	form.Set("code_verifier", savedState.Verifier)

	tokenReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, h.tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")

	tokenResp, err := h.httpClient.Do(tokenReq)
	if err != nil {
		writeBFFJSON(w, http.StatusBadGateway, map[string]string{"error": "token exchange failed"})
		return
	}
	defer func() { _ = tokenResp.Body.Close() }()

	if tokenResp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(tokenResp.Body, 4096))
		writeBFFJSON(w, http.StatusUnauthorized, map[string]string{"error": "token exchange failed"})
		return
	}
	respBody, err := readBoundedBody(tokenResp.Body, maxOIDCBodyBytes)
	if err != nil {
		writeBFFJSON(w, http.StatusBadGateway, map[string]string{"error": "token exchange failed"})
		return
	}

	var tok oidcTokenResponse
	if err := json.Unmarshal(respBody, &tok); err != nil {
		writeBFFJSON(w, http.StatusBadGateway, map[string]string{"error": "token exchange failed"})
		return
	}

	caller, ok := h.verifyExchangedTokens(r.Context(), tok, savedState.Nonce)
	if !ok {
		writeBFFJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	if _, err := h.sessions.IssueSession(w, caller); err != nil {
		writeBFFJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
		return
	}

	http.Redirect(w, r, sanitizeReturnTo(savedState.ReturnTo), http.StatusFound)
}

func (h *BFFHandler) verifyExchangedTokens(ctx context.Context, tok oidcTokenResponse, expectedNonce string) (Caller, bool) {
	if tok.IDToken != "" {
		if h.idTokenVerifier == nil {
			return Caller{}, false
		}
		caller, err := h.idTokenVerifier.Authenticate(ctx, tok.IDToken)
		if err != nil || strings.TrimSpace(caller.Subject) == "" {
			return Caller{}, false
		}
		if expectedNonce != "" {
			gotNonce, ok := extractVerifiedIDTokenNonce(tok.IDToken)
			if !ok || subtle.ConstantTimeCompare([]byte(gotNonce), []byte(expectedNonce)) != 1 {
				return Caller{}, false
			}
		}
		return caller, true
	}
	if expectedNonce != "" {
		return Caller{}, false
	}
	if tok.AccessToken != "" && h.verifier != nil {
		caller, err := h.verifier.Authenticate(ctx, tok.AccessToken)
		if err == nil && strings.TrimSpace(caller.Subject) != "" {
			return caller, true
		}
	}
	return Caller{}, false
}

func extractVerifiedIDTokenNonce(idToken string) (string, bool) {
	parts := strings.Split(idToken, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", false
	}
	payload, err := strictBase64URL.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var claims struct {
		Nonce string `json:"nonce"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Nonce == "" {
		return "", false
	}
	return claims.Nonce, true
}

// HandleLogout validates CSRF when a session is active, clears session cookies, and returns 200 (POST /auth/logout).
func (h *BFFHandler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h == nil || h.sessions == nil {
		writeBFFJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "auth not configured"})
		return
	}

	if _, sessionCSRF, ok := h.sessions.AuthenticateRequest(r); ok {
		if err := h.sessions.ValidateCSRF(r, sessionCSRF); err != nil {
			writeBFFJSON(w, http.StatusForbidden, map[string]string{"error": "csrf validation failed"})
			return
		}
	}

	h.sessions.ClearSession(w)
	writeBFFJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (h *BFFHandler) callerIsAdmin(caller Caller) bool {
	if h == nil || h.isAdmin == nil {
		return false
	}
	return h.isAdmin(caller)
}

// HandleMe reports the currently authenticated caller from Bearer auth or session cookie (GET /auth/me).
func (h *BFFHandler) HandleMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h == nil {
		writeBFFJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}

	if authVals := r.Header.Values("Authorization"); len(authVals) > 0 {
		if h.verifier == nil || len(authVals) != 1 {
			writeBFFJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		rawToken, ok := strings.CutPrefix(authVals[0], "Bearer ")
		if !ok || rawToken == "" || strings.TrimSpace(rawToken) != rawToken || strings.ContainsAny(rawToken, " \t\r\n") {
			writeBFFJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		caller, err := h.verifier.Authenticate(r.Context(), rawToken)
		if err != nil || strings.TrimSpace(caller.Subject) == "" {
			writeBFFJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
			return
		}
		writeBFFJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"caller":        caller,
			"isAdmin":       h.callerIsAdmin(caller),
		})
		return
	}

	if h.sessions != nil {
		if caller, _, ok := h.sessions.AuthenticateRequest(r); ok {
			writeBFFJSON(w, http.StatusOK, map[string]any{
				"authenticated": true,
				"caller":        caller,
				"isAdmin":       h.callerIsAdmin(caller),
			})
			return
		}
	}

	writeBFFJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
}

func writeBFFJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal server error"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
