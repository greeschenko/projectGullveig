package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRequireToken(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := RequireToken(inner, "secret")

	// no token -> 401
	req := httptest.NewRequest(http.MethodGet, "/bots", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: code = %d, want 401", rec.Code)
	}

	// header token -> 200
	req = httptest.NewRequest(http.MethodGet, "/bots", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("header token: code = %d, want 200", rec.Code)
	}

	// cookie token -> 200
	req = httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: "secret"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie token: code = %d, want 200", rec.Code)
	}

	// query token on page GET -> 302 + cookie, no token left in Location
	req = httptest.NewRequest(http.MethodGet, "/markets?x=1&token=secret", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("query token redirect: code = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); strings.Contains(loc, "token=") || !strings.Contains(loc, "x=1") {
		t.Fatalf("Location = %q", loc)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != CookieName || cookies[0].Value != "secret" || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie not set safely: %+v", cookies)
	}

	// query token on non-GET must be rejected (browser UI uses cookie)
	req = httptest.NewRequest(http.MethodPost, "/ui/bots?token=secret", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST query token: code = %d, want 401", rec.Code)
	}

	// WebSocket upgrade with query token is allowed
	req = httptest.NewRequest(http.MethodGet, "/ws?token=secret", nil)
	req.Header.Set("Upgrade", "websocket")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ws query token: code = %d, want 200", rec.Code)
	}

	// CSRF: cookie-auth POST from another origin -> 403
	req = httptest.NewRequest(http.MethodPost, "/ui/bots", nil)
	req.Host = "127.0.0.1:18090"
	req.AddCookie(&http.Cookie{Name: CookieName, Value: "secret"})
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin POST: code = %d, want 403", rec.Code)
	}
	// same-origin cookie POST -> 200
	req = httptest.NewRequest(http.MethodPost, "/ui/bots", nil)
	req.Host = "127.0.0.1:18090"
	req.AddCookie(&http.Cookie{Name: CookieName, Value: "secret"})
	req.Header.Set("Origin", "http://127.0.0.1:18090")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("same-origin POST: code = %d, want 200", rec.Code)
	}

	// health exempt
	req = httptest.NewRequest(http.MethodGet, "/health", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health: code = %d", rec.Code)
	}
}

func TestRequireTokenDisabled(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	h := RequireToken(inner, "")
	req := httptest.NewRequest(http.MethodGet, "/bots", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("disabled token: code = %d", rec.Code)
	}
}
