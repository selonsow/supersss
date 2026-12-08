package upload

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"supersss/internal/events"
	"supersss/internal/fsops"
)

const (
	StateUploading  = "uploading"
	StateCommitting = "committing"
	StateDone       = "done"
	StateError      = "error"
)

// InitRequest starts or resumes a chunked upload session.
type InitRequest struct {
	Mount        string `json:"mount"`
	Dir          string `json:"dir"`
	Filename     string `json:"filename"`
	RelPath      string `json:"relPath,omitempty"` // optional nested relative path for folder drops
	Size         int64  `json:"size"`
	LastModified int64  `json:"lastModified"`
	ChunkSize    int64  `json:"chunkSize,omitempty"`
}

// Session represents a staged resumable upload.
type Session struct {
	ID              string       `json:"id"`
	Fingerprint     string       `json:"fingerprint"`
	Mount           string       `json:"mount"`
	Dir             string       `json:"dir"`
	Filename        string       `json:"filename"`
	TargetPath      string       `json:"targetPath"`
	Size            int64        `json:"size"`
	ChunkSize       int64        `json:"chunkSize"`
	TotalChunks     int          `json:"totalChunks"`
	CompletedChunks []int        `json:"completedChunks"`
	State           string       `json:"state"`
	BytesCopied     int64        `json:"bytesCopied"`
	Error           string       `json:"error,omitempty"`
	CreatedAt       time.Time    `json:"createdAt"`
	UpdatedAt       time.Time    `json:"updatedAt"`
	DropboxToken    string       `json:"dropboxToken,omitempty"`
	received        map[int]bool `json:"-"`
	stageFile       string       `json:"-"`
	metaFile        string       `json:"-"`
	mu              *sync.Mutex  `json:"-"`
}

// Manager coordinates resumable staged chunked uploads into FUSE mounts.
type Manager struct {
	mu               sync.RWMutex
	fs               *fsops.Service
	hub              *events.Hub
	stageRoot        string
	defaultChunkSize int64
	sessions         map[string]*Session
	byFingerprint    map[string]string
	stopCh           chan struct{}
}

// NewManager creates an upload manager and recovers unfinished staging sessions.
func NewManager(fsSvc *fsops.Service, stageRoot string, defaultChunkSize int64, hub *events.Hub) (*Manager, error) {
	if defaultChunkSize <= 0 {
		defaultChunkSize = 8 * 1024 * 1024
	}
	dir := filepath.Join(stageRoot, "uploads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create upload staging dir: %w", err)
	}
	m := &Manager{
		fs:               fsSvc,
		hub:              hub,
		stageRoot:        dir,
		defaultChunkSize: defaultChunkSize,
		sessions:         make(map[string]*Session),
		byFingerprint:    make(map[string]string),
		stopCh:           make(chan struct{}),
	}
	m.recoverSessions()
	go m.janitorLoop()
	return m, nil
}

// Close stops background janitor tasks.
func (m *Manager) Close() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
}

func (m *Manager) recoverSessions() {
	entries, err := os.ReadDir(m.stageRoot)
	if err != nil {
		return
	}
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		metaPath := filepath.Join(m.stageRoot, de.Name(), "meta.json")
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var s Session
		if err := json.Unmarshal(raw, &s); err != nil {
			continue
		}
		if s.State == StateDone || time.Since(s.UpdatedAt) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(m.stageRoot, de.Name()))
			continue
		}
		s.received = make(map[int]bool, len(s.CompletedChunks))
		for _, idx := range s.CompletedChunks {
			s.received[idx] = true
		}
		s.stageFile = filepath.Join(m.stageRoot, s.ID, "data.bin")
		s.metaFile = metaPath
		s.mu = &sync.Mutex{}
		if s.State == StateCommitting {
			s.State = StateUploading
		}
		m.sessions[s.ID] = &s
		if s.Fingerprint != "" {
			m.byFingerprint[s.Fingerprint] = s.ID
		}
	}
}

func (m *Manager) janitorLoop() {
	ticker := time.NewTicker(30 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-ticker.C:
			m.cleanupExpired()
		}
	}
}

func (m *Manager) cleanupExpired() {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, s := range m.sessions {
		s.mu.Lock()
		expired := (s.State == StateDone && now.Sub(s.UpdatedAt) > 15*time.Minute) ||
			(s.State != StateCommitting && now.Sub(s.UpdatedAt) > 24*time.Hour)
		fp := s.Fingerprint
		s.mu.Unlock()
		if expired {
			delete(m.sessions, id)
			if fp != "" && m.byFingerprint[fp] == id {
				delete(m.byFingerprint, fp)
			}
			_ = os.RemoveAll(filepath.Join(m.stageRoot, id))
		}
	}
}

// Init creates a new upload session or resumes a matching unfinished session by fingerprint.
func (m *Manager) Init(req InitRequest, dropboxToken string) (*Session, error) {
	if req.Size < 0 {
		return nil, errors.New("invalid file size")
	}
	targetDir := fsops.CleanVirtualPath(req.Dir)
	filename := strings.TrimSpace(req.Filename)
	if req.RelPath != "" {
		cleanRel := strings.TrimPrefix(fsops.CleanVirtualPath(req.RelPath), "/")
		if cleanRel != "" {
			relDir := path.Dir(cleanRel)
			if relDir != "." && relDir != "/" {
				targetDir = fsops.CleanVirtualPath(path.Join(targetDir, relDir))
			}
			filename = path.Base(cleanRel)
		}
	}
	validName, err := fsops.ValidateEntryName(filename)
	if err != nil {
		return nil, err
	}

	mnt, cleanDir, _, err := m.fs.Mounts.Resolve(req.Mount, targetDir)
	if err != nil {
		return nil, err
	}
	targetV := fsops.CleanVirtualPath(path.Join(cleanDir, validName))
	if _, _, _, err := m.fs.Mounts.Resolve(mnt.ID, targetV); err != nil {
		return nil, err
	}

	chunkSize := req.ChunkSize
	if chunkSize <= 0 || chunkSize > 64*1024*1024 {
		chunkSize = m.defaultChunkSize
	}
	totalChunks := 1
	if req.Size > 0 {
		totalChunks = int((req.Size + chunkSize - 1) / chunkSize)
	}

	fpRaw := fmt.Sprintf("%s|%s|%s|%d|%d|%d", mnt.ID, targetV, dropboxToken, req.Size, req.LastModified, chunkSize)
	fpHash := sha256.Sum256([]byte(fpRaw))
	fp := hex.EncodeToString(fpHash[:16])

	// Check resumable session
	m.mu.Lock()
	if existingID, ok := m.byFingerprint[fp]; ok {
		if existing, found := m.sessions[existingID]; found {
			existing.mu.Lock()
			if existing.State == StateUploading {
				existing.UpdatedAt = time.Now().UTC()
				snap := existing.snapshotLocked()
				existing.mu.Unlock()
				m.mu.Unlock()
				return &snap, nil
			}
			existing.mu.Unlock()
		}
	}
	m.mu.Unlock()

	idBuf := make([]byte, 8)
	if _, err := rand.Read(idBuf); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(idBuf)
	sessDir := filepath.Join(m.stageRoot, id)
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		return nil, err
	}
	stageFile := filepath.Join(sessDir, "data.bin")
	f, err := os.OpenFile(stageFile, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		_ = os.RemoveAll(sessDir)
		return nil, err
	}
	if req.Size > 0 {
		// Set logical size cleanly so concurrent WriteAt chunks land at exact offsets.
		_ = f.Truncate(req.Size)
	}
	_ = f.Close()

	now := time.Now().UTC()
	s := &Session{
		ID:              id,
		Fingerprint:     fp,
		Mount:           mnt.ID,
		Dir:             cleanDir,
		Filename:        validName,
		TargetPath:      targetV,
		Size:            req.Size,
		ChunkSize:       chunkSize,
		TotalChunks:     totalChunks,
		CompletedChunks: []int{},
		State:           StateUploading,
		CreatedAt:       now,
		UpdatedAt:       now,
		DropboxToken:    dropboxToken,
		received:        make(map[int]bool),
		stageFile:       stageFile,
		metaFile:        filepath.Join(sessDir, "meta.json"),
		mu:              &sync.Mutex{},
	}
	_ = s.persistLocked()

	m.mu.Lock()
	m.sessions[id] = s
	m.byFingerprint[fp] = id
	m.mu.Unlock()

	snap := s.snapshotLocked()
	return &snap, nil
}

// WriteChunk writes chunk index directly to its byte offset inside the local staging file.
func (m *Manager) WriteChunk(id string, index int, r io.Reader, dropboxToken string) (*Session, error) {
	s, err := m.getSession(id, dropboxToken)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.State != StateUploading {
		s.mu.Unlock()
		return nil, fmt.Errorf("upload is in state %q", s.State)
	}
	if index < 0 || index >= s.TotalChunks {
		s.mu.Unlock()
		return nil, fmt.Errorf("chunk index %d out of range [0..%d)", index, s.TotalChunks)
	}
	expectedLen := s.ChunkSize
	offset := int64(index) * s.ChunkSize
	if s.Size == 0 {
		expectedLen = 0
	} else if offset+expectedLen > s.Size {
		expectedLen = s.Size - offset
	}
	stagePath := s.stageFile
	s.mu.Unlock()

	// Stream chunk directly into staging file at exact offset without holding session lock.
	f, err := os.OpenFile(stagePath, os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	limited := io.LimitReader(r, expectedLen+1)
	buf := make([]byte, 256*1024)
	var written int64
	for {
		n, rerr := limited.Read(buf)
		if n > 0 {
			if written+int64(n) > expectedLen {
				return nil, fmt.Errorf("chunk %d exceeds expected size %d", index, expectedLen)
			}
			wn, werr := f.WriteAt(buf[:n], offset+written)
			if werr != nil {
				return nil, werr
			}
			written += int64(wn)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	if written != expectedLen {
		return nil, fmt.Errorf("chunk %d short write: got %d, expected %d", index, written, expectedLen)
	}

	s.mu.Lock()
	s.received[index] = true
	s.UpdatedAt = time.Now().UTC()
	s.rebuildCompletedLocked()
	_ = s.persistLocked()
	snap := s.snapshotLocked()
	s.mu.Unlock()

	m.publishProgress(snap)
	return &snap, nil
}

// Complete triggers async sequential commit from local staging to the Google Drive virtual mount.
func (m *Manager) Complete(id string, dropboxToken string, onDone func(s Session)) (*Session, error) {
	s, err := m.getSession(id, dropboxToken)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.State == StateCommitting || s.State == StateDone {
		snap := s.snapshotLocked()
		s.mu.Unlock()
		return &snap, nil
	}
	if s.Size > 0 && len(s.received) < s.TotalChunks {
		missing := s.TotalChunks - len(s.received)
		s.mu.Unlock()
		return nil, fmt.Errorf("cannot complete upload: %d chunk(s) missing", missing)
	}
	s.State = StateCommitting
	s.UpdatedAt = time.Now().UTC()
	_ = s.persistLocked()
	snap := s.snapshotLocked()
	s.mu.Unlock()

	m.publishProgress(snap)

	go m.commitAsync(s, onDone)
	return &snap, nil
}

func (m *Manager) commitAsync(s *Session, onDone func(Session)) {
	s.mu.Lock()
	mountID := s.Mount
	targetV := s.TargetPath
	dirV := s.Dir
	stagePath := s.stageFile
	s.mu.Unlock()

	_, _, dstAbs, err := m.fs.Mounts.Resolve(mountID, targetV)
	if err == nil {
		if mkErr := os.MkdirAll(filepath.Dir(dstAbs), 0o755); mkErr != nil {
			err = mkErr
		}
	}
	if err == nil {
		var lastEmit time.Time
		err = fsops.CopyFileSequential(stagePath, dstAbs, func(copied int64) {
			s.mu.Lock()
			s.BytesCopied = copied
			s.UpdatedAt = time.Now().UTC()
			snap := s.snapshotLocked()
			s.mu.Unlock()
			if time.Since(lastEmit) >= 250*time.Millisecond {
				lastEmit = time.Now()
				m.publishProgress(snap)
			}
		})
	}

	s.mu.Lock()
	if err != nil {
		s.State = StateError
		s.Error = err.Error()
		s.UpdatedAt = time.Now().UTC()
		_ = s.persistLocked()
		snap := s.snapshotLocked()
		s.mu.Unlock()
		m.publishProgress(snap)
		return
	}

	s.State = StateDone
	s.BytesCopied = s.Size
	s.UpdatedAt = time.Now().UTC()
	fp := s.Fingerprint
	id := s.ID
	snap := s.snapshotLocked()
	s.mu.Unlock()

	// Remove local staging file immediately after sequential commit succeeds
	_ = os.RemoveAll(filepath.Join(m.stageRoot, id))
	m.mu.Lock()
	if fp != "" && m.byFingerprint[fp] == id {
		delete(m.byFingerprint, fp)
	}
	m.mu.Unlock()

	m.fs.Cache.Invalidate(mountID, dirV)
	if m.hub != nil {
		m.hub.Publish("fs.changed", map[string]string{"mount": mountID, "path": dirV})
	}
	m.publishProgress(snap)
	if onDone != nil {
		onDone(snap)
	}
}

// Status returns the latest snapshot of an upload session.
func (m *Manager) Status(id string, dropboxToken string) (*Session, error) {
	s, err := m.getSession(id, dropboxToken)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	snap := s.snapshotLocked()
	s.mu.Unlock()
	return &snap, nil
}

// Cancel aborts and removes an active staging session.
func (m *Manager) Cancel(id string, dropboxToken string) error {
	s, err := m.getSession(id, dropboxToken)
	if err != nil {
		return err
	}
	s.mu.Lock()
	fp := s.Fingerprint
	s.mu.Unlock()

	m.mu.Lock()
	delete(m.sessions, id)
	if fp != "" && m.byFingerprint[fp] == id {
		delete(m.byFingerprint, fp)
	}
	m.mu.Unlock()

	return os.RemoveAll(filepath.Join(m.stageRoot, id))
}

func (m *Manager) getSession(id, dropboxToken string) (*Session, error) {
	m.mu.RLock()
	s, ok := m.sessions[id]
	m.mu.RUnlock()
	if !ok {
		return nil, os.ErrNotExist
	}
	if dropboxToken != "" && s.DropboxToken != dropboxToken {
		return nil, errors.New("upload session does not belong to this dropbox")
	}
	return s, nil
}

func (m *Manager) publishProgress(snap Session) {
	if m.hub != nil {
		m.hub.Publish("upload.progress", snap)
	}
}

func (s *Session) rebuildCompletedLocked() {
	out := make([]int, 0, len(s.received))
	for idx := range s.received {
		out = append(out, idx)
	}
	sort.Ints(out)
	s.CompletedChunks = out
}

func (s *Session) persistLocked() error {
	if s.metaFile == "" {
		return nil
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return os.WriteFile(s.metaFile, raw, 0o600)
}

func (s *Session) snapshotLocked() Session {
	cp := *s
	cp.CompletedChunks = make([]int, len(s.CompletedChunks))
	copy(cp.CompletedChunks, s.CompletedChunks)
	cp.received = nil
	cp.stageFile = ""
	cp.metaFile = ""
	cp.mu = nil
	return cp
}
