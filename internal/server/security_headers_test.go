package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/maltzsama/baleia/internal/config"
)

// headersMux is a router shaped like the server's: the middleware first, then
// the API, and the static handler for everything else.
func headersMux(t *testing.T, frameAncestors []string) http.Handler {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"app.html": "<app-shell>", "robots.txt": "User-agent: *"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	static := staticHandler(&fakeStaticUsers{configured: true}, dir)
	mux := chi.NewRouter()
	mux.Use(securityHeaders(frameAncestors))
	mux.Get("/api/v1/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	mux.Handle("/*", static)
	return mux
}

const wantResourcePolicy = "img-src 'self' data: blob:; media-src 'self' blob:; object-src 'none'; base-uri 'self'; form-action 'self'"

func TestSecurityHeadersDefault(t *testing.T) {
	t.Parallel()
	mux := headersMux(t, nil)
	for _, target := range []string{"/", "/api/v1/ping", "/robots.txt", "/api/v1/missing", "/no/such/file.js"} {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
			for header, want := range map[string]string{
				"X-Content-Type-Options":  "nosniff",
				"Referrer-Policy":         "strict-origin-when-cross-origin",
				"X-Frame-Options":         "DENY",
				"Content-Security-Policy": "frame-ancestors 'none'; " + wantResourcePolicy,
			} {
				if got := rec.Header().Get(header); got != want {
					t.Errorf("GET %s: %s = %q, want %q (status %d)", target, header, got, want, rec.Code)
				}
			}
		})
	}
}

func TestSecurityHeadersFrameAncestors(t *testing.T) {
	t.Parallel()
	sources, err := config.NormalizeFrameAncestors([]string{"self", "https://portal.example.com", "https://*.corp.example:8443"})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	headersMux(t, sources).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	if got, want := rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'self' https://portal.example.com https://*.corp.example:8443; "+wantResourcePolicy; got != want {
		t.Errorf("Content-Security-Policy = %q, want %q", got, want)
	}
	if got := rec.Header().Get("X-Frame-Options"); got != "" {
		t.Errorf("X-Frame-Options = %q, want none with an allow-list", got)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("nosniff must stay with an allow-list")
	}
}
