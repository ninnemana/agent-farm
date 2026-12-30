package controlplane

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"sigs.k8s.io/agent-sandbox/sandbox-router/authz"
)

// DefaultTokenTTL is the default lifetime for minted Scoped-Token v2 tokens.
const DefaultTokenTTL = time.Hour

// RouteTarget identifies a specific HTTP route inside a Kennel sandbox.
type RouteTarget struct {
	Namespace  string
	KennelName string
	UID        string
	Port       int
	Method     string
	Path       string
}

// TokenMinter mints Ed25519 Scoped-Token v2 tokens compatible with sandbox-router.
type TokenMinter struct {
	privateKey ed25519.PrivateKey
	kid        string
	ttl        time.Duration
}

type signingKeyFile struct {
	KID        string `json:"kid"`
	PrivateKey string `json:"privateKey"`
}

type keySetDocument struct {
	Keys []keySetEntry `json:"keys"`
}

type keySetEntry struct {
	KID       string `json:"kid"`
	PublicKey string `json:"publicKey"`
}

// GenerateTokenMinter creates a new TokenMinter with a freshly generated Ed25519 key pair.
func GenerateTokenMinter(kid string, ttl time.Duration) (*TokenMinter, error) {
	if ttl == 0 {
		ttl = DefaultTokenTTL
	}
	if ttl < time.Second {
		return nil, fmt.Errorf("controlplane: token TTL must be at least %s", time.Second)
	}
	if kid == "" {
		return nil, errors.New("controlplane: key ID must not be empty")
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("controlplane: generate ed25519 signing key: %w", err)
	}
	return NewTokenMinter(priv, kid, ttl)
}

// NewTokenMinter constructs a TokenMinter from an existing Ed25519 private key and validates it
// via a probe mint against the upstream sandbox-router authz package.
func NewTokenMinter(privateKey ed25519.PrivateKey, kid string, ttl time.Duration) (*TokenMinter, error) {
	if ttl == 0 {
		ttl = DefaultTokenTTL
	}
	if ttl < time.Second {
		return nil, fmt.Errorf("controlplane: token TTL must be at least %s", time.Second)
	}
	if kid == "" {
		return nil, errors.New("controlplane: key ID must not be empty")
	}
	if len(privateKey) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("controlplane: ed25519 private key must be %d bytes", ed25519.PrivateKeySize)
	}

	keyCopy := append(ed25519.PrivateKey(nil), privateKey...)
	derived := ed25519.NewKeyFromSeed(keyCopy.Seed())
	if subtle.ConstantTimeCompare(keyCopy[ed25519.SeedSize:], derived[ed25519.SeedSize:]) != 1 {
		return nil, errors.New("controlplane: ed25519 private key public half does not match seed")
	}

	probe := authz.AuthorizationTarget{
		Namespace:   "probe",
		SandboxName: "probe",
		SandboxUID:  "probe-uid",
		Port:        8080,
		Method:      "GET",
		Path:        "/",
	}
	if _, err := authz.MintScopedTokenV2(keyCopy, kid, probe, ttl); err != nil {
		return nil, fmt.Errorf("controlplane: validate signing configuration: %w", err)
	}

	return &TokenMinter{
		privateKey: keyCopy,
		kid:        kid,
		ttl:        ttl,
	}, nil
}

// LoadTokenMinterFromFile loads a JSON signing key file of the form
// {"kid":"...","privateKey":"<base64url-32-or-64-bytes>"}.
func LoadTokenMinterFromFile(path string, ttl time.Duration) (*TokenMinter, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("controlplane: signing key file path must not be empty")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("controlplane: read signing key file: %w", err)
	}

	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()

	var kf signingKeyFile
	if err := dec.Decode(&kf); err != nil {
		return nil, errors.New("controlplane: decode signing key file: invalid JSON or unknown field")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, errors.New("controlplane: signing key file contains trailing data")
	}
	if kf.KID == "" {
		return nil, errors.New("controlplane: signing key file missing kid")
	}
	if kf.PrivateKey == "" || strings.TrimSpace(kf.PrivateKey) != kf.PrivateKey {
		return nil, errors.New("controlplane: signing key file missing or malformed privateKey")
	}

	rawKey, err := decodeBase64URLKey(kf.PrivateKey)
	if err != nil {
		return nil, errors.New("controlplane: signing key file has invalid base64url privateKey")
	}

	var priv ed25519.PrivateKey
	switch len(rawKey) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(rawKey)
	case ed25519.PrivateKeySize:
		derived := ed25519.NewKeyFromSeed(rawKey[:ed25519.SeedSize])
		if subtle.ConstantTimeCompare(rawKey[ed25519.SeedSize:], derived[ed25519.SeedSize:]) != 1 {
			return nil, errors.New("controlplane: signing key public half does not match seed")
		}
		priv = ed25519.PrivateKey(rawKey)
	default:
		return nil, fmt.Errorf("controlplane: signing key must be %d-byte seed or %d-byte private key", ed25519.SeedSize, ed25519.PrivateKeySize)
	}

	return NewTokenMinter(priv, kf.KID, ttl)
}

func decodeBase64URLKey(encoded string) ([]byte, error) {
	if strings.ContainsRune(encoded, '=') {
		return base64.URLEncoding.DecodeString(encoded)
	}
	return base64.RawURLEncoding.DecodeString(encoded)
}

// MintRouteToken mints an Ed25519 Scoped-Token v2 token bound to a specific sandbox route.
func (m *TokenMinter) MintRouteToken(target RouteTarget) (string, time.Time, error) {
	if m == nil || len(m.privateKey) != ed25519.PrivateKeySize {
		return "", time.Time{}, errors.New("controlplane: token minter is not initialized")
	}
	authzTarget := authz.AuthorizationTarget{
		Namespace:   target.Namespace,
		SandboxName: target.KennelName,
		SandboxUID:  target.UID,
		Port:        target.Port,
		Method:      target.Method,
		Path:        target.Path,
	}
	tok, err := authz.MintScopedTokenV2(m.privateKey, m.kid, authzTarget, m.ttl)
	if err != nil {
		return "", time.Time{}, err
	}
	exp, err := extractTokenExpiry(tok)
	if err != nil {
		return "", time.Time{}, err
	}
	return tok, exp, nil
}

// MintSandboxToken mints an Ed25519 Scoped-Token v2 token authorizing all routes of one Sandbox UID.
func (m *TokenMinter) MintSandboxToken(namespace, kennelName, uid string) (string, time.Time, error) {
	if m == nil || len(m.privateKey) != ed25519.PrivateKeySize {
		return "", time.Time{}, errors.New("controlplane: token minter is not initialized")
	}
	tok, err := authz.MintScopedTokenV2Sandbox(m.privateKey, m.kid, namespace, kennelName, uid, m.ttl)
	if err != nil {
		return "", time.Time{}, err
	}
	exp, err := extractTokenExpiry(tok)
	if err != nil {
		return "", time.Time{}, err
	}
	return tok, exp, nil
}

func extractTokenExpiry(tok string) (time.Time, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 4 {
		return time.Time{}, errors.New("controlplane: minted token has unexpected wire format")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return time.Time{}, fmt.Errorf("controlplane: decode minted token payload: %w", err)
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return time.Time{}, fmt.Errorf("controlplane: unmarshal minted token claims: %w", err)
	}
	if claims.Exp <= 0 {
		return time.Time{}, errors.New("controlplane: minted token missing valid exp claim")
	}
	return time.Unix(claims.Exp, 0).UTC(), nil
}

// KeySetJSON returns the JSON public verification key set compatible with
// authz.ParseScopedTokenVerificationKeys.
func (m *TokenMinter) KeySetJSON() ([]byte, error) {
	if m == nil || len(m.privateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("controlplane: token minter is not initialized")
	}
	doc := keySetDocument{
		Keys: []keySetEntry{
			{
				KID:       m.kid,
				PublicKey: base64.RawURLEncoding.EncodeToString(m.PublicKey()),
			},
		},
	}
	return json.Marshal(doc)
}

// PublicKey returns a defensive copy of the Ed25519 public verification key.
func (m *TokenMinter) PublicKey() ed25519.PublicKey {
	if m == nil || len(m.privateKey) != ed25519.PrivateKeySize {
		return nil
	}
	pub := m.privateKey.Public().(ed25519.PublicKey)
	return append(ed25519.PublicKey(nil), pub...)
}

// KeyID returns the key identifier (kid) protected by minted tokens.
func (m *TokenMinter) KeyID() string {
	if m == nil {
		return ""
	}
	return m.kid
}
