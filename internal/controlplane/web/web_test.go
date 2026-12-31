package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandler_ServesIndexWithStrictCSP(t *testing.T) {
	h := Handler()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Security-Policy"); got != StrictCSP {
		t.Fatalf("CSP = %q, want %q", got, StrictCSP)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q, want nosniff", got)
	}
	if !strings.Contains(rec.Body.String(), "<div id=\"root\"></div>") {
		t.Fatalf("expected SPA index.html body, got %q", rec.Body.String())
	}
}

func TestHandler_SPAFallbackAnd404Guards(t *testing.T) {
	h := Handler()

	// Client-side SPA route falls back to index.html.
	req := httptest.NewRequest(http.MethodGet, "/sandboxes/payments-api", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Agent Farm") {
		t.Fatalf("SPA fallback failed: status=%d", rec.Code)
	}

	// Unknown API, auth, metrics, well-known, and missing asset paths must return 404, not index.html.
	for _, path := range []string{
		"/v1/unknown",
		"//v1/unknown",
		"/foo/../v1/unknown",
		"/auth/unknown",
		"/foo/../auth/login",
		"/metrics",
		"/foo/../metrics",
		"/.well-known/",
		"/.well-known/openid-configuration",
		"/foo/../.well-known/openid-configuration",
		"/assets/missing.js",
	} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET %s status = %d, want 404", path, rec.Code)
		}
	}
}
