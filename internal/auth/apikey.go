package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	ScopeDownloadsWrite = "downloads:write"
	ScopeFull           = "full"
)

// APIKeyRecord stores metadata and the SHA-256 hash of a generated API key.
type APIKeyRecord struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	Scope     string    `json:"scope"`
	Hash      string    `json:"hash,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	LastUsed  time.Time `json:"lastUsed,omitempty"`
}

// APIKeyStore manages persistent external client API keys (for Browser Grabber, Aria2 RPC, curl, etc.).
type APIKeyStore struct {
	mu        sync.RWMutex
	filePath  string
	staticKey string
	keys      []APIKeyRecord
}

// NewAPIKeyStore loads or initializes apikeys.json inside dataDir.
func NewAPIKeyStore(dataDir, staticKey string) (*APIKeyStore, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	s := &APIKeyStore{
		filePath:  filepath.Join(dataDir, "apikeys.json"),
		staticKey: strings.TrimSpace(staticKey),
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *APIKeyStore) load() error {
	data, err := os.ReadFile(s.filePath)
	if errors.Is(err, os.ErrNotExist) {
		s.keys = nil
		return nil
	}
	if err != nil {
		return fmt.Errorf("read apikeys: %w", err)
	}
	var keys []APIKeyRecord
	if err := json.Unmarshal(data, &keys); err != nil {
		return fmt.Errorf("parse apikeys: %w", err)
	}
	s.keys = keys
	return nil
}

func (s *APIKeyStore) saveLocked() error {
	data, err := json.MarshalIndent(s.keys, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

// Create generates a new API key and returns the public record plus the raw key (shown once).
func (s *APIKeyStore) Create(name, scope string) (APIKeyRecord, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Browser Grabber"
	}
	if scope != ScopeFull && scope != ScopeDownloadsWrite {
		scope = ScopeDownloadsWrite
	}

	rawBytes := make([]byte, 24)
	if _, err := rand.Read(rawBytes); err != nil {
		return APIKeyRecord{}, "", err
	}
	idBytes := make([]byte, 8)
	if _, err := rand.Read(idBytes); err != nil {
		return APIKeyRecord{}, "", err
	}

	rawKey := "sss_live_" + hex.EncodeToString(rawBytes)
	rec := APIKeyRecord{
		ID:        hex.EncodeToString(idBytes),
		Name:      name,
		Prefix:    rawKey[:16] + "...",
		Scope:     scope,
		Hash:      hashKey(rawKey),
		CreatedAt: time.Now().UTC(),
	}

	s.mu.Lock()
	s.keys = append(s.keys, rec)
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return APIKeyRecord{}, "", err
	}
	rec.Hash = ""
	return rec, rawKey, nil
}

// List returns all active API keys without exposing hashes.
func (s *APIKeyStore) List() []APIKeyRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]APIKeyRecord, 0, len(s.keys)+1)
	if s.staticKey != "" {
		pref := s.staticKey
		if len(pref) > 12 {
			pref = pref[:12] + "..."
		}
		out = append(out, APIKeyRecord{
			ID:     "env-static",
			Name:   "Environment Static Key",
			Prefix: pref,
			Scope:  ScopeFull,
		})
	}
	for _, k := range s.keys {
		k.Hash = ""
		out = append(out, k)
	}
	return out
}

// Revoke deletes a generated API key by ID.
func (s *APIKeyStore) Revoke(id string) error {
	if id == "env-static" {
		return errors.New("cannot revoke static env key")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, k := range s.keys {
		if k.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return os.ErrNotExist
	}
	s.keys = append(s.keys[:idx], s.keys[idx+1:]...)
	return s.saveLocked()
}

// Validate checks a presented raw API key and returns its scope if valid.
func (s *APIKeyStore) Validate(raw string) (scope string, ok bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if s.staticKey != "" && subtle.ConstantTimeCompare([]byte(raw), []byte(s.staticKey)) == 1 {
		return ScopeFull, true
	}
	sum := hashKey(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.keys {
		if subtle.ConstantTimeCompare([]byte(s.keys[i].Hash), []byte(sum)) == 1 {
			s.keys[i].LastUsed = time.Now().UTC()
			_ = s.saveLocked()
			return s.keys[i].Scope, true
		}
	}
	return "", false
}

func hashKey(raw string) string {
	h := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(h[:])
}
