package api

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"strings"
)

// CookieName is the HttpOnly cookie storing the UI session token.
const CookieName = "gullveig_token"

// RequireToken wraps next with token auth. When token is empty the middleware
// is a no-op. Health and static assets are always allowed.
//
// Credentials are accepted via Authorization: Bearer <token> (API) or the
// HttpOnly gullveig_token cookie (browser UI/WS). A token supplied in the query
// string on a normal GET (the initial browser visit) is exchanged for the
// cookie and the request is redirected to the same URL without ?token=, so it
// does not stay in browser history/logs. Query tokens remain accepted for
// WebSocket upgrades that cannot set headers/cookies reliably.
func RequireToken(next http.Handler, token string) http.Handler {
	if token == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" || strings.HasPrefix(r.URL.Path, "/assets/") {
			next.ServeHTTP(w, r)
			return
		}

		got := ""
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			got = strings.TrimPrefix(h, "Bearer ")
		}
		if got == "" {
			if c, err := r.Cookie(CookieName); err == nil {
				got = c.Value
			}
		}
		if got != "" {
			if !tokenEqual(got, token) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if !sameOrigin(r) {
				http.Error(w, "cross-origin request denied", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		// No header/cookie: allow query token only for initial GET/HEAD page
		// load (exchange for cookie) or for a WebSocket upgrade.
		if q := r.URL.Query().Get("token"); q != "" && tokenEqual(q, token) {
			if r.URL.Path == "/ws" && isWebSocketUpgrade(r) {
				next.ServeHTTP(w, r)
				return
			}
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				setSessionCookie(w, r, token)
				if r.URL.Path == "/ws" {
					// Non-upgrade /ws probe with query token: allow directly.
					next.ServeHTTP(w, r)
					return
				}
				u := stripTokenQuery(r)
				w.Header().Set("Location", u)
				w.WriteHeader(http.StatusFound)
				return
			}
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

func tokenEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name: CookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: secure,
	})
}

func stripTokenQuery(r *http.Request) string {
	u := *r.URL
	q := u.Query()
	q.Del("token")
	u.RawQuery = q.Encode()
	if u.Path == "" {
		u.Path = "/"
	}
	return u.RequestURI()
}

func isWebSocketUpgrade(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Upgrade")), "websocket")
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser clients / same-origin navigations without Origin
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return u.Host == r.Host
}
