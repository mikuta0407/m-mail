package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/csrf"

	"github.com/mikuta0407/m-mail/internal/api/handler"
	apimiddleware "github.com/mikuta0407/m-mail/internal/api/middleware"
	"github.com/mikuta0407/m-mail/internal/auth"
)

// csrfChain wires the CSRF middleware the way NewRouter does (plain HTTP).
func csrfChain(deps RouterDeps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/csrf-token", handler.CSRFToken)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := csrfProtect(deps)(mux)
	h = apimiddleware.DedupeCookie(csrfCookieName, deps.Secure)(h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), csrf.PlaintextHTTPContextKey, true)))
	})
}

func testDeps() RouterDeps {
	return RouterDeps{CSRFKey: []byte(strings.Repeat("k", 32))}
}

func csrfCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == csrfCookieName && c.MaxAge >= 0 {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", csrfCookieName, rec.Header().Values("Set-Cookie"))
	return nil
}

func TestCSRFCookieRootPath(t *testing.T) {
	h := csrfChain(testDeps())
	// A deep GET (e.g. the message list) must still issue a site-wide cookie.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/mailboxes/3/messages", nil))
	c := csrfCookie(t, rec)
	if c.Path != "/" {
		t.Errorf("cookie Path = %q, want /", c.Path)
	}
	if c.MaxAge != auth.SessionMaxAge {
		t.Errorf("cookie MaxAge = %d, want %d", c.MaxAge, auth.SessionMaxAge)
	}
}

func decodeErr(t *testing.T, rec *httptest.ResponseRecorder) (int, string) {
	t.Helper()
	var body struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("non-JSON body %q: %v", rec.Body.String(), err)
	}
	if body.Error == "" {
		t.Errorf("empty error message")
	}
	return rec.Code, body.Code
}

func TestCSRFFailuresAreJSON(t *testing.T) {
	h := csrfChain(testDeps())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://mail.example.com/api/login", nil)
	h.ServeHTTP(rec, req)
	if status, code := decodeErr(t, rec); status != http.StatusForbidden || code != "CSRF_INVALID" {
		t.Errorf("missing token: %d %s", status, code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/login", nil)
	req.Header.Set("Origin", "https://mail.example.com")
	h.ServeHTTP(rec, req)
	if status, code := decodeErr(t, rec); status != http.StatusForbidden || code != "CSRF_ORIGIN_INVALID" {
		t.Errorf("bad origin: %d %s", status, code)
	}
}

// A proxy that rewrites Host to the backend address must not break
// mutations when the public host is listed in TRUSTED_ORIGINS.
func TestCSRFTrustedOrigins(t *testing.T) {
	deps := testDeps()
	deps.TrustedOrigins = []string{"mail.example.com"}
	h := csrfChain(deps)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/csrf-token", nil))
	cookie := csrfCookie(t, rec)
	var tok struct {
		Token string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil {
		t.Fatal(err)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/login", nil)
	req.Header.Set("Origin", "https://mail.example.com")
	req.Header.Set("X-CSRF-Token", tok.Token)
	req.AddCookie(cookie)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Errorf("trusted origin: status %d, body %s", rec.Code, rec.Body)
	}
}

// Stale path-scoped cookies from older builds are sent before the Path=/
// one; they must not make the current token fail.
func TestCSRFStalePathCookie(t *testing.T) {
	h := csrfChain(testDeps())

	issue := func(target string) *http.Cookie {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return csrfCookie(t, rec)
	}
	stale := issue("/api/mailboxes/3/messages") // a validly signed, different token
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/csrf-token", nil))
	current := csrfCookie(t, rec)
	var tok struct {
		Token string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tok); err != nil {
		t.Fatal(err)
	}

	rec = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/mailboxes/3/messages/9/move", nil)
	req.Header.Set("X-CSRF-Token", tok.Token)
	req.AddCookie(stale)
	req.AddCookie(current)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body)
	}
	expired := map[string]bool{}
	for _, c := range rec.Result().Cookies() {
		if c.Name == csrfCookieName && c.MaxAge < 0 {
			expired[c.Path] = true
		}
	}
	if !expired["/api/mailboxes/3"] || !expired["/api"] {
		t.Errorf("stale cookie paths not expired: %v", rec.Header().Values("Set-Cookie"))
	}
}
