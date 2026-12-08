package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPasswordHashAndVerify(t *testing.T) {
	hash, err := HashPassword("SuperSecret!2026")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "pbkdf2_sha256$") {
		t.Fatalf("unexpected hash format: %s", hash)
	}
	if !VerifyPassword("SuperSecret!2026", hash) {
		t.Fatalf("expected valid password to verify")
	}
	if VerifyPassword("wrong-pass", hash) {
		t.Fatalf("expected wrong password to fail")
	}
}

func TestSessionAndStreamTicketAndRateLimit(t *testing.T) {
	dir := t.TempDir()
	sm, err := NewSessionManager(dir, "admin", "pass123", "", time.Hour, "false")
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}
	if !sm.Authenticate("admin", "pass123") {
		t.Fatalf("expected Authenticate success")
	}
	if sm.Authenticate("admin", "bad") || sm.Authenticate("other", "pass123") {
		t.Fatalf("expected invalid credentials to fail")
	}

	tok, _, err := sm.IssueSession("admin", time.Hour)
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	p, err := sm.VerifySession(tok)
	if err != nil || p.User != "admin" {
		t.Fatalf("VerifySession failed: p=%+v err=%v", p, err)
	}
	// Tamper signature
	if _, err := sm.VerifySession(tok + "x"); err == nil {
		t.Fatalf("expected tampered session token to fail")
	}

	// Stream ticket for VLC
	ticket, _, err := sm.IssueStreamTicket("gdrive", "/Movies/demo.mp4", time.Hour)
	if err != nil {
		t.Fatalf("IssueStreamTicket: %v", err)
	}
	st, err := sm.VerifyStreamTicket(ticket)
	if err != nil || st.Mount != "gdrive" || st.Path != "/Movies/demo.mp4" {
		t.Fatalf("VerifyStreamTicket mismatch: st=%+v err=%v", st, err)
	}
	if _, err := sm.VerifyStreamTicket("tampered." + ticket); err == nil {
		t.Fatalf("expected invalid stream ticket to fail")
	}

	// Rate limiter allows 10 failures then blocks
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", nil)
	req.RemoteAddr = "203.0.113.10:54321"
	for i := 0; i < 10; i++ {
		if ok, _ := sm.CheckRateLimit(req); !ok {
			t.Fatalf("unexpected rate limit at attempt %d", i)
		}
		sm.RecordFailedLogin(req)
	}
	if ok, _ := sm.CheckRateLimit(req); ok {
		t.Fatalf("expected rate limit after 10 failures")
	}
	sm.ClearLoginAttempts(req)
	if ok, _ := sm.CheckRateLimit(req); !ok {
		t.Fatalf("expected rate limit cleared")
	}
}

func TestAPIKeyStoreAndMiddleware(t *testing.T) {
	dir := t.TempDir()
	store, err := NewAPIKeyStore(dir, "")
	if err != nil {
		t.Fatalf("NewAPIKeyStore: %v", err)
	}
	rec, rawKey, err := store.Create("Grabber", ScopeDownloadsWrite)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !strings.HasPrefix(rawKey, "sss_live_") {
		t.Fatalf("unexpected api key prefix: %s", rawKey)
	}
	scope, ok := store.Validate(rawKey)
	if !ok || scope != ScopeDownloadsWrite {
		t.Fatalf("Validate failed: scope=%s ok=%v", scope, ok)
	}

	// Reload persistence check
	store2, err := NewAPIKeyStore(dir, "")
	if err != nil {
		t.Fatalf("reload NewAPIKeyStore: %v", err)
	}
	if scope2, ok2 := store2.Validate(rawKey); !ok2 || scope2 != ScopeDownloadsWrite {
		t.Fatalf("persisted key validation failed")
	}

	sm, err := NewSessionManager(dir, "admin", "pass123", "", time.Hour, "false")
	if err != nil {
		t.Fatalf("NewSessionManager: %v", err)
	}

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// downloads:write key allowed on requireDL, forbidden on requireFull
	dlHandler := RequireAuth(sm, store2, true, okHandler)
	fullHandler := RequireAuth(sm, store2, false, okHandler)

	r1 := httptest.NewRequest(http.MethodPost, "/api/downloads", nil)
	r1.Header.Set("Authorization", "Bearer "+rawKey)
	w1 := httptest.NewRecorder()
	dlHandler.ServeHTTP(w1, r1)
	if w1.Code != http.StatusOK {
		t.Fatalf("expected 200 on download scope, got %d", w1.Code)
	}

	r2 := httptest.NewRequest(http.MethodPost, "/api/files/delete", nil)
	r2.Header.Set("Authorization", "Bearer "+rawKey)
	w2 := httptest.NewRecorder()
	fullHandler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on full scope with downloads:write key, got %d", w2.Code)
	}

	// Cookie auth requires CSRF header on POST
	tok, _, _ := sm.IssueSession("admin", time.Hour)
	r3 := httptest.NewRequest(http.MethodPost, "/api/folders", nil)
	r3.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tok})
	w3 := httptest.NewRecorder()
	fullHandler.ServeHTTP(w3, r3)
	if w3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 CSRF without header, got %d", w3.Code)
	}

	r4 := httptest.NewRequest(http.MethodPost, "/api/folders", nil)
	r4.AddCookie(&http.Cookie{Name: SessionCookieName, Value: tok})
	r4.Header.Set("X-Requested-With", "SuperSSS")
	w4 := httptest.NewRecorder()
	fullHandler.ServeHTTP(w4, r4)
	if w4.Code != http.StatusOK {
		t.Fatalf("expected 200 with CSRF header, got %d", w4.Code)
	}

	// CORS wildcard for browser extension
	corsHandler := SecurityAndCORS([]string{"chrome-extension://*", "moz-extension://*"}, okHandler)
	rc := httptest.NewRequest(http.MethodOptions, "/api/downloads", nil)
	rc.Header.Set("Origin", "chrome-extension://abcdefghijklmnop")
	wc := httptest.NewRecorder()
	corsHandler.ServeHTTP(wc, rc)
	if wc.Code != http.StatusNoContent || wc.Header().Get("Access-Control-Allow-Origin") != "chrome-extension://abcdefghijklmnop" {
		t.Fatalf("CORS failed: code=%d hdr=%q", wc.Code, wc.Header().Get("Access-Control-Allow-Origin"))
	}

	// Revoke key
	if err := store2.Revoke(rec.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, ok := store2.Validate(rawKey); ok {
		t.Fatalf("revoked key should not validate")
	}
}
