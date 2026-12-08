package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const SessionCookieName = "supersss_session"

// SessionPayload represents an authenticated admin session token.
type SessionPayload struct {
	User string `json:"u"`
	Exp  int64  `json:"exp"`
}

// StreamTicket represents a short-lived signed URL ticket for external media players (VLC/MPV).
type StreamTicket struct {
	Mount string `json:"m"`
	Path  string `json:"p"`
	Exp   int64  `json:"exp"`
}

// SessionManager handles signed cookies, signed stream URLs, and login rate limiting.
type SessionManager struct {
	secret       []byte
	username     string
	passwordHash string
	sessionTTL   time.Duration
	secureCookie string

	rlMu     sync.Mutex
	attempts map[string][]time.Time
}

// NewSessionManager initializes the HMAC signing key (persisted in dataDir/secret.key) and credentials.
func NewSessionManager(dataDir, username, plainPass, passHash string, sessionTTL time.Duration, secureCookie string) (*SessionManager, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	secret, err := loadOrCreateSecret(filepath.Join(dataDir, "secret.key"))
	if err != nil {
		return nil, err
	}
	if passHash == "" {
		passHash, err = HashPassword(plainPass)
		if err != nil {
			return nil, err
		}
	}
	if sessionTTL <= 0 {
		sessionTTL = 7 * 24 * time.Hour
	}
	return &SessionManager{
		secret:       secret,
		username:     username,
		passwordHash: passHash,
		sessionTTL:   sessionTTL,
		secureCookie: secureCookie,
		attempts:     make(map[string][]time.Time),
	}, nil
}

func loadOrCreateSecret(path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil && len(data) >= 32 {
		return data[:32], nil
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("generate secret: %w", err)
	}
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		return nil, fmt.Errorf("write secret: %w", err)
	}
	return buf, nil
}

// Username returns the configured admin username.
func (m *SessionManager) Username() string {
	return m.username
}

// Authenticate verifies username & password.
func (m *SessionManager) Authenticate(username, password string) bool {
	if username != m.username {
		// Burn PBKDF2 time to minimize user-enumeration timing delta.
		_ = VerifyPassword(password, m.passwordHash)
		return false
	}
	return VerifyPassword(password, m.passwordHash)
}

// CheckRateLimit returns true if the client IP is allowed to attempt login (max 10 failures / 5 min).
func (m *SessionManager) CheckRateLimit(r *http.Request) (allowed bool, retryAfter time.Duration) {
	ip := clientIP(r)
	now := time.Now()
	window := 5 * time.Minute

	m.rlMu.Lock()
	defer m.rlMu.Unlock()

	list := m.attempts[ip]
	filtered := list[:0]
	for _, ts := range list {
		if now.Sub(ts) < window {
			filtered = append(filtered, ts)
		}
	}
	if len(filtered) == 0 {
		delete(m.attempts, ip)
		return true, 0
	}
	m.attempts[ip] = filtered
	if len(filtered) >= 10 {
		return false, window - now.Sub(filtered[0])
	}
	return true, 0
}

// RecordFailedLogin records a failed login attempt for the client IP.
func (m *SessionManager) RecordFailedLogin(r *http.Request) {
	ip := clientIP(r)
	m.rlMu.Lock()
	m.attempts[ip] = append(m.attempts[ip], time.Now())
	m.rlMu.Unlock()
}

// ClearLoginAttempts clears failure history for an IP upon successful login.
func (m *SessionManager) ClearLoginAttempts(r *http.Request) {
	ip := clientIP(r)
	m.rlMu.Lock()
	delete(m.attempts, ip)
	m.rlMu.Unlock()
}

// IssueSession creates an HMAC-signed session token.
func (m *SessionManager) IssueSession(username string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = m.sessionTTL
	}
	exp := time.Now().Add(ttl)
	tok, err := m.signPayload(SessionPayload{User: username, Exp: exp.Unix()})
	return tok, exp, err
}

// VerifySession validates a signed session token.
func (m *SessionManager) VerifySession(token string) (*SessionPayload, error) {
	var p SessionPayload
	if err := m.verifyPayload(token, &p); err != nil {
		return nil, err
	}
	if time.Now().Unix() > p.Exp {
		return nil, errors.New("session expired")
	}
	if p.User == "" {
		return nil, errors.New("invalid session user")
	}
	return &p, nil
}

// IssueStreamTicket creates a short-lived signed ticket for external media players (VLC/MPV).
func (m *SessionManager) IssueStreamTicket(mount, relPath string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = 6 * time.Hour
	}
	exp := time.Now().Add(ttl)
	tok, err := m.signPayload(StreamTicket{Mount: mount, Path: relPath, Exp: exp.Unix()})
	return tok, exp, err
}

// VerifyStreamTicket validates a signed stream ticket.
func (m *SessionManager) VerifyStreamTicket(ticket string) (*StreamTicket, error) {
	var t StreamTicket
	if err := m.verifyPayload(ticket, &t); err != nil {
		return nil, err
	}
	if time.Now().Unix() > t.Exp {
		return nil, errors.New("stream ticket expired")
	}
	if t.Mount == "" || t.Path == "" {
		return nil, errors.New("invalid stream ticket")
	}
	return &t, nil
}

// SignScopedCookie signs arbitrary JSON payload (used for share/dropbox passcode unlock cookies).
func (m *SessionManager) SignScopedCookie(v any) (string, error) {
	return m.signPayload(v)
}

// VerifyScopedCookie verifies and decodes an HMAC-signed cookie value.
func (m *SessionManager) VerifyScopedCookie(token string, out any) error {
	return m.verifyPayload(token, out)
}

// SetSessionCookie writes the HttpOnly session cookie onto the HTTP response.
func (m *SessionManager) SetSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.isSecureRequest(r),
	})
}

// ClearSessionCookie deletes the session cookie.
func (m *SessionManager) ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   m.isSecureRequest(r),
	})
}

func (m *SessionManager) isSecureRequest(r *http.Request) bool {
	switch strings.ToLower(m.secureCookie) {
	case "true":
		return true
	case "false":
		return false
	default:
		if r.TLS != nil {
			return true
		}
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
}

func (m *SessionManager) signPayload(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig, nil
}

func (m *SessionManager) verifyPayload(token string, out any) error {
	dot := strings.IndexByte(token, '.')
	if dot <= 0 || dot == len(token)-1 {
		return errors.New("malformed token")
	}
	enc := token[:dot]
	sigBytes, err := base64.RawURLEncoding.DecodeString(token[dot+1:])
	if err != nil {
		return errors.New("invalid signature encoding")
	}
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(enc))
	expected := mac.Sum(nil)
	if !hmac.Equal(sigBytes, expected) {
		return errors.New("invalid signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return errors.New("invalid payload encoding")
	}
	return json.Unmarshal(raw, out)
}

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if idx := strings.IndexByte(xff, ','); idx > 0 {
			return strings.TrimSpace(xff[:idx])
		}
		return xff
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	return r.RemoteAddr
}
