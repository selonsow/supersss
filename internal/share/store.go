package share

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"supersss/internal/auth"
	"supersss/internal/fsops"
)

const (
	KindShare   = "share"   // Read-only public link (/s/{token})
	KindDropbox = "dropbox" // Public upload request link (/drop/{token})
)

// Link represents either a read-only public Share or a public Drop-Box upload portal.
type Link struct {
	ID            string     `json:"id"`
	Token         string     `json:"token"`
	Kind          string     `json:"kind"` // share | dropbox
	Mount         string     `json:"mount"`
	Path          string     `json:"path"`
	IsDir         bool       `json:"isDir"`
	Label         string     `json:"label,omitempty"`
	HasPassword   bool       `json:"hasPassword"`
	PasswordHash  string     `json:"passwordHash,omitempty"`
	ExpiresAt     *time.Time `json:"expiresAt,omitempty"`
	MaxDownloads  int        `json:"maxDownloads,omitempty"`
	DownloadCount int        `json:"downloadCount"`
	MaxUploads    int        `json:"maxUploads,omitempty"`
	UploadCount   int        `json:"uploadCount"`
	MaxFileSize   int64      `json:"maxFileSize,omitempty"` // bytes (0 = unlimited)
	CreatedAt     time.Time  `json:"createdAt"`
}

// CreateRequest defines parameters for creating a Share or Drop-Box link.
type CreateRequest struct {
	Kind         string `json:"kind"` // share | dropbox
	Mount        string `json:"mount"`
	Path         string `json:"path"`
	Label        string `json:"label,omitempty"`
	ExpiresIn    string `json:"expiresIn,omitempty"` // "1h" | "24h" | "7d" | "30d" | "never"
	Password     string `json:"password,omitempty"`
	MaxDownloads int    `json:"maxDownloads,omitempty"`
	MaxUploads   int    `json:"maxUploads,omitempty"`
	MaxFileSize  int64  `json:"maxFileSize,omitempty"`
}

// Store persists shares and dropbox links atomically in shares.json.
type Store struct {
	mu       sync.RWMutex
	filePath string
	links    []Link
}

// NewStore initializes or loads shares.json from dataDir.
func NewStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{filePath: filepath.Join(dataDir, "shares.json")}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.filePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, &s.links)
}

func (s *Store) saveLocked() error {
	raw, err := json.MarshalIndent(s.links, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

// Create generates a new Share or Drop-Box link.
func (s *Store) Create(req CreateRequest, isDir bool) (Link, error) {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != KindDropbox {
		kind = KindShare
	}
	if kind == KindDropbox && !isDir {
		return Link{}, errors.New("drop-box upload request must target a directory")
	}

	idBuf := make([]byte, 8)
	tokBuf := make([]byte, 12)
	if _, err := rand.Read(idBuf); err != nil {
		return Link{}, err
	}
	if _, err := rand.Read(tokBuf); err != nil {
		return Link{}, err
	}

	var passHash string
	if req.Password != "" {
		var err error
		passHash, err = auth.HashPassword(req.Password)
		if err != nil {
			return Link{}, err
		}
	}

	var exp *time.Time
	if dur, ok := parseExpiry(req.ExpiresIn); ok {
		t := time.Now().UTC().Add(dur)
		exp = &t
	}

	link := Link{
		ID:           hex.EncodeToString(idBuf),
		Token:        base64.RawURLEncoding.EncodeToString(tokBuf),
		Kind:         kind,
		Mount:        req.Mount,
		Path:         fsops.CleanVirtualPath(req.Path),
		IsDir:        isDir,
		Label:        strings.TrimSpace(req.Label),
		HasPassword:  passHash != "",
		PasswordHash: passHash,
		ExpiresAt:    exp,
		MaxDownloads: req.MaxDownloads,
		MaxUploads:   req.MaxUploads,
		MaxFileSize:  req.MaxFileSize,
		CreatedAt:    time.Now().UTC(),
	}

	s.mu.Lock()
	s.links = append(s.links, link)
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return Link{}, err
	}
	link.PasswordHash = ""
	return link, nil
}

// List returns all links (optionally filtered by kind), newest first, without password hashes.
func (s *Store) List(kindFilter string) []Link {
	s.mu.RLock()
	out := make([]Link, 0, len(s.links))
	for _, l := range s.links {
		if kindFilter != "" && l.Kind != kindFilter {
			continue
		}
		l.PasswordHash = ""
		out = append(out, l)
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// GetByToken retrieves a link by public token (includes PasswordHash internally for verify).
func (s *Store) GetByToken(token string) (Link, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, l := range s.links {
		if l.Token == token {
			return l, true
		}
	}
	return Link{}, false
}

// Revoke deletes a link by ID.
func (s *Store) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i, l := range s.links {
		if l.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return os.ErrNotExist
	}
	s.links = append(s.links[:idx], s.links[idx+1:]...)
	return s.saveLocked()
}

// CheckValid verifies expiration and usage caps for a link.
func (l Link) CheckValid() error {
	if l.ExpiresAt != nil && time.Now().UTC().After(*l.ExpiresAt) {
		return errors.New("link has expired")
	}
	if l.Kind == KindShare && l.MaxDownloads > 0 && l.DownloadCount >= l.MaxDownloads {
		return errors.New("download limit reached")
	}
	if l.Kind == KindDropbox && l.MaxUploads > 0 && l.UploadCount >= l.MaxUploads {
		return errors.New("upload limit reached")
	}
	return nil
}

// IncrementDownloads increments the download counter atomically.
func (s *Store) IncrementDownloads(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.links {
		if s.links[i].Token == token {
			if err := s.links[i].CheckValid(); err != nil {
				return err
			}
			s.links[i].DownloadCount++
			return s.saveLocked()
		}
	}
	return os.ErrNotExist
}

// IncrementUploads increments the upload counter for a Drop-Box link.
func (s *Store) IncrementUploads(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.links {
		if s.links[i].Token == token {
			s.links[i].UploadCount++
			return s.saveLocked()
		}
	}
	return os.ErrNotExist
}

// VerifyPasscode validates a visitor passcode against the stored hash.
func (l Link) VerifyPasscode(pass string) bool {
	if !l.HasPassword {
		return true
	}
	return auth.VerifyPassword(pass, l.PasswordHash)
}

func parseExpiry(spec string) (time.Duration, bool) {
	spec = strings.ToLower(strings.TrimSpace(spec))
	switch spec {
	case "", "never", "0":
		return 0, false
	case "1h":
		return time.Hour, true
	case "24h", "1d":
		return 24 * time.Hour, true
	case "7d":
		return 7 * 24 * time.Hour, true
	case "30d":
		return 30 * 24 * time.Hour, true
	default:
		if strings.HasSuffix(spec, "d") {
			var days int
			if _, err := fmt.Sscanf(spec, "%dd", &days); err == nil && days > 0 {
				return time.Duration(days) * 24 * time.Hour, true
			}
		}
		if d, err := time.ParseDuration(spec); err == nil && d > 0 {
			return d, true
		}
		return 7 * 24 * time.Hour, true
	}
}
