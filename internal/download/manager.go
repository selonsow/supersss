package download

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"supersss/internal/events"
	"supersss/internal/fsops"
)

const (
	StatusQueued      = "queued"
	StatusDownloading = "downloading"
	StatusSyncing     = "syncing"
	StatusPaused      = "paused"
	StatusDone        = "done"
	StatusFailed      = "failed"
)

// EnqueueRequest starts a remote URL or media download onto a mount directory.
type EnqueueRequest struct {
	URL      string            `json:"url"`
	Mount    string            `json:"mount,omitempty"`
	Dir      string            `json:"dir,omitempty"`
	Filename string            `json:"filename,omitempty"`
	Mode     string            `json:"mode,omitempty"` // auto|direct|hls|media
	Headers  map[string]string `json:"headers,omitempty"`
}

// Job tracks the lifecycle of one remote download.
type Job struct {
	ID          string            `json:"id"`
	URL         string            `json:"url"`
	Host        string            `json:"host"`
	Mount       string            `json:"mount"`
	Dir         string            `json:"dir"`
	Filename    string            `json:"filename"`
	TargetPath  string            `json:"targetPath,omitempty"`
	Mode        string            `json:"mode"`
	Headers     map[string]string `json:"-"` // never expose captured cookies/auth back in JSON listings
	Status      string            `json:"status"`
	TotalSize   int64             `json:"totalSize"`
	Downloaded  int64             `json:"downloaded"`
	Progress    int               `json:"progress"`
	Speed       int64             `json:"speed"` // bytes/sec
	ETA         int64             `json:"eta"`   // seconds
	SyncPercent int               `json:"syncPercent,omitempty"`
	Error       string            `json:"error,omitempty"`
	CreatedAt   time.Time         `json:"createdAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
}

// Capabilities reports optional external helpers installed on the Linux VPS.
type Capabilities struct {
	HasYtDlp  bool `json:"hasYtDlp"`
	HasFfmpeg bool `json:"hasFfmpeg"`
}

// Manager runs the remote URL / HLS / optional yt-dlp download queue.
type Manager struct {
	mu               sync.RWMutex
	fs               *fsops.Service
	hub              *events.Hub
	dataFile         string
	stageRoot        string
	maxWorkers       int
	allowPrivateURLs bool
	ytdlpPath        string
	ffmpegPath       string

	jobs    map[string]*Job
	cancels map[string]context.CancelFunc
	queueCh chan string
	stopCh  chan struct{}
}

// NewManager initializes the remote downloader queue and worker goroutines.
func NewManager(fsSvc *fsops.Service, dataDir, tempDir string, maxWorkers int, allowPrivateURLs bool, hub *events.Hub) (*Manager, error) {
	if maxWorkers < 1 {
		maxWorkers = 3
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	stageRoot := filepath.Join(tempDir, "downloads")
	if err := os.MkdirAll(stageRoot, 0o755); err != nil {
		return nil, err
	}

	ytdlp, _ := exec.LookPath("yt-dlp")
	ffmpeg, _ := exec.LookPath("ffmpeg")

	m := &Manager{
		fs:               fsSvc,
		hub:              hub,
		dataFile:         filepath.Join(dataDir, "downloads.json"),
		stageRoot:        stageRoot,
		maxWorkers:       maxWorkers,
		allowPrivateURLs: allowPrivateURLs,
		ytdlpPath:        ytdlp,
		ffmpegPath:       ffmpeg,
		jobs:             make(map[string]*Job),
		cancels:          make(map[string]context.CancelFunc),
		queueCh:          make(chan string, 256),
		stopCh:           make(chan struct{}),
	}
	m.load()

	for i := 0; i < maxWorkers; i++ {
		go m.workerLoop()
	}
	return m, nil
}

// Close cancels active downloads and stops worker goroutines.
func (m *Manager) Close() {
	select {
	case <-m.stopCh:
	default:
		close(m.stopCh)
	}
	m.mu.Lock()
	for _, cancel := range m.cancels {
		cancel()
	}
	m.mu.Unlock()
}

// Capabilities reports whether optional yt-dlp / ffmpeg binaries were detected on the host.
func (m *Manager) Capabilities() Capabilities {
	return Capabilities{
		HasYtDlp:  m.ytdlpPath != "",
		HasFfmpeg: m.ffmpegPath != "",
	}
}

func (m *Manager) load() {
	raw, err := os.ReadFile(m.dataFile)
	if err != nil {
		return
	}
	var list []*Job
	if err := json.Unmarshal(raw, &list); err != nil {
		return
	}
	for _, j := range list {
		if j.Status == StatusDownloading || j.Status == StatusSyncing || j.Status == StatusQueued {
			j.Status = StatusPaused
			j.Speed = 0
			j.ETA = 0
		}
		m.jobs[j.ID] = j
	}
}

func (m *Manager) saveLocked() {
	list := make([]*Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		cp := *j
		cp.Headers = nil
		list = append(list, &cp)
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	tmp := m.dataFile + ".tmp"
	if os.WriteFile(tmp, raw, 0o600) == nil {
		_ = os.Rename(tmp, m.dataFile)
	}
}

// Enqueue validates and queues a new remote download job.
func (m *Manager) Enqueue(req EnqueueRequest) (*Job, error) {
	rawURL := strings.TrimSpace(req.URL)
	if rawURL == "" {
		return nil, errors.New("url is required")
	}
	if err := m.checkURLAllowed(rawURL); err != nil {
		return nil, err
	}
	parsed, _ := url.Parse(rawURL)

	dir := fsops.CleanVirtualPath(req.Dir)
	mnt, cleanDir, _, err := m.fs.Mounts.Resolve(req.Mount, dir)
	if err != nil {
		return nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" || mode == "auto" {
		if isHLSURL(rawURL, "") {
			mode = "hls"
		} else {
			mode = "direct"
		}
	}
	if mode == "media" && m.ytdlpPath == "" {
		if isHLSURL(rawURL, "") {
			mode = "hls"
		} else {
			return nil, errors.New("yt-dlp is not installed on VPS; use Direct mode for direct links or HLS (.m3u8)")
		}
	}

	filename := strings.TrimSpace(req.Filename)
	if filename != "" {
		filename = sanitizeFilename(filename)
	}
	if filename == "" {
		filename = guessFilenameFromURL(parsed)
	}

	idBuf := make([]byte, 8)
	if _, err := rand.Read(idBuf); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	hdrs := make(map[string]string, len(req.Headers))
	for k, v := range req.Headers {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			hdrs[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}

	job := &Job{
		ID:        hex.EncodeToString(idBuf),
		URL:       rawURL,
		Host:      parsed.Host,
		Mount:     mnt.ID,
		Dir:       cleanDir,
		Filename:  filename,
		Mode:      mode,
		Headers:   hdrs,
		Status:    StatusQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}

	m.mu.Lock()
	m.jobs[job.ID] = job
	m.saveLocked()
	snap := *job
	snap.Headers = nil
	m.mu.Unlock()

	m.publish(snap)
	select {
	case m.queueCh <- job.ID:
	default:
		go func() { m.queueCh <- job.ID }()
	}
	return &snap, nil
}

// List returns all download jobs sorted newest first.
func (m *Manager) List() []Job {
	m.mu.RLock()
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		cp := *j
		cp.Headers = nil
		out = append(out, cp)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// Get returns a single job snapshot.
func (m *Manager) Get(id string) (Job, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, false
	}
	cp := *j
	cp.Headers = nil
	return cp, true
}

// Pause pauses an active or queued download while preserving staged partial bytes.
func (m *Manager) Pause(id string) (Job, error) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return Job{}, os.ErrNotExist
	}
	if j.Status == StatusDone {
		cp := *j
		cp.Headers = nil
		m.mu.Unlock()
		return cp, nil
	}
	j.Status = StatusPaused
	j.Speed = 0
	j.ETA = 0
	j.UpdatedAt = time.Now().UTC()
	if cancel, has := m.cancels[id]; has {
		cancel()
		delete(m.cancels, id)
	}
	m.saveLocked()
	cp := *j
	cp.Headers = nil
	m.mu.Unlock()

	m.publish(cp)
	return cp, nil
}

// PauseAll pauses all active or queued jobs.
func (m *Manager) PauseAll() {
	m.mu.RLock()
	ids := make([]string, 0)
	for id, j := range m.jobs {
		if j.Status == StatusQueued || j.Status == StatusDownloading {
			ids = append(ids, id)
		}
	}
	m.mu.RUnlock()
	for _, id := range ids {
		_, _ = m.Pause(id)
	}
}

// Resume or Retry re-queues a paused or failed job.
func (m *Manager) Resume(id string) (Job, error) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return Job{}, os.ErrNotExist
	}
	if j.Status == StatusDownloading || j.Status == StatusSyncing || j.Status == StatusQueued || j.Status == StatusDone {
		cp := *j
		cp.Headers = nil
		m.mu.Unlock()
		return cp, nil
	}
	j.Status = StatusQueued
	j.Error = ""
	j.UpdatedAt = time.Now().UTC()
	m.saveLocked()
	cp := *j
	cp.Headers = nil
	m.mu.Unlock()

	m.publish(cp)
	select {
	case m.queueCh <- id:
	default:
		go func() { m.queueCh <- id }()
	}
	return cp, nil
}

// Delete cancels a download job, removes it from history, and wipes local staging files.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	if _, ok := m.jobs[id]; !ok {
		m.mu.Unlock()
		return os.ErrNotExist
	}
	if cancel, has := m.cancels[id]; has {
		cancel()
		delete(m.cancels, id)
	}
	delete(m.jobs, id)
	m.saveLocked()
	m.mu.Unlock()

	_ = os.RemoveAll(filepath.Join(m.stageRoot, id))
	if m.hub != nil {
		m.hub.Publish("download.deleted", map[string]string{"id": id})
	}
	return nil
}

// ClearDone removes completed and failed jobs from history.
func (m *Manager) ClearDone() int {
	m.mu.Lock()
	removed := 0
	for id, j := range m.jobs {
		if j.Status == StatusDone || j.Status == StatusFailed {
			delete(m.jobs, id)
			_ = os.RemoveAll(filepath.Join(m.stageRoot, id))
			removed++
		}
	}
	if removed > 0 {
		m.saveLocked()
	}
	m.mu.Unlock()
	if removed > 0 && m.hub != nil {
		m.hub.Publish("download.cleared", map[string]int{"removed": removed})
	}
	return removed
}

func (m *Manager) workerLoop() {
	for {
		select {
		case <-m.stopCh:
			return
		case id := <-m.queueCh:
			m.runJob(id)
		}
	}
}

func (m *Manager) runJob(id string) {
	m.mu.Lock()
	job, ok := m.jobs[id]
	if !ok || job.Status != StatusQueued {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancels[id] = cancel
	job.Status = StatusDownloading
	job.Error = ""
	job.UpdatedAt = time.Now().UTC()
	m.saveLocked()
	snap := *job
	snap.Headers = nil
	m.mu.Unlock()

	defer func() {
		cancel()
		m.mu.Lock()
		delete(m.cancels, id)
		m.mu.Unlock()
	}()

	m.publish(snap)

	stageDir := filepath.Join(m.stageRoot, id)
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		m.failJob(job, err)
		return
	}

	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			ResponseHeaderTimeout: 30 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("too many redirects")
			}
			return m.checkURLAllowed(req.URL.String())
		},
	}

	var stagedFile string
	var err error
	var forceExt string

	switch job.Mode {
	case "media":
		stagedFile, err = m.downloadWithYtDlp(ctx, job, stageDir)
	case "hls":
		stagedFile, forceExt, err = m.downloadHLS(ctx, job, client, stageDir)
	default:
		stagedFile, forceExt, err = m.downloadDirectHTTP(ctx, job, client, stageDir)
	}

	if err != nil {
		if ctx.Err() != nil {
			// Check if paused/deleted intentionally
			m.mu.RLock()
			cur, stillExists := m.jobs[id]
			paused := stillExists && cur.Status == StatusPaused
			m.mu.RUnlock()
			if !stillExists || paused {
				return
			}
		}
		m.failJob(job, err)
		return
	}

	// Stage 2: Sequential EXDEV-safe commit into Google Drive mount
	m.mu.Lock()
	if forceExt != "" {
		curExt := strings.ToLower(filepath.Ext(job.Filename))
		if curExt == ".m3u8" || curExt == "" {
			job.Filename = strings.TrimSuffix(job.Filename, filepath.Ext(job.Filename)) + forceExt
		}
	}
	finalName := sanitizeFilename(job.Filename)
	if finalName == "" {
		finalName = "download-" + job.ID
	}
	job.Filename = finalName
	job.Status = StatusSyncing
	job.Speed = 0
	job.ETA = 0
	job.SyncPercent = 0
	m.saveLocked()
	snap = *job
	snap.Headers = nil
	mountID := job.Mount
	dirV := job.Dir
	m.mu.Unlock()
	m.publish(snap)

	_, cleanDir, dirAbs, err := m.fs.Mounts.Resolve(mountID, dirV)
	if err != nil {
		m.failJob(job, err)
		return
	}
	if err := os.MkdirAll(dirAbs, 0o755); err != nil {
		m.failJob(job, err)
		return
	}

	targetV := fsops.CleanVirtualPath(path.Join(cleanDir, finalName))
	_, _, dstAbs, err := m.fs.Mounts.Resolve(mountID, targetV)
	if err != nil {
		m.failJob(job, err)
		return
	}
	if _, statErr := os.Stat(dstAbs); statErr == nil {
		dstAbs, targetV = uniqueDownloadPath(dirAbs, cleanDir, finalName)
		finalName = path.Base(targetV)
	}

	fi, _ := os.Stat(stagedFile)
	var stagedSize int64
	if fi != nil {
		stagedSize = fi.Size()
	}

	var lastEmit time.Time
	err = fsops.CopyFileSequential(stagedFile, dstAbs, func(copied int64) {
		if time.Since(lastEmit) < 250*time.Millisecond {
			return
		}
		lastEmit = time.Now()
		pct := 0
		if stagedSize > 0 {
			pct = int((copied * 100) / stagedSize)
		}
		m.updateJob(job, func(j *Job) {
			j.SyncPercent = pct
		})
	})
	if err != nil {
		m.failJob(job, err)
		return
	}

	_ = os.RemoveAll(stageDir)

	m.mu.Lock()
	job.Filename = finalName
	job.TargetPath = targetV
	job.Status = StatusDone
	job.Progress = 100
	job.SyncPercent = 100
	if stagedSize > 0 {
		job.TotalSize = stagedSize
		job.Downloaded = stagedSize
	}
	job.Speed = 0
	job.ETA = 0
	job.UpdatedAt = time.Now().UTC()
	m.saveLocked()
	snap = *job
	snap.Headers = nil
	m.mu.Unlock()

	m.fs.Cache.Invalidate(mountID, cleanDir)
	if m.hub != nil {
		m.hub.Publish("fs.changed", map[string]string{"mount": mountID, "path": cleanDir})
	}
	m.publish(snap)
}

func (m *Manager) downloadDirectHTTP(ctx context.Context, job *Job, client *http.Client, stageDir string) (string, string, error) {
	partPath := filepath.Join(stageDir, "data.part")
	var offset int64
	if fi, err := os.Stat(partPath); err == nil {
		offset = fi.Size()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, job.URL, nil)
	if err != nil {
		return "", "", err
	}
	applyHeaders(req, job.Headers)
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	// Auto-switch to native HLS downloader if server returns m3u8 content-type
	if isHLSURL(resp.Request.URL.String(), resp.Header.Get("Content-Type")) {
		_ = resp.Body.Close()
		return m.downloadHLS(ctx, job, client, stageDir)
	}

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 {
		// Already complete or remote shrunk; restart clean
		_ = os.Remove(partPath)
		offset = 0
		req2, err := http.NewRequestWithContext(ctx, http.MethodGet, job.URL, nil)
		if err != nil {
			return "", "", err
		}
		applyHeaders(req2, job.Headers)
		resp.Body.Close()
		resp, err = client.Do(req2)
		if err != nil {
			return "", "", err
		}
		defer resp.Body.Close()
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return "", "", fmt.Errorf("HTTP %s", resp.Status)
	}

	// Detect real filename from Content-Disposition if available
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		if _, params, perr := mime.ParseMediaType(cd); perr == nil {
			if fn := sanitizeFilename(params["filename"]); fn != "" {
				m.updateJob(job, func(j *Job) { j.Filename = fn })
			}
		}
	}

	flags := os.O_CREATE | os.O_WRONLY
	var totalSize int64 = -1
	if resp.StatusCode == http.StatusPartialContent && offset > 0 {
		flags |= os.O_APPEND
		if resp.ContentLength > 0 {
			totalSize = offset + resp.ContentLength
		}
	} else {
		offset = 0
		flags |= os.O_TRUNC
		if resp.ContentLength > 0 {
			totalSize = resp.ContentLength
		}
	}

	out, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return "", "", err
	}
	defer out.Close()

	m.updateJob(job, func(j *Job) {
		j.TotalSize = totalSize
		j.Downloaded = offset
	})

	buf := make([]byte, 256*1024)
	downloaded := offset
	lastTick := time.Now()
	lastBytes := downloaded

	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return "", "", werr
			}
			downloaded += int64(n)
			now := time.Now()
			if dt := now.Sub(lastTick); dt >= 300*time.Millisecond {
				speed := int64(float64(downloaded-lastBytes) / dt.Seconds())
				var eta int64
				pct := 0
				if totalSize > 0 {
					pct = int((downloaded * 100) / totalSize)
					if speed > 0 && totalSize > downloaded {
						eta = (totalSize - downloaded) / speed
					}
				}
				m.updateJob(job, func(j *Job) {
					j.Downloaded = downloaded
					j.Speed = speed
					j.ETA = eta
					j.Progress = pct
				})
				lastTick = now
				lastBytes = downloaded
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return "", "", rerr
		}
	}

	m.updateJob(job, func(j *Job) {
		j.Downloaded = downloaded
		if j.TotalSize <= 0 {
			j.TotalSize = downloaded
		}
		j.Progress = 100
	})
	return partPath, "", nil
}

var ytdlpPctRe = regexp.MustCompile(`\[download\]\s+(\d+(?:\.\d+)?)%`)

func (m *Manager) downloadWithYtDlp(ctx context.Context, job *Job, stageDir string) (string, error) {
	outTmpl := filepath.Join(stageDir, "%(title).120s.%(ext)s")
	args := []string{"--newline", "--no-playlist", "-o", outTmpl}
	for k, v := range job.Headers {
		args = append(args, "--add-header", fmt.Sprintf("%s:%s", k, v))
	}
	args = append(args, job.URL)

	cmd := exec.CommandContext(ctx, m.ytdlpPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return "", err
	}

	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := sc.Text()
		if matches := ytdlpPctRe.FindStringSubmatch(line); len(matches) == 2 {
			if pctF, perr := strconv.ParseFloat(matches[1], 64); perr == nil {
				m.updateJob(job, func(j *Job) { j.Progress = int(pctF) })
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		return "", fmt.Errorf("yt-dlp failed: %w", err)
	}

	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return "", err
	}
	for _, de := range entries {
		if !de.IsDir() && !strings.HasSuffix(de.Name(), ".part") {
			m.updateJob(job, func(j *Job) { j.Filename = sanitizeFilename(de.Name()) })
			return filepath.Join(stageDir, de.Name()), nil
		}
	}
	return "", errors.New("yt-dlp produced no output file")
}

func (m *Manager) failJob(job *Job, err error) {
	m.mu.Lock()
	job.Status = StatusFailed
	job.Error = err.Error()
	job.Speed = 0
	job.ETA = 0
	job.UpdatedAt = time.Now().UTC()
	m.saveLocked()
	snap := *job
	snap.Headers = nil
	m.mu.Unlock()
	m.publish(snap)
}

func (m *Manager) updateJob(job *Job, fn func(*Job)) {
	m.mu.Lock()
	fn(job)
	job.UpdatedAt = time.Now().UTC()
	snap := *job
	snap.Headers = nil
	m.mu.Unlock()
	m.publish(snap)
}

func (m *Manager) publish(snap Job) {
	if m.hub != nil {
		m.hub.Publish("download.progress", snap)
	}
}

func (m *Manager) checkURLAllowed(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("invalid url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("only http and https URLs are allowed")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("missing url host")
	}
	if m.allowPrivateURLs {
		return nil
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".local") {
		return errors.New("private/localhost URLs are blocked by SSRF guard")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return errors.New("private/loopback/metadata IP is blocked by SSRF guard")
		}
		return nil
	}
	ips, err := net.LookupIP(host)
	if err == nil {
		for _, ip := range ips {
			if isBlockedIP(ip) {
				return errors.New("host resolves to blocked private/metadata IP")
			}
		}
	}
	return nil
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
}

func applyHeaders(req *http.Request, hdrs map[string]string) {
	hasUA := false
	for k, v := range hdrs {
		if strings.EqualFold(k, "Host") || strings.EqualFold(k, "Content-Length") {
			continue
		}
		if strings.EqualFold(k, "User-Agent") {
			hasUA = true
		}
		req.Header.Set(k, v)
	}
	if !hasUA {
		req.Header.Set("User-Agent", "SuperSSS-Downloader/1.0")
	}
}

func guessFilenameFromURL(u *url.URL) string {
	if u == nil {
		return "download.bin"
	}
	base := path.Base(u.Path)
	if decoded, err := url.PathUnescape(base); err == nil && decoded != "" {
		base = decoded
	}
	base = sanitizeFilename(base)
	if base == "" || base == "." || base == "/" {
		return "download.bin"
	}
	return base
}

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "\x00", "")
	name = strings.Trim(name, ". ")
	if len(name) > 200 {
		ext := filepath.Ext(name)
		name = name[:200-len(ext)] + ext
	}
	return name
}

func uniqueDownloadPath(dirAbs, dirV, base string) (string, string) {
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; i < 1000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		abs := filepath.Join(dirAbs, cand)
		if _, err := os.Stat(abs); os.IsNotExist(err) {
			return abs, fsops.CleanVirtualPath(path.Join(dirV, cand))
		}
	}
	cand := fmt.Sprintf("%s-%d%s", stem, time.Now().Unix(), ext)
	return filepath.Join(dirAbs, cand), fsops.CleanVirtualPath(path.Join(dirV, cand))
}
