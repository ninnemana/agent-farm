package controlplane

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type stubTokenVerifier struct {
	tokens map[string]Caller
}

func (s *stubTokenVerifier) Authenticate(_ context.Context, rawToken string) (Caller, error) {
	if c, ok := s.tokens[rawToken]; ok {
		return c, nil
	}
	return Caller{}, errors.New("invalid token")
}

func testSessionSecret(seed byte) []byte {
	secret := make([]byte, 32)
	for i := range secret {
		secret[i] = seed + byte(i)
	}
	return secret
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestSessionManager_ValidationAndRoundTrip(t *testing.T) {
	t.Run("rejects short secret", func(t *testing.T) {
		if _, err := NewSessionManager(make([]byte, 31), time.Hour, false); err == nil {
			t.Fatal("expected error for secret shorter than 32 bytes")
		}
	})

	t.Run("rejects negative ttl", func(t *testing.T) {
		if _, err := NewSessionManager(testSessionSecret(1), -time.Second, false); err == nil {
			t.Fatal("expected error for negative ttl")
		}
	})

	t.Run("issues encrypted cookies with secure flags and authenticates", func(t *testing.T) {
		now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
		sm, err := NewSessionManager(testSessionSecret(7), 10*time.Minute, false)
		if err != nil {
			t.Fatalf("NewSessionManager: %v", err)
		}
		sm.Now = func() time.Time { return now }

		alice := Caller{
			Subject:     "okta|alice",
			Email:       "alice@example.com",
			Team:        "platform",
			DisplayName: "Alice",
			Groups:      []string{"eng", "admin"},
		}
		rec := httptest.NewRecorder()
		csrf, err := sm.IssueSession(rec, alice)
		if err != nil {
			t.Fatalf("IssueSession: %v", err)
		}
		if csrf == "" {
			t.Fatal("expected non-empty csrf token")
		}

		cookies := rec.Result().Cookies()
		sessCookie := findCookie(cookies, SessionCookieName)
		csrfCookie := findCookie(cookies, CSRFCookieName)
		if sessCookie == nil || csrfCookie == nil {
			t.Fatalf("expected both %s and %s cookies, got %+v", SessionCookieName, CSRFCookieName, cookies)
		}
		if !sessCookie.HttpOnly || !sessCookie.Secure || sessCookie.SameSite != http.SameSiteLaxMode || sessCookie.Path != "/" {
			t.Fatalf("unexpected session cookie flags: %+v", sessCookie)
		}
		if csrfCookie.HttpOnly || !csrfCookie.Secure || csrfCookie.SameSite != http.SameSiteLaxMode || csrfCookie.Path != "/" {
			t.Fatalf("unexpected csrf cookie flags: %+v", csrfCookie)
		}
		if csrfCookie.Value != csrf {
			t.Fatalf("csrf cookie value = %q, want %q", csrfCookie.Value, csrf)
		}
		// Session cookie must be encrypted (not containing plaintext subject or email).
		if strings.Contains(sessCookie.Value, "alice") || strings.Contains(sessCookie.Value, "okta") {
			t.Fatalf("session cookie leaked plaintext caller data: %q", sessCookie.Value)
		}

		req := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
		req.AddCookie(sessCookie)
		gotCaller, gotCSRF, ok := sm.AuthenticateRequest(req)
		if !ok {
			t.Fatal("AuthenticateRequest returned ok=false, want true")
		}
		if gotCaller.Subject != alice.Subject || gotCaller.Email != alice.Email || gotCaller.Team != alice.Team || gotCSRF != csrf {
			t.Fatalf("AuthenticateRequest = (%+v, %q), want (%+v, %q)", gotCaller, gotCSRF, alice, csrf)
		}

		// Tampered session cookie is rejected.
		tampered := *sessCookie
		tampered.Value = tampered.Value[:len(tampered.Value)-1] + "A"
		if tampered.Value == sessCookie.Value {
			tampered.Value = tampered.Value[:len(tampered.Value)-1] + "B"
		}
		tamperedReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
		tamperedReq.AddCookie(&tampered)
		if _, _, ok := sm.AuthenticateRequest(tamperedReq); ok {
			t.Fatal("tampered session cookie was accepted")
		}

		// Cookie encrypted with a different key is rejected.
		otherSM, err := NewSessionManager(testSessionSecret(99), 10*time.Minute, false)
		if err != nil {
			t.Fatalf("NewSessionManager other: %v", err)
		}
		otherSM.Now = func() time.Time { return now }
		if _, _, ok := otherSM.AuthenticateRequest(req); ok {
			t.Fatal("session cookie from different key was accepted")
		}

		// Expired session is rejected (now > ExpiresAtUnix).
		sm.Now = func() time.Time { return now.Add(10*time.Minute + time.Second) }
		if _, _, ok := sm.AuthenticateRequest(req); ok {
			t.Fatal("expired session cookie was accepted")
		}

		// ClearSession expires both cookies immediately.
		clearRec := httptest.NewRecorder()
		sm.ClearSession(clearRec)
		cleared := clearRec.Result().Cookies()
		cSess := findCookie(cleared, SessionCookieName)
		cCSRF := findCookie(cleared, CSRFCookieName)
		if cSess == nil || cSess.MaxAge != -1 || !cSess.HttpOnly {
			t.Fatalf("unexpected cleared session cookie: %+v", cSess)
		}
		if cCSRF == nil || cCSRF.MaxAge != -1 || cCSRF.HttpOnly {
			t.Fatalf("unexpected cleared csrf cookie: %+v", cCSRF)
		}
	})

	t.Run("insecureCookies disables Secure attribute for local dev", func(t *testing.T) {
		sm, err := NewSessionManager(testSessionSecret(3), time.Hour, true)
		if err != nil {
			t.Fatalf("NewSessionManager: %v", err)
		}
		rec := httptest.NewRecorder()
		if _, err := sm.IssueSession(rec, Caller{Subject: "okta|dev"}); err != nil {
			t.Fatalf("IssueSession: %v", err)
		}
		for _, c := range rec.Result().Cookies() {
			if c.Secure {
				t.Fatalf("cookie %s had Secure=true when insecureCookies=true", c.Name)
			}
		}
	})
}

func TestSessionManager_ValidateCSRF(t *testing.T) {
	sm, err := NewSessionManager(testSessionSecret(5), time.Hour, false)
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	const token = "csrf-secret-token-value"

	cases := []struct {
		name      string
		method    string
		host      string
		header    string
		cookie    string
		origin    string
		referer   string
		wantError bool
	}{
		{name: "GET skips CSRF", method: http.MethodGet, host: "app.example.com", wantError: false},
		{name: "HEAD skips CSRF", method: http.MethodHead, host: "app.example.com", wantError: false},
		{name: "POST missing header", method: http.MethodPost, host: "app.example.com", cookie: token, wantError: true},
		{name: "POST missing cookie", method: http.MethodPost, host: "app.example.com", header: token, wantError: true},
		{name: "POST mismatched header", method: http.MethodPost, host: "app.example.com", header: "wrong", cookie: token, wantError: true},
		{name: "POST mismatched cookie", method: http.MethodPost, host: "app.example.com", header: token, cookie: "wrong", wantError: true},
		{name: "POST valid without Origin or Referer", method: http.MethodPost, host: "app.example.com", header: token, cookie: token, wantError: false},
		{name: "POST valid same-origin Origin", method: http.MethodPost, host: "app.example.com", header: token, cookie: token, origin: "https://app.example.com", wantError: false},
		{name: "POST valid same-origin Referer", method: http.MethodPost, host: "127.0.0.1:8080", header: token, cookie: token, referer: "http://127.0.0.1:8080/sandboxes", wantError: false},
		{name: "POST cross-origin Origin rejected", method: http.MethodPost, host: "app.example.com", header: token, cookie: token, origin: "https://evil.example.com", wantError: true},
		{name: "POST null Origin rejected", method: http.MethodPost, host: "app.example.com", header: token, cookie: token, origin: "null", wantError: true},
		{name: "POST cross-origin Referer rejected", method: http.MethodPost, host: "app.example.com", header: token, cookie: token, referer: "https://evil.example.com/attack", wantError: true},
		{name: "DELETE enforces CSRF", method: http.MethodDelete, host: "app.example.com", cookie: token, wantError: true},
		{name: "PATCH enforces CSRF", method: http.MethodPatch, host: "app.example.com", cookie: token, wantError: true},
		{name: "PUT enforces CSRF", method: http.MethodPut, host: "app.example.com", header: token, cookie: token, origin: "https://app.example.com", wantError: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "https://"+tc.host+"/v1/sandboxes", nil)
			req.Host = tc.host
			if tc.header != "" {
				req.Header.Set(CSRFHeaderName, tc.header)
			}
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: CSRFCookieName, Value: tc.cookie})
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.referer != "" {
				req.Header.Set("Referer", tc.referer)
			}
			err := sm.ValidateCSRF(req, token)
			if tc.wantError && err == nil {
				t.Fatal("expected CSRF error, got nil")
			}
			if !tc.wantError && err != nil {
				t.Fatalf("unexpected CSRF error: %v", err)
			}
		})
	}
}

func testMockJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": "EdDSA", "typ": "JWT"})
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal claims: %v", err)
	}
	return base64.RawURLEncoding.EncodeToString(header) + "." +
		base64.RawURLEncoding.EncodeToString(payload) + ".mock-sig"
}

func TestBFFHandler_FullPKCEFlowAndSecurity(t *testing.T) {
	var (
		recordedChallenge string
		recordedClientSec string
		recordedRedirect  string
		recordedCode      string
		issuedIDTok       string
		idpSrv            *httptest.Server
	)

	const (
		clientID     = "agentfarm-web"
		clientSecret = "super-secret-oidc-value"
		redirectURL  = "http://127.0.0.1:8080/auth/callback"
	)

	idpMux := http.NewServeMux()
	idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 idpSrv.URL,
			"authorization_endpoint": idpSrv.URL + "/oauth2/authorize",
			"token_endpoint":         idpSrv.URL + "/oauth2/token",
		})
	})
	idpMux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		if r.FormValue("grant_type") != "authorization_code" {
			http.Error(w, "bad grant_type", http.StatusBadRequest)
			return
		}
		if r.FormValue("client_id") != clientID {
			http.Error(w, "bad client_id", http.StatusUnauthorized)
			return
		}
		recordedClientSec = r.FormValue("client_secret")
		recordedRedirect = r.FormValue("redirect_uri")
		recordedCode = r.FormValue("code")

		verifier := r.FormValue("code_verifier")
		sum := sha256.Sum256([]byte(verifier))
		gotChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
		if gotChallenge != recordedChallenge {
			http.Error(w, "pkce mismatch", http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id_token":     issuedIDTok,
			"access_token": "mock-access-token",
			"token_type":   "Bearer",
		})
	})
	idpSrv = httptest.NewServer(idpMux)
	defer idpSrv.Close()

	sm, err := NewSessionManager(testSessionSecret(11), time.Hour, true)
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com", Team: "core", DisplayName: "Alice"}
	verifier := &stubTokenVerifier{
		tokens: map[string]Caller{
			"direct-bearer-ok": alice,
		},
	}

	// Rejects HTTP issuer when AllowInsecureHTTP is false.
	if _, err := NewBFFHandler(BFFConfig{
		Issuer:            idpSrv.URL,
		ClientID:          clientID,
		ClientSecret:      clientSecret,
		RedirectURL:       redirectURL,
		Sessions:          sm,
		Verifier:          verifier,
		HTTPClient:        idpSrv.Client(),
		AllowInsecureHTTP: false,
	}); err == nil {
		t.Fatal("expected error for http:// issuer when AllowInsecureHTTP is false")
	}

	bff, err := NewBFFHandler(BFFConfig{
		Issuer:            idpSrv.URL,
		ClientID:          clientID,
		ClientSecret:      clientSecret,
		RedirectURL:       redirectURL,
		Sessions:          sm,
		Verifier:          verifier,
		HTTPClient:        idpSrv.Client(),
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("NewBFFHandler: %v", err)
	}

	// 1. Open-redirect validation on returnTo.
	for _, malicious := range []string{
		"https://evil.com/phish",
		"//evil.com/phish",
		"/\\evil.com",
		"javascript:alert(1)",
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/auth/login?returnTo="+url.QueryEscape(malicious), nil)
		bff.HandleLogin(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("HandleLogin(%q) status = %d, want 302", malicious, rec.Code)
		}
		stateCookie := findCookie(rec.Result().Cookies(), StateCookieName)
		if stateCookie == nil {
			t.Fatalf("missing %s cookie", StateCookieName)
		}
		// Verify state cookie cannot be replayed as a session cookie!
		replayReq := httptest.NewRequest(http.MethodGet, "/v1/sandboxes", nil)
		replayReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: stateCookie.Value})
		if _, _, ok := sm.AuthenticateRequest(replayReq); ok {
			t.Fatal("OIDC state cookie was accepted as a session cookie!")
		}
	}

	// 2. Full login -> callback flow with valid relative returnTo.
	loginRec := httptest.NewRecorder()
	loginReq := httptest.NewRequest(http.MethodGet, "/auth/login?returnTo=%2Fsandboxes%2Fbox-1%3Ftab%3Dchat", nil)
	bff.HandleLogin(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("GET /auth/login status = %d, want 302", loginRec.Code)
	}
	loc, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse Location header: %v", err)
	}
	q := loc.Query()
	if q.Get("response_type") != "code" || q.Get("client_id") != clientID || q.Get("redirect_uri") != redirectURL || q.Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected authorize query params: %v", q)
	}
	if q.Get("scope") != "openid profile email groups" {
		t.Fatalf("scope = %q, want default scopes", q.Get("scope"))
	}
	state := q.Get("state")
	nonce := q.Get("nonce")
	recordedChallenge = q.Get("code_challenge")
	if state == "" || nonce == "" || recordedChallenge == "" {
		t.Fatalf("missing state, nonce, or code_challenge in authorize URL: %v", q)
	}
	issuedIDTok = testMockJWT(t, map[string]any{
		"sub":   alice.Subject,
		"nonce": nonce,
	})
	verifier.tokens[issuedIDTok] = alice
	stateCookie := findCookie(loginRec.Result().Cookies(), StateCookieName)
	if stateCookie == nil || !stateCookie.HttpOnly || stateCookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unexpected state cookie: %+v", stateCookie)
	}

	// 3. Callback rejects mismatched state.
	badStateRec := httptest.NewRecorder()
	badStateReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-1&state=wrong-state", nil)
	badStateReq.AddCookie(stateCookie)
	bff.HandleCallback(badStateRec, badStateReq)
	if badStateRec.Code != http.StatusBadRequest {
		t.Fatalf("callback with bad state = %d, want 400", badStateRec.Code)
	}
	if cleared := findCookie(badStateRec.Result().Cookies(), StateCookieName); cleared == nil || cleared.MaxAge != -1 {
		t.Fatalf("expected state cookie to be cleared on error, got %+v", cleared)
	}

	// 4. Callback succeeds with matching state + valid PKCE verifier.
	cbRec := httptest.NewRecorder()
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-123&state="+url.QueryEscape(state), nil)
	cbReq.AddCookie(stateCookie)
	bff.HandleCallback(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("GET /auth/callback status = %d, want 302 (body=%s)", cbRec.Code, cbRec.Body.String())
	}
	if cbRec.Header().Get("Location") != "/sandboxes/box-1?tab=chat" {
		t.Fatalf("callback redirect = %q, want /sandboxes/box-1?tab=chat", cbRec.Header().Get("Location"))
	}
	if recordedClientSec != clientSecret || recordedRedirect != redirectURL || recordedCode != "auth-code-123" {
		t.Fatalf("unexpected token exchange params: sec=%q redirect=%q code=%q", recordedClientSec, recordedRedirect, recordedCode)
	}

	sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName)
	csrfCookie := findCookie(cbRec.Result().Cookies(), CSRFCookieName)
	if sessCookie == nil || csrfCookie == nil {
		t.Fatalf("callback did not issue session + csrf cookies: %+v", cbRec.Result().Cookies())
	}

	// 5. GET /auth/me with session cookie returns 200 {authenticated: true, caller}.
	meRec := httptest.NewRecorder()
	meReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	meReq.AddCookie(sessCookie)
	bff.HandleMe(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /auth/me status = %d, want 200 (body=%s)", meRec.Code, meRec.Body.String())
	}
	var meResp struct {
		Authenticated bool   `json:"authenticated"`
		Caller        Caller `json:"caller"`
	}
	if err := json.Unmarshal(meRec.Body.Bytes(), &meResp); err != nil {
		t.Fatalf("unmarshal /auth/me: %v", err)
	}
	if !meResp.Authenticated || meResp.Caller.Subject != alice.Subject {
		t.Fatalf("unexpected /auth/me response: %+v", meResp)
	}

	// 6. GET /auth/me with bearer token returns 200; invalid bearer fails even with session cookie.
	bearerMeRec := httptest.NewRecorder()
	bearerMeReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	bearerMeReq.Header.Set("Authorization", "Bearer direct-bearer-ok")
	bff.HandleMe(bearerMeRec, bearerMeReq)
	if bearerMeRec.Code != http.StatusOK {
		t.Fatalf("GET /auth/me with bearer status = %d, want 200", bearerMeRec.Code)
	}

	badBearerRec := httptest.NewRecorder()
	badBearerReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	badBearerReq.Header.Set("Authorization", "Bearer nope")
	badBearerReq.AddCookie(sessCookie)
	bff.HandleMe(badBearerRec, badBearerReq)
	if badBearerRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /auth/me with invalid bearer + valid cookie = %d, want 401", badBearerRec.Code)
	}

	unauthMeRec := httptest.NewRecorder()
	bff.HandleMe(unauthMeRec, httptest.NewRequest(http.MethodGet, "/auth/me", nil))
	if unauthMeRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /auth/me unauthenticated = %d, want 401", unauthMeRec.Code)
	}

	// 7. POST /auth/logout requires valid CSRF when session exists.
	logoutNoCSRFRec := httptest.NewRecorder()
	logoutNoCSRFReq := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	logoutNoCSRFReq.AddCookie(sessCookie)
	bff.HandleLogout(logoutNoCSRFRec, logoutNoCSRFReq)
	if logoutNoCSRFRec.Code != http.StatusForbidden {
		t.Fatalf("POST /auth/logout without CSRF = %d, want 403", logoutNoCSRFRec.Code)
	}

	logoutOKRec := httptest.NewRecorder()
	logoutOKReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/auth/logout", nil)
	logoutOKReq.Host = "127.0.0.1:8080"
	logoutOKReq.Header.Set("Origin", "http://127.0.0.1:8080")
	logoutOKReq.Header.Set(CSRFHeaderName, csrfCookie.Value)
	logoutOKReq.AddCookie(sessCookie)
	logoutOKReq.AddCookie(csrfCookie)
	bff.HandleLogout(logoutOKRec, logoutOKReq)
	if logoutOKRec.Code != http.StatusOK {
		t.Fatalf("POST /auth/logout with valid CSRF = %d, want 200 (body=%s)", logoutOKRec.Code, logoutOKRec.Body.String())
	}
	if !strings.Contains(logoutOKRec.Body.String(), `"logged_out"`) {
		t.Fatalf("unexpected logout body: %s", logoutOKRec.Body.String())
	}
	if cleared := findCookie(logoutOKRec.Result().Cookies(), SessionCookieName); cleared == nil || cleared.MaxAge != -1 {
		t.Fatalf("expected cleared session cookie on logout, got %+v", cleared)
	}
}

func TestBFFHandler_CallbackFailsClosedOnInvalidIDToken(t *testing.T) {
	var idpSrv *httptest.Server
	const (
		clientID         = "agentfarm-web"
		redirectURL      = "http://127.0.0.1:8080/auth/callback"
		invalidIDToken   = "invalid-id-token"
		validAccessToken = "valid-access-token"
	)

	idpMux := http.NewServeMux()
	idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 idpSrv.URL,
			"authorization_endpoint": idpSrv.URL + "/oauth2/authorize",
			"token_endpoint":         idpSrv.URL + "/oauth2/token",
		})
	})
	idpMux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id_token":     invalidIDToken,
			"access_token": validAccessToken,
			"token_type":   "Bearer",
		})
	})
	idpSrv = httptest.NewServer(idpMux)
	defer idpSrv.Close()

	sm, err := NewSessionManager(testSessionSecret(21), time.Hour, true)
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}

	bff, err := NewBFFHandler(BFFConfig{
		Issuer:            idpSrv.URL,
		ClientID:          clientID,
		RedirectURL:       redirectURL,
		Sessions:          sm,
		Verifier:          &stubTokenVerifier{tokens: map[string]Caller{validAccessToken: alice}},
		IDTokenVerifier:   &stubTokenVerifier{tokens: map[string]Caller{}},
		HTTPClient:        idpSrv.Client(),
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatalf("NewBFFHandler: %v", err)
	}

	loginRec := httptest.NewRecorder()
	bff.HandleLogin(loginRec, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
	if loginRec.Code != http.StatusFound {
		t.Fatalf("GET /auth/login status = %d, want 302", loginRec.Code)
	}
	loc, err := url.Parse(loginRec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse Location header: %v", err)
	}
	stateCookie := findCookie(loginRec.Result().Cookies(), StateCookieName)
	if stateCookie == nil {
		t.Fatalf("missing %s cookie", StateCookieName)
	}

	cbRec := httptest.NewRecorder()
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-123&state="+url.QueryEscape(loc.Query().Get("state")), nil)
	cbReq.AddCookie(stateCookie)
	bff.HandleCallback(cbRec, cbReq)

	if cbRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /auth/callback status = %d, want 401 (body=%s)", cbRec.Code, cbRec.Body.String())
	}
	if sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName); sessCookie != nil {
		t.Fatalf("expected no session cookie on invalid id_token callback")
	}
}

func TestBFFHandler_HandleMeReportsIsAdmin(t *testing.T) {
	var idpSrv *httptest.Server
	idpMux := http.NewServeMux()
	idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 idpSrv.URL,
			"authorization_endpoint": idpSrv.URL + "/oauth2/authorize",
			"token_endpoint":         idpSrv.URL + "/oauth2/token",
		})
	})
	idpSrv = httptest.NewServer(idpMux)
	defer idpSrv.Close()

	sm, err := NewSessionManager(testSessionSecret(29), time.Hour, true)
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	adminCaller := Caller{Subject: "okta|admin", Email: "admin@example.com", Groups: []string{"platform-admins"}}
	userCaller := Caller{Subject: "okta|alice", Email: "alice@example.com", Groups: []string{"developers"}}

	svc := &Service{AdminGroups: []string{"platform-admins"}}
	bff, err := NewBFFHandler(BFFConfig{
		Issuer:            idpSrv.URL,
		ClientID:          "agentfarm-web",
		RedirectURL:       "http://127.0.0.1:8080/auth/callback",
		Sessions:          sm,
		Verifier:          &stubTokenVerifier{tokens: map[string]Caller{"admin-tok": adminCaller, "user-tok": userCaller}},
		HTTPClient:        idpSrv.Client(),
		AllowInsecureHTTP: true,
		IsAdmin:           svc.IsAdmin,
	})
	if err != nil {
		t.Fatalf("NewBFFHandler: %v", err)
	}

	// Bearer admin -> isAdmin: true.
	adminRec := httptest.NewRecorder()
	adminReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	adminReq.Header.Set("Authorization", "Bearer admin-tok")
	bff.HandleMe(adminRec, adminReq)
	if adminRec.Code != http.StatusOK || !strings.Contains(adminRec.Body.String(), `"isAdmin":true`) {
		t.Fatalf("admin GET /auth/me = %d %s, want 200 with isAdmin:true", adminRec.Code, adminRec.Body.String())
	}

	// Bearer non-admin -> isAdmin: false.
	userRec := httptest.NewRecorder()
	userReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	userReq.Header.Set("Authorization", "Bearer user-tok")
	bff.HandleMe(userRec, userReq)
	if userRec.Code != http.StatusOK || !strings.Contains(userRec.Body.String(), `"isAdmin":false`) {
		t.Fatalf("non-admin GET /auth/me = %d %s, want 200 with isAdmin:false", userRec.Code, userRec.Body.String())
	}

	// Session cookie admin -> isAdmin: true.
	cookieRec := httptest.NewRecorder()
	if _, err := sm.IssueSession(cookieRec, adminCaller); err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	sessCookie := findCookie(cookieRec.Result().Cookies(), SessionCookieName)
	meCookieRec := httptest.NewRecorder()
	meCookieReq := httptest.NewRequest(http.MethodGet, "/auth/me", nil)
	meCookieReq.AddCookie(sessCookie)
	bff.HandleMe(meCookieRec, meCookieReq)
	if meCookieRec.Code != http.StatusOK || !strings.Contains(meCookieRec.Body.String(), `"isAdmin":true`) {
		t.Fatalf("cookie admin GET /auth/me = %d %s, want 200 with isAdmin:true", meCookieRec.Code, meCookieRec.Body.String())
	}
}

func TestBFFHandler_AllowInsecureLoopbackRedirect(t *testing.T) {
	var tlsSrv *httptest.Server
	tlsMux := http.NewServeMux()
	tlsMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"issuer":                 tlsSrv.URL,
			"authorization_endpoint": tlsSrv.URL + "/oauth2/authorize",
			"token_endpoint":         tlsSrv.URL + "/oauth2/token",
		})
	})
	tlsSrv = httptest.NewTLSServer(tlsMux)
	defer tlsSrv.Close()

	sm, err := NewSessionManager(testSessionSecret(29), time.Hour, true)
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	verifier := &stubTokenVerifier{tokens: map[string]Caller{"tok": {Subject: "okta|alice"}}}

	t.Run("allows loopback http redirect with https issuer when AllowInsecureLoopbackRedirect is true", func(t *testing.T) {
		bff, err := NewBFFHandler(BFFConfig{
			Issuer:                        tlsSrv.URL,
			ClientID:                      "agentfarm-web",
			RedirectURL:                   "http://127.0.0.1:8080/auth/callback",
			Sessions:                      sm,
			Verifier:                      verifier,
			HTTPClient:                    tlsSrv.Client(),
			AllowInsecureHTTP:             false,
			AllowInsecureLoopbackRedirect: true,
		})
		if err != nil || bff == nil {
			t.Fatalf("NewBFFHandler failed for loopback redirect: bff=%v err=%v", bff, err)
		}
	})

	t.Run("rejects non-loopback http redirect even when AllowInsecureLoopbackRedirect is true", func(t *testing.T) {
		if _, err := NewBFFHandler(BFFConfig{
			Issuer:                        tlsSrv.URL,
			ClientID:                      "agentfarm-web",
			RedirectURL:                   "http://example.com/auth/callback",
			Sessions:                      sm,
			Verifier:                      verifier,
			HTTPClient:                    tlsSrv.Client(),
			AllowInsecureHTTP:             false,
			AllowInsecureLoopbackRedirect: true,
		}); err == nil {
			t.Fatal("expected error for non-loopback http:// redirect URL")
		}
	})

	t.Run("rejects loopback http redirect when both flags are false", func(t *testing.T) {
		if _, err := NewBFFHandler(BFFConfig{
			Issuer:                        tlsSrv.URL,
			ClientID:                      "agentfarm-web",
			RedirectURL:                   "http://127.0.0.1:8080/auth/callback",
			Sessions:                      sm,
			Verifier:                      verifier,
			HTTPClient:                    tlsSrv.Client(),
			AllowInsecureHTTP:             false,
			AllowInsecureLoopbackRedirect: false,
		}); err == nil {
			t.Fatal("expected error for http://127.0.0.1 redirect URL when both insecure flags are false")
		}
	})

	t.Run("keeps https requirement on issuer when only AllowInsecureLoopbackRedirect is true", func(t *testing.T) {
		if _, err := NewBFFHandler(BFFConfig{
			Issuer:                        "http://127.0.0.1:9999",
			ClientID:                      "agentfarm-web",
			RedirectURL:                   "http://127.0.0.1:8080/auth/callback",
			Sessions:                      sm,
			Verifier:                      verifier,
			HTTPClient:                    tlsSrv.Client(),
			AllowInsecureHTTP:             false,
			AllowInsecureLoopbackRedirect: true,
		}); err == nil {
			t.Fatal("expected error for http:// issuer when AllowInsecureHTTP is false")
		}
	})
}

func TestBFFHandler_CallbackRejectsMissingMismatchedOrMalformedNonce(t *testing.T) {
	cases := []struct {
		name     string
		buildTok func(t *testing.T, expectedNonce string) string
	}{
		{
			name: "missing nonce claim",
			buildTok: func(t *testing.T, _ string) string {
				return testMockJWT(t, map[string]any{"sub": "okta|alice"})
			},
		},
		{
			name: "mismatched nonce claim",
			buildTok: func(t *testing.T, expectedNonce string) string {
				return testMockJWT(t, map[string]any{"sub": "okta|alice", "nonce": expectedNonce + "-tampered"})
			},
		},
		{
			name: "non-jwt verified token",
			buildTok: func(_ *testing.T, _ string) string {
				return "opaque-non-jwt-id-token"
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				idpSrv  *httptest.Server
				idToken string
			)
			idpMux := http.NewServeMux()
			idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{
					"issuer":                 idpSrv.URL,
					"authorization_endpoint": idpSrv.URL + "/oauth2/authorize",
					"token_endpoint":         idpSrv.URL + "/oauth2/token",
				})
			})
			idpMux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]string{
					"id_token":   idToken,
					"token_type": "Bearer",
				})
			})
			idpSrv = httptest.NewServer(idpMux)
			defer idpSrv.Close()

			sm, err := NewSessionManager(testSessionSecret(37), time.Hour, true)
			if err != nil {
				t.Fatalf("NewSessionManager: %v", err)
			}
			alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
			verifier := &stubTokenVerifier{tokens: map[string]Caller{}}

			bff, err := NewBFFHandler(BFFConfig{
				Issuer:            idpSrv.URL,
				ClientID:          "agentfarm-web",
				RedirectURL:       "http://127.0.0.1:8080/auth/callback",
				Sessions:          sm,
				Verifier:          verifier,
				IDTokenVerifier:   verifier,
				HTTPClient:        idpSrv.Client(),
				AllowInsecureHTTP: true,
			})
			if err != nil {
				t.Fatalf("NewBFFHandler: %v", err)
			}

			loginRec := httptest.NewRecorder()
			bff.HandleLogin(loginRec, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
			if loginRec.Code != http.StatusFound {
				t.Fatalf("GET /auth/login status = %d, want 302", loginRec.Code)
			}
			loc, err := url.Parse(loginRec.Header().Get("Location"))
			if err != nil {
				t.Fatalf("parse Location: %v", err)
			}
			nonce := loc.Query().Get("nonce")
			if nonce == "" {
				t.Fatal("missing nonce query parameter on /auth/login redirect")
			}
			idToken = tc.buildTok(t, nonce)
			// Even though idTokenVerifier accepts the token, HandleCallback MUST reject it on nonce mismatch/absence.
			verifier.tokens[idToken] = alice

			stateCookie := findCookie(loginRec.Result().Cookies(), StateCookieName)
			if stateCookie == nil {
				t.Fatalf("missing %s cookie", StateCookieName)
			}
			cbRec := httptest.NewRecorder()
			cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=code-1&state="+url.QueryEscape(loc.Query().Get("state")), nil)
			cbReq.AddCookie(stateCookie)
			bff.HandleCallback(cbRec, cbReq)

			if cbRec.Code != http.StatusUnauthorized {
				t.Fatalf("GET /auth/callback (%s) status = %d, want 401 (body=%s)", tc.name, cbRec.Code, cbRec.Body.String())
			}
			if sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName); sessCookie != nil {
				t.Fatalf("expected no session cookie on nonce rejection, got %+v", sessCookie)
			}
		})
	}

	t.Run("access_token-only response fails closed when nonce is required", func(t *testing.T) {
		var idpSrv *httptest.Server
		const validAccessToken = "valid-access-token-no-id-token"

		idpMux := http.NewServeMux()
		idpMux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"issuer":                 idpSrv.URL,
				"authorization_endpoint": idpSrv.URL + "/oauth2/authorize",
				"token_endpoint":         idpSrv.URL + "/oauth2/token",
			})
		})
		idpMux.HandleFunc("POST /oauth2/token", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"access_token": validAccessToken,
				"token_type":   "Bearer",
			})
		})
		idpSrv = httptest.NewServer(idpMux)
		defer idpSrv.Close()

		sm, err := NewSessionManager(testSessionSecret(41), time.Hour, true)
		if err != nil {
			t.Fatalf("NewSessionManager: %v", err)
		}
		alice := Caller{Subject: "okta|alice", Email: "alice@example.com"}
		verifier := &stubTokenVerifier{tokens: map[string]Caller{validAccessToken: alice}}

		bff, err := NewBFFHandler(BFFConfig{
			Issuer:            idpSrv.URL,
			ClientID:          "agentfarm-web",
			RedirectURL:       "http://127.0.0.1:8080/auth/callback",
			Sessions:          sm,
			Verifier:          verifier,
			IDTokenVerifier:   verifier,
			HTTPClient:        idpSrv.Client(),
			AllowInsecureHTTP: true,
		})
		if err != nil {
			t.Fatalf("NewBFFHandler: %v", err)
		}

		loginRec := httptest.NewRecorder()
		bff.HandleLogin(loginRec, httptest.NewRequest(http.MethodGet, "/auth/login", nil))
		if loginRec.Code != http.StatusFound {
			t.Fatalf("GET /auth/login status = %d, want 302", loginRec.Code)
		}
		loc, err := url.Parse(loginRec.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse Location: %v", err)
		}
		stateCookie := findCookie(loginRec.Result().Cookies(), StateCookieName)
		if stateCookie == nil {
			t.Fatalf("missing %s cookie", StateCookieName)
		}

		cbRec := httptest.NewRecorder()
		cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=code-1&state="+url.QueryEscape(loc.Query().Get("state")), nil)
		cbReq.AddCookie(stateCookie)
		bff.HandleCallback(cbRec, cbReq)

		if cbRec.Code != http.StatusUnauthorized {
			t.Fatalf("GET /auth/callback (access_token only) status = %d, want 401 (body=%s)", cbRec.Code, cbRec.Body.String())
		}
		if sessCookie := findCookie(cbRec.Result().Cookies(), SessionCookieName); sessCookie != nil {
			t.Fatalf("expected no session cookie on access_token-only callback, got %+v", sessCookie)
		}
	})
}
