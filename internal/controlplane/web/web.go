package web

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed all:dist
var distFS embed.FS

// StrictCSP is the self-hosted Content-Security-Policy applied to every Web UI response.
const StrictCSP = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// Handler serves the embedded React + Vite SPA from dist/ with strict 'self' CSP headers.
// Unknown /v1/* API paths and missing /assets/* files return 404 rather than index.html.
func Handler() http.Handler {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic("controlplane/web: embedded dist subtree missing: " + err.Error())
	}
	fileServer := http.FileServer(http.FS(sub))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		cleaned := path.Clean("/" + r.URL.Path)

		// Never mask unknown API, auth, metrics, or well-known routes with the SPA shell.
		if strings.HasPrefix(cleaned, "/v1/") || cleaned == "/v1" ||
			strings.HasPrefix(cleaned, "/auth/") || cleaned == "/auth" ||
			strings.HasPrefix(cleaned, "/metrics/") || cleaned == "/metrics" ||
			strings.HasPrefix(cleaned, "/.well-known/") || cleaned == "/.well-known" {
			http.NotFound(w, r)
			return
		}

		setSecurityHeaders(w)

		cleanPath := strings.TrimPrefix(cleaned, "/")
		if cleanPath == "" || cleanPath == "." {
			serveIndex(w, sub)
			return
		}

		if info, err := fs.Stat(sub, cleanPath); err == nil && !info.IsDir() {
			if strings.HasPrefix(cleanPath, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fileServer.ServeHTTP(w, r)
			return
		}

		// Missing static asset should return 404, not HTML.
		if strings.HasPrefix(cleanPath, "assets/") {
			http.NotFound(w, r)
			return
		}

		serveIndex(w, sub)
	})
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", StrictCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

func serveIndex(w http.ResponseWriter, sub fs.FS) {
	data, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		http.Error(w, "web ui index missing", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
