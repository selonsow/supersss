package auth

import (
	"context"
	"net/http"
	"strings"
)

type ctxKey int

const (
	ctxAuthKind ctxKey = iota
	ctxAuthScope
	ctxAuthUser
)

// AuthKind indicates whether a request authenticated via session cookie or API key.
type AuthKind string

const (
	AuthCookie AuthKind = "cookie"
	AuthAPIKey AuthKind = "apikey"
)

// RequireAuth enforces authentication via either admin session cookie or Bearer API Key.
// If allowDownloadScope is true, API keys with scope "downloads:write" are accepted;
// otherwise "full" scope or an admin session cookie is required.
func RequireAuth(sessions *SessionManager, keys *APIKeyStore, allowDownloadScope bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Check Bearer / X-API-Key header first (for extensions & external clients; no CSRF needed)
		if rawKey := extractAPIKey(r); rawKey != "" && keys != nil {
			scope, ok := keys.Validate(rawKey)
			if !ok {
				http.Error(w, `{"error":"invalid api key"}`, http.StatusUnauthorized)
				return
			}
			if !allowDownloadScope && scope != ScopeFull {
				http.Error(w, `{"error":"insufficient api key scope"}`, http.StatusForbidden)
				return
			}
			ctx := context.WithValue(r.Context(), ctxAuthKind, AuthAPIKey)
			ctx = context.WithValue(ctx, ctxAuthScope, scope)
			ctx = context.WithValue(ctx, ctxAuthUser, "apikey")
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		// 2. Check HttpOnly admin session cookie
		cookie, err := r.Cookie(SessionCookieName)
		if err != nil || cookie.Value == "" {
			http.Error(w, `{"error":"authentication required"}`, http.StatusUnauthorized)
			return
		}
		payload, err := sessions.VerifySession(cookie.Value)
		if err != nil {
			http.Error(w, `{"error":"invalid or expired session"}`, http.StatusUnauthorized)
			return
		}

		// 3. CSRF protection on mutating requests when authenticated by cookie
		if isMutatingMethod(r.Method) && !checkCSRF(r) {
			http.Error(w, `{"error":"csrf validation failed"}`, http.StatusForbidden)
			return
		}

		ctx := context.WithValue(r.Context(), ctxAuthKind, AuthCookie)
		ctx = context.WithValue(ctx, ctxAuthScope, ScopeFull)
		ctx = context.WithValue(ctx, ctxAuthUser, payload.User)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// SecurityAndCORS wraps the entire HTTP mux with baseline security headers and configurable CORS.
func SecurityAndCORS(allowedOrigins []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")

		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if origin != "" && OriginAllowed(origin, allowedOrigins) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-API-Key, X-Requested-With")
			w.Header().Set("Access-Control-Max-Age", "600")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

// OriginAllowed matches origin against a list of exact strings or wildcard patterns (e.g. "chrome-extension://*").
func OriginAllowed(origin string, patterns []string) bool {
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if p == "*" || strings.EqualFold(p, origin) {
			return true
		}
		if strings.HasSuffix(p, "*") {
			prefix := strings.TrimSuffix(p, "*")
			if strings.HasPrefix(strings.ToLower(origin), strings.ToLower(prefix)) {
				return true
			}
		}
	}
	return false
}

func extractAPIKey(r *http.Request) string {
	if authz := strings.TrimSpace(r.Header.Get("Authorization")); authz != "" {
		if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
			return strings.TrimSpace(authz[7:])
		}
	}
	if k := strings.TrimSpace(r.Header.Get("X-API-Key")); k != "" {
		return k
	}
	// Support ?api_key= only for EventSource (SSE) where custom headers aren't supported in browser EventSource API
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/events") {
		if q := strings.TrimSpace(r.URL.Query().Get("api_key")); q != "" {
			return q
		}
	}
	return ""
}

func isMutatingMethod(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		return true
	default:
		return false
	}
}

func checkCSRF(r *http.Request) bool {
	if r.Header.Get("X-Requested-With") != "" {
		return true
	}
	sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")))
	return sfs == "same-origin" || sfs == "none"
}

// UserFromContext returns the authenticated username/principal.
func UserFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(ctxAuthUser).(string); ok {
		return v
	}
	return ""
}
