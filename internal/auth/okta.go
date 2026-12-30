package auth

import (
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/agent-farm/agent-farm/internal/controlplane"
)

var strictBase64URL = base64.RawURLEncoding.Strict()

const (
	defaultGroupsClaim     = "groups"
	defaultTeamClaim       = "team"
	defaultClockSkew       = 30 * time.Second
	defaultCacheTTL        = 15 * time.Minute
	defaultRefreshCooldown = 10 * time.Second
	defaultHTTPTimeout     = 10 * time.Second
	maxOIDCResponseBytes   = 1 << 20 // 1 MiB
	maxTokenBytes          = 64 << 10
	minRSAModulusBits      = 2048
)

// OktaConfig configures OIDC discovery, JWKS caching, and JWT validation for OktaAuthenticator.
type OktaConfig struct {
	// Issuer is the expected OIDC issuer URL. Must use https:// unless AllowInsecureHTTP is true
	// and the host is a loopback address (127.0.0.1, localhost, or ::1).
	Issuer string
	// Audience is the required JWT aud claim value (matched against either a string or string array).
	Audience string
	// ClientID optionally restricts tokens to a specific OAuth client. When non-empty, the token
	// must carry either cid == ClientID or azp == ClientID.
	ClientID string
	// GroupsClaim names the JWT claim containing group names (default "groups").
	GroupsClaim string
	// TeamClaim names the JWT claim containing the caller's team (default "team").
	TeamClaim string
	// ClockSkew is the allowed leeway when validating exp, nbf, and iat (default 30s).
	ClockSkew time.Duration
	// CacheTTL is how long fetched JWKS keys remain valid before refresh (default 15m).
	CacheTTL time.Duration
	// RefreshCooldown rate-limits unknown-kid JWKS refreshes to prevent refresh-storm DoS (default 10s).
	RefreshCooldown time.Duration
	// HTTPClient is optionally used for OIDC discovery and JWKS fetches. Redirects are always disabled.
	HTTPClient *http.Client
	// Now returns the current time (default time.Now).
	Now func() time.Time
	// AllowInsecureHTTP permits http:// issuer and jwks_uri on loopback hosts only (for local tests).
	AllowInsecureHTTP bool
}

type jwkEntry struct {
	kid       string
	alg       string
	key       any
	ambiguous bool
}

type jwksRefreshCall struct {
	done chan struct{}
	err  error
}

// OktaAuthenticator verifies Okta OIDC JWTs using OIDC discovery and cached JWKS keys.
type OktaAuthenticator struct {
	issuer            string
	audience          string
	clientID          string
	groupsClaim       string
	teamClaim         string
	clockSkew         time.Duration
	cacheTTL          time.Duration
	refreshCooldown   time.Duration
	allowInsecureHTTP bool
	jwksURI           string
	httpClient        *http.Client
	now               func() time.Time

	mu                 sync.RWMutex
	keys               map[string]jwkEntry
	fetchedAt          time.Time
	lastRefreshAttempt time.Time
	lastRefreshFailed  bool
	inflight           *jwksRefreshCall
}

type oidcDiscoveryDocument struct {
	Issuer  string `json:"issuer"`
	JWKSURI string `json:"jwks_uri"`
}

type jwksDocument struct {
	Keys []jwkKey `json:"keys"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type jwtHeader struct {
	Alg  string   `json:"alg"`
	Kid  string   `json:"kid"`
	Typ  string   `json:"typ"`
	Crit []string `json:"crit"`
}

// NewOktaAuthenticator validates cfg, performs OIDC discovery against
// <issuer>/.well-known/openid-configuration, and returns an authenticator that lazily fetches
// and caches JWKS keys.
func NewOktaAuthenticator(cfg OktaConfig) (*OktaAuthenticator, error) {
	if err := validateEndpointURL(cfg.Issuer, cfg.AllowInsecureHTTP, true); err != nil {
		return nil, fmt.Errorf("oidc: invalid issuer: %w", err)
	}
	if strings.TrimSpace(cfg.Audience) == "" || strings.TrimSpace(cfg.Audience) != cfg.Audience {
		return nil, errors.New("oidc: audience is required")
	}
	if cfg.ClockSkew < 0 {
		return nil, errors.New("oidc: clock skew must not be negative")
	}
	if cfg.CacheTTL < 0 {
		return nil, errors.New("oidc: cache TTL must not be negative")
	}
	if cfg.RefreshCooldown < 0 {
		return nil, errors.New("oidc: refresh cooldown must not be negative")
	}

	groupsClaim := cfg.GroupsClaim
	if groupsClaim == "" {
		groupsClaim = defaultGroupsClaim
	}
	teamClaim := cfg.TeamClaim
	if teamClaim == "" {
		teamClaim = defaultTeamClaim
	}
	clockSkew := cfg.ClockSkew
	if clockSkew == 0 {
		clockSkew = defaultClockSkew
	}
	cacheTTL := cfg.CacheTTL
	if cacheTTL == 0 {
		cacheTTL = defaultCacheTTL
	}
	refreshCooldown := cfg.RefreshCooldown
	if refreshCooldown == 0 {
		refreshCooldown = defaultRefreshCooldown
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	httpClient := buildNoRedirectHTTPClient(cfg.HTTPClient)

	discoveryURL := strings.TrimRight(cfg.Issuer, "/") + "/.well-known/openid-configuration"
	discCtx, cancel := context.WithTimeout(context.Background(), httpClient.Timeout)
	defer cancel()

	body, err := fetchBoundedJSON(discCtx, httpClient, discoveryURL)
	if err != nil {
		return nil, fmt.Errorf("oidc: discovery fetch failed: %w", err)
	}

	var doc oidcDiscoveryDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("oidc: decode discovery document: %w", err)
	}
	if doc.Issuer != cfg.Issuer {
		return nil, fmt.Errorf("oidc: discovered issuer %q does not match configured issuer %q", doc.Issuer, cfg.Issuer)
	}
	if err := validateEndpointURL(doc.JWKSURI, cfg.AllowInsecureHTTP, false); err != nil {
		return nil, fmt.Errorf("oidc: invalid jwks_uri: %w", err)
	}

	return &OktaAuthenticator{
		issuer:            cfg.Issuer,
		audience:          cfg.Audience,
		clientID:          cfg.ClientID,
		groupsClaim:       groupsClaim,
		teamClaim:         teamClaim,
		clockSkew:         clockSkew,
		cacheTTL:          cacheTTL,
		refreshCooldown:   refreshCooldown,
		allowInsecureHTTP: cfg.AllowInsecureHTTP,
		jwksURI:           doc.JWKSURI,
		httpClient:        httpClient,
		now:               nowFn,
	}, nil
}

func buildNoRedirectHTTPClient(base *http.Client) *http.Client {
	noRedirect := func(*http.Request, []*http.Request) error {
		return errors.New("oidc: HTTP redirects are not allowed")
	}
	if base == nil {
		return &http.Client{
			Timeout:       defaultHTTPTimeout,
			CheckRedirect: noRedirect,
		}
	}
	cloned := *base
	if cloned.Timeout <= 0 {
		cloned.Timeout = defaultHTTPTimeout
	}
	cloned.CheckRedirect = noRedirect
	return &cloned
}

func validateEndpointURL(raw string, allowInsecureHTTP bool, strictIssuer bool) error {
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
	if strictIssuer && (u.RawQuery != "" || u.Fragment != "") {
		return errors.New("issuer URL must not contain query parameters or fragment")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if !allowInsecureHTTP {
			return errors.New("https scheme is required")
		}
		if !isLoopbackHost(u.Hostname()) {
			return errors.New("insecure http is only allowed for loopback hosts (127.0.0.1, localhost, ::1)")
		}
		return nil
	default:
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	switch strings.ToLower(host) {
	case "127.0.0.1", "localhost", "::1":
		return true
	default:
		return false
	}
}

func fetchBoundedJSON(ctx context.Context, client *http.Client, targetURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("unexpected HTTP status %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOIDCResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxOIDCResponseBytes {
		return nil, errors.New("response body exceeds maximum allowed size")
	}
	return body, nil
}

// Authenticate verifies bearerToken as a compact JWS signed by a key from the configured Okta JWKS
// and validates standard OIDC/JWT claims before returning the verified Caller identity.
func (a *OktaAuthenticator) Authenticate(ctx context.Context, bearerToken string) (controlplane.Caller, error) {
	if a == nil {
		return controlplane.Caller{}, errors.New("oidc: authenticator is not initialized")
	}
	if bearerToken == "" || len(bearerToken) > maxTokenBytes || strings.ContainsAny(bearerToken, " \t\r\n") {
		return controlplane.Caller{}, errors.New("oidc: invalid bearer token format")
	}

	parts := strings.Split(bearerToken, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return controlplane.Caller{}, errors.New("oidc: malformed compact JWS")
	}
	headerB64, payloadB64, sigB64 := parts[0], parts[1], parts[2]

	headerBytes, err := strictBase64URL.DecodeString(headerB64)
	if err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid JWT header encoding")
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid JWT header JSON")
	}
	if len(hdr.Crit) > 0 {
		return controlplane.Caller{}, errors.New("oidc: unsupported critical JWT header extension")
	}

	// Strict algorithm allowlist enforced before any JWKS lookup.
	switch hdr.Alg {
	case "RS256", "ES256", "EdDSA":
	default:
		return controlplane.Caller{}, errors.New("oidc: unsupported JWT signing algorithm")
	}
	if hdr.Kid == "" || strings.TrimSpace(hdr.Kid) != hdr.Kid {
		return controlplane.Caller{}, errors.New("oidc: missing or malformed JWT kid header")
	}

	sigBytes, err := strictBase64URL.DecodeString(sigB64)
	if err != nil || len(sigBytes) == 0 {
		return controlplane.Caller{}, errors.New("oidc: invalid JWT signature encoding")
	}

	entry, err := a.lookupKey(ctx, hdr.Kid)
	if err != nil {
		return controlplane.Caller{}, err
	}
	if entry.ambiguous {
		return controlplane.Caller{}, errors.New("oidc: ambiguous signing key ID")
	}
	if entry.alg != "" && entry.alg != hdr.Alg {
		return controlplane.Caller{}, errors.New("oidc: signing key algorithm mismatch")
	}

	signingInput := headerB64 + "." + payloadB64
	if err := verifySignature(hdr.Alg, entry.key, signingInput, sigBytes); err != nil {
		return controlplane.Caller{}, err
	}

	payloadBytes, err := strictBase64URL.DecodeString(payloadB64)
	if err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid JWT payload encoding")
	}
	var claims map[string]json.RawMessage
	if err := json.Unmarshal(payloadBytes, &claims); err != nil || claims == nil {
		return controlplane.Caller{}, errors.New("oidc: invalid JWT payload JSON")
	}

	return a.validateAndExtractClaims(claims)
}

func (a *OktaAuthenticator) lookupKey(ctx context.Context, kid string) (jwkEntry, error) {
	if err := ctx.Err(); err != nil {
		return jwkEntry{}, fmt.Errorf("oidc: context canceled: %w", err)
	}

	now := a.now()
	a.mu.RLock()
	expired := a.fetchedAt.IsZero() || now.Sub(a.fetchedAt) >= a.cacheTTL
	if !expired {
		if entry, ok := a.keys[kid]; ok {
			a.mu.RUnlock()
			return entry, nil
		}
		if !a.lastRefreshAttempt.IsZero() && now.Sub(a.lastRefreshAttempt) < a.refreshCooldown {
			a.mu.RUnlock()
			return jwkEntry{}, errors.New("oidc: unknown signing key")
		}
	}
	a.mu.RUnlock()

	a.mu.Lock()
	now = a.now()
	expired = a.fetchedAt.IsZero() || now.Sub(a.fetchedAt) >= a.cacheTTL
	if !expired {
		if entry, ok := a.keys[kid]; ok {
			a.mu.Unlock()
			return entry, nil
		}
		if !a.lastRefreshAttempt.IsZero() && now.Sub(a.lastRefreshAttempt) < a.refreshCooldown {
			a.mu.Unlock()
			return jwkEntry{}, errors.New("oidc: unknown signing key")
		}
	} else if a.lastRefreshFailed && !a.lastRefreshAttempt.IsZero() && now.Sub(a.lastRefreshAttempt) < a.refreshCooldown {
		a.mu.Unlock()
		return jwkEntry{}, errors.New("oidc: JWKS refresh temporarily rate-limited after failure")
	}

	call := a.inflight
	if call == nil {
		call = &jwksRefreshCall{done: make(chan struct{})}
		a.inflight = call
		go a.runJWKSRefresh(call)
	}
	a.mu.Unlock()

	select {
	case <-call.done:
	case <-ctx.Done():
		return jwkEntry{}, fmt.Errorf("oidc: context canceled: %w", ctx.Err())
	}
	if err := ctx.Err(); err != nil {
		return jwkEntry{}, fmt.Errorf("oidc: context canceled: %w", err)
	}
	if call.err != nil {
		return jwkEntry{}, fmt.Errorf("oidc: refresh JWKS failed: %w", call.err)
	}

	a.mu.RLock()
	entry, ok := a.keys[kid]
	a.mu.RUnlock()
	if !ok {
		return jwkEntry{}, errors.New("oidc: unknown signing key")
	}
	return entry, nil
}

func (a *OktaAuthenticator) runJWKSRefresh(call *jwksRefreshCall) {
	fetchTimeout := a.httpClient.Timeout
	if fetchTimeout <= 0 {
		fetchTimeout = defaultHTTPTimeout
	}
	// Decouple shared JWKS fetch from individual caller cancellation so a disconnected
	// client cannot abort the refresh and poison the shared RefreshCooldown.
	fetchCtx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()

	keys, err := a.fetchJWKS(fetchCtx)
	attemptTime := a.now()

	a.mu.Lock()
	a.lastRefreshAttempt = attemptTime
	if err != nil {
		a.lastRefreshFailed = true
	} else {
		a.keys = keys
		a.fetchedAt = attemptTime
		a.lastRefreshFailed = false
	}
	a.inflight = nil
	a.mu.Unlock()

	call.err = err
	close(call.done)
}

func (a *OktaAuthenticator) fetchJWKS(ctx context.Context) (map[string]jwkEntry, error) {
	body, err := fetchBoundedJSON(ctx, a.httpClient, a.jwksURI)
	if err != nil {
		return nil, err
	}
	var doc jwksDocument
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("decode JWKS document")
	}

	parsed := make(map[string]jwkEntry, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kid == "" {
			continue
		}
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		pub, ok := parseJWKPublicKey(k)
		if !ok {
			continue
		}
		if existing, dup := parsed[k.Kid]; dup {
			existing.ambiguous = true
			parsed[k.Kid] = existing
			continue
		}
		parsed[k.Kid] = jwkEntry{
			kid: k.Kid,
			alg: k.Alg,
			key: pub,
		}
	}
	return parsed, nil
}

func parseJWKPublicKey(k jwkKey) (any, bool) {
	switch k.Kty {
	case "RSA":
		nBytes, err := strictBase64URL.DecodeString(k.N)
		if err != nil || len(nBytes) == 0 {
			return nil, false
		}
		eBytes, err := strictBase64URL.DecodeString(k.E)
		if err != nil || len(eBytes) == 0 {
			return nil, false
		}
		nInt := new(big.Int).SetBytes(nBytes)
		eInt := new(big.Int).SetBytes(eBytes)
		if nInt.BitLen() < minRSAModulusBits || !eInt.IsInt64() {
			return nil, false
		}
		e := eInt.Int64()
		if e < 3 || e%2 == 0 || e > math.MaxInt32 {
			return nil, false
		}
		return &rsa.PublicKey{N: nInt, E: int(e)}, true

	case "EC":
		if k.Crv != "P-256" {
			return nil, false
		}
		xBytes, err := strictBase64URL.DecodeString(k.X)
		if err != nil || len(xBytes) != 32 {
			return nil, false
		}
		yBytes, err := strictBase64URL.DecodeString(k.Y)
		if err != nil || len(yBytes) != 32 {
			return nil, false
		}
		uncompressed := make([]byte, 1+32+32)
		uncompressed[0] = 0x04
		copy(uncompressed[1:33], xBytes)
		copy(uncompressed[33:65], yBytes)
		if _, err := ecdh.P256().NewPublicKey(uncompressed); err != nil {
			return nil, false
		}
		return &ecdsa.PublicKey{
			Curve: elliptic.P256(),
			X:     new(big.Int).SetBytes(xBytes),
			Y:     new(big.Int).SetBytes(yBytes),
		}, true

	case "OKP":
		if k.Crv != "Ed25519" {
			return nil, false
		}
		xBytes, err := strictBase64URL.DecodeString(k.X)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, false
		}
		return ed25519.PublicKey(xBytes), true

	default:
		return nil, false
	}
}

func verifySignature(alg string, key any, signingInput string, sigBytes []byte) error {
	switch alg {
	case "RS256":
		pub, ok := key.(*rsa.PublicKey)
		if !ok {
			return errors.New("oidc: signing key type mismatch for RS256")
		}
		sum := sha256.Sum256([]byte(signingInput))
		if err := rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sigBytes); err != nil {
			return errors.New("oidc: signature verification failed")
		}
		return nil

	case "ES256":
		pub, ok := key.(*ecdsa.PublicKey)
		if !ok || pub.Curve != elliptic.P256() {
			return errors.New("oidc: signing key type mismatch for ES256")
		}
		if len(sigBytes) != 64 {
			return errors.New("oidc: invalid ES256 signature length")
		}
		r := new(big.Int).SetBytes(sigBytes[:32])
		s := new(big.Int).SetBytes(sigBytes[32:])
		if r.Sign() <= 0 || s.Sign() <= 0 {
			return errors.New("oidc: signature verification failed")
		}
		sum := sha256.Sum256([]byte(signingInput))
		if !ecdsa.Verify(pub, sum[:], r, s) {
			return errors.New("oidc: signature verification failed")
		}
		return nil

	case "EdDSA":
		pub, ok := key.(ed25519.PublicKey)
		if !ok || len(pub) != ed25519.PublicKeySize {
			return errors.New("oidc: signing key type mismatch for EdDSA")
		}
		if len(sigBytes) != ed25519.SignatureSize {
			return errors.New("oidc: invalid EdDSA signature length")
		}
		if !ed25519.Verify(pub, []byte(signingInput), sigBytes) {
			return errors.New("oidc: signature verification failed")
		}
		return nil

	default:
		return errors.New("oidc: unsupported JWT signing algorithm")
	}
}

func (a *OktaAuthenticator) validateAndExtractClaims(claims map[string]json.RawMessage) (controlplane.Caller, error) {
	iss, ok, err := getStringClaim(claims, "iss")
	if err != nil || !ok || iss != a.issuer {
		return controlplane.Caller{}, errors.New("oidc: invalid or mismatched iss claim")
	}

	audMatch, err := audienceMatches(claims["aud"], a.audience)
	if err != nil || !audMatch {
		return controlplane.Caller{}, errors.New("oidc: invalid or mismatched aud claim")
	}

	now := a.now()

	expTime, ok, err := getNumericDateClaim(claims, "exp")
	if err != nil || !ok {
		return controlplane.Caller{}, errors.New("oidc: missing or invalid exp claim")
	}
	if now.After(expTime.Add(a.clockSkew)) {
		return controlplane.Caller{}, errors.New("oidc: token expired")
	}

	if nbfTime, hasNbf, err := getNumericDateClaim(claims, "nbf"); err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid nbf claim")
	} else if hasNbf && now.Add(a.clockSkew).Before(nbfTime) {
		return controlplane.Caller{}, errors.New("oidc: token not yet valid")
	}

	if iatTime, hasIat, err := getNumericDateClaim(claims, "iat"); err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid iat claim")
	} else if hasIat && iatTime.After(now.Add(a.clockSkew)) {
		return controlplane.Caller{}, errors.New("oidc: token iat is in the future")
	}

	sub, ok, err := getStringClaim(claims, "sub")
	if err != nil || !ok || strings.TrimSpace(sub) == "" {
		return controlplane.Caller{}, errors.New("oidc: missing or empty sub claim")
	}

	if a.clientID != "" {
		cid, _, cidErr := getStringClaim(claims, "cid")
		if cidErr != nil {
			return controlplane.Caller{}, errors.New("oidc: invalid cid claim")
		}
		azp, _, azpErr := getStringClaim(claims, "azp")
		if azpErr != nil {
			return controlplane.Caller{}, errors.New("oidc: invalid azp claim")
		}
		if cid != a.clientID && azp != a.clientID {
			return controlplane.Caller{}, errors.New("oidc: client ID mismatch")
		}
	}

	email, _, err := getStringClaim(claims, "email")
	if err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid email claim")
	}
	team, _, err := getStringClaim(claims, a.teamClaim)
	if err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid team claim")
	}
	displayName, _, err := getStringClaim(claims, "name")
	if err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid name claim")
	}
	groups, err := getStringSliceClaim(claims, a.groupsClaim)
	if err != nil {
		return controlplane.Caller{}, errors.New("oidc: invalid groups claim")
	}

	return controlplane.Caller{
		Subject:     sub,
		Email:       email,
		Team:        team,
		DisplayName: displayName,
		Groups:      groups,
	}, nil
}

func isNullRaw(raw json.RawMessage) bool {
	return len(raw) == 0 || string(raw) == "null"
}

func getStringClaim(claims map[string]json.RawMessage, name string) (string, bool, error) {
	raw, exists := claims[name]
	if !exists || isNullRaw(raw) {
		return "", false, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false, err
	}
	return s, true, nil
}

func getStringSliceClaim(claims map[string]json.RawMessage, name string) ([]string, error) {
	raw, exists := claims[name]
	if !exists || isNullRaw(raw) {
		return nil, nil
	}
	var items []string
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func audienceMatches(raw json.RawMessage, want string) (bool, error) {
	if isNullRaw(raw) {
		return false, nil
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == want, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		for _, aud := range list {
			if aud == want {
				return true, nil
			}
		}
		return false, nil
	}
	return false, errors.New("invalid aud claim type")
}

func getNumericDateClaim(claims map[string]json.RawMessage, name string) (time.Time, bool, error) {
	raw, exists := claims[name]
	if !exists || isNullRaw(raw) {
		return time.Time{}, false, nil
	}
	var num float64
	if err := json.Unmarshal(raw, &num); err != nil {
		return time.Time{}, false, err
	}
	if math.IsNaN(num) || math.IsInf(num, 0) || num < -62135596800 || num > 253402300799 {
		return time.Time{}, false, errors.New("numeric date out of range")
	}
	sec, frac := math.Modf(num)
	return time.Unix(int64(sec), int64(frac*1e9)).UTC(), true, nil
}
