package server

import (
	"fmt"
	"net/http"
	"time"

	"supersss/internal/auth"
)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if allowed, retryAfter := s.sessions.CheckRateLimit(r); !allowed {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retryAfter.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
		return
	}

	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Remember bool   `json:"remember"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !s.sessions.Authenticate(req.Username, req.Password) {
		s.sessions.RecordFailedLogin(r)
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}

	s.sessions.ClearLoginAttempts(r)
	ttl := 24 * time.Hour
	if req.Remember {
		ttl = s.cfg.SessionTTL
	}
	tok, exp, err := s.sessions.IssueSession(req.Username, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create session")
		return
	}
	s.sessions.SetSessionCookie(w, r, tok, exp)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"username":      req.Username,
		"expiresAt":     exp.UTC(),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.sessions.ClearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	mounts := s.fs.StorageAll(false)
	primaryMount := ""
	if len(mounts) > 0 {
		primaryMount = mounts[0].Path
	}

	cookie, err := r.Cookie(auth.SessionCookieName)
	if err != nil || cookie.Value == "" {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
			"primaryMount":  primaryMount,
		})
		return
	}
	payload, err := s.sessions.VerifySession(cookie.Value)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": false,
			"primaryMount":  primaryMount,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"username":      payload.User,
		"chunkSize":     s.cfg.ChunkSizeBytes,
		"primaryMount":  primaryMount,
	})
}

func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"keys":    s.apiKeys.List(),
		"baseUrl": s.publicBaseURL(r),
	})
}

func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rec, rawKey, err := s.apiKeys.Create(req.Name, req.Scope)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"record": rec,
		"key":    rawKey,
	})
}

func (s *Server) handleRevokeAPIKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.apiKeys.Revoke(id); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
