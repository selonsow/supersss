package fsops

import (
	"archive/zip"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"supersss/internal/events"
)

// FileEntry describes a file or folder in a mount.
type FileEntry struct {
	Mount       string    `json:"mount"`
	Path        string    `json:"path"`
	Name        string    `json:"name"`
	IsDir       bool      `json:"isDir"`
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"modTime"`
	MimeType    string    `json:"mimeType,omitempty"`
	Category    string    `json:"category"` // dir|video|audio|image|pdf|text|archive|other
	Ext         string    `json:"ext,omitempty"`
	Extractable bool      `json:"extractable,omitempty"`
}

// MountStorageInfo reports capacity & FUSE health for a single mount.
type MountStorageInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Healthy bool   `json:"healthy"`
	Error   string `json:"error,omitempty"`
	Total   uint64 `json:"total"`
	Used    uint64 `json:"used"`
	Free    uint64 `json:"free"`
	Percent int    `json:"percent"`
}

// SearchResult holds bounded recursive search output.
type SearchResult struct {
	Items     []FileEntry `json:"items"`
	Truncated bool        `json:"truncated"`
}

type cachedStorage struct {
	info      MountStorageInfo
	expiresAt time.Time
}

// Service coordinates all FUSE-friendly filesystem operations across configured mounts.
type Service struct {
	Mounts         *MountRegistry
	Cache          *DirCache
	TempDir        string
	MaxSearchDepth int
	Hub            *events.Hub

	storMu    sync.RWMutex
	storCache map[string]cachedStorage
}

// NewService creates a filesystem Service.
func NewService(mounts *MountRegistry, cacheTTL time.Duration, tempDir string, maxSearchDepth int, hub *events.Hub) *Service {
	if maxSearchDepth < 1 {
		maxSearchDepth = 5
	}
	return &Service{
		Mounts:         mounts,
		Cache:          NewDirCache(cacheTTL),
		TempDir:        tempDir,
		MaxSearchDepth: maxSearchDepth,
		Hub:            hub,
		storCache:      make(map[string]cachedStorage),
	}
}

// ListDir returns sorted entries inside (mountID, vpath). Uses TTL cache unless bypassCache is true.
func (s *Service) ListDir(mountID, vpath string, bypassCache bool) ([]FileEntry, string, string, error) {
	m, cleanV, abs, err := s.Mounts.Resolve(mountID, vpath)
	if err != nil {
		return nil, "", "", err
	}
	if !bypassCache {
		if items, ok := s.Cache.Get(m.ID, cleanV); ok {
			return items, m.ID, cleanV, nil
		}
	}

	dirEntries, err := os.ReadDir(abs)
	if err != nil {
		if IsStaleMountError(err) {
			return nil, m.ID, cleanV, fmt.Errorf("%w: %v", ErrMountStale, err)
		}
		return nil, m.ID, cleanV, err
	}

	items := make([]FileEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if name == TrashDirName {
			continue
		}
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		childV := path.Join(cleanV, name)
		if !strings.HasPrefix(childV, "/") {
			childV = "/" + childV
		}
		items = append(items, entryFromInfo(m.ID, childV, info))
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		return strings.ToLower(items[i].Name) < strings.ToLower(items[j].Name)
	})

	s.Cache.Set(m.ID, cleanV, items)
	return items, m.ID, cleanV, nil
}

// Stat returns metadata for a single file or folder.
func (s *Service) Stat(mountID, vpath string) (FileEntry, string, error) {
	m, cleanV, abs, err := s.Mounts.Resolve(mountID, vpath)
	if err != nil {
		return FileEntry{}, "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		if IsStaleMountError(err) {
			return FileEntry{}, "", fmt.Errorf("%w: %v", ErrMountStale, err)
		}
		return FileEntry{}, "", err
	}
	return entryFromInfo(m.ID, cleanV, info), abs, nil
}

// Mkdir creates a new directory at (mountID, parentVPath/name).
func (s *Service) Mkdir(mountID, parentVPath, name string) (FileEntry, error) {
	validName, err := ValidateEntryName(name)
	if err != nil {
		return FileEntry{}, err
	}
	m, parentV, _, err := s.Mounts.Resolve(mountID, parentVPath)
	if err != nil {
		return FileEntry{}, err
	}
	targetV := CleanVirtualPath(path.Join(parentV, validName))
	_, _, targetAbs, err := s.Mounts.Resolve(m.ID, targetV)
	if err != nil {
		return FileEntry{}, err
	}
	if err := os.Mkdir(targetAbs, 0o755); err != nil {
		return FileEntry{}, err
	}
	s.Cache.Invalidate(m.ID, parentV)
	s.publishFSChanged(m.ID, parentV)
	info, err := os.Stat(targetAbs)
	if err != nil {
		return FileEntry{Mount: m.ID, Path: targetV, Name: validName, IsDir: true, Category: "dir"}, nil
	}
	return entryFromInfo(m.ID, targetV, info), nil
}

// Rename renames a single file or directory within the same parent folder.
func (s *Service) Rename(mountID, vpath, newName string) (FileEntry, error) {
	validName, err := ValidateEntryName(newName)
	if err != nil {
		return FileEntry{}, err
	}
	m, cleanV, srcAbs, err := s.Mounts.Resolve(mountID, vpath)
	if err != nil {
		return FileEntry{}, err
	}
	if cleanV == "/" {
		return FileEntry{}, ErrForbiddenTarget
	}
	parentV := path.Dir(cleanV)
	dstV := CleanVirtualPath(path.Join(parentV, validName))
	if dstV == cleanV {
		ent, _, err := s.Stat(m.ID, cleanV)
		return ent, err
	}
	_, _, dstAbs, err := s.Mounts.Resolve(m.ID, dstV)
	if err != nil {
		return FileEntry{}, err
	}
	if _, err := os.Stat(dstAbs); err == nil {
		return FileEntry{}, os.ErrExist
	}
	if err := os.Rename(srcAbs, dstAbs); err != nil {
		return FileEntry{}, err
	}
	s.Cache.Invalidate(m.ID, parentV)
	s.Cache.Invalidate(m.ID, cleanV)
	s.publishFSChanged(m.ID, parentV)
	ent, _, err := s.Stat(m.ID, dstV)
	return ent, err
}

// Move moves a file or directory (even across mounts/EXDEV FUSE mounts safely).
func (s *Service) Move(srcMount, srcVPath, dstMount, dstDirVPath string) (FileEntry, error) {
	sm, srcV, srcAbs, err := s.Mounts.Resolve(srcMount, srcVPath)
	if err != nil {
		return FileEntry{}, err
	}
	if srcV == "/" {
		return FileEntry{}, ErrForbiddenTarget
	}
	dm, dstDirV, dstDirAbs, err := s.Mounts.Resolve(dstMount, dstDirVPath)
	if err != nil {
		return FileEntry{}, err
	}
	dirInfo, err := os.Stat(dstDirAbs)
	if err != nil || !dirInfo.IsDir() {
		return FileEntry{}, errors.New("destination must be an existing directory")
	}

	base := path.Base(srcV)
	dstV := CleanVirtualPath(path.Join(dstDirV, base))
	if sm.ID == dm.ID && (dstV == srcV || strings.HasPrefix(dstDirV+"/", srcV+"/")) {
		return FileEntry{}, ErrCycleDetected
	}
	_, _, dstAbs, err := s.Mounts.Resolve(dm.ID, dstV)
	if err != nil {
		return FileEntry{}, err
	}
	if _, err := os.Stat(dstAbs); err == nil {
		return FileEntry{}, os.ErrExist
	}

	// Try fast atomic rename first; fallback to EXDEV-safe buffered copy + remove.
	if err := os.Rename(srcAbs, dstAbs); err != nil {
		if copyErr := copyRecursive(srcAbs, dstAbs); copyErr != nil {
			return FileEntry{}, copyErr
		}
		if rmErr := os.RemoveAll(srcAbs); rmErr != nil {
			return FileEntry{}, rmErr
		}
	}

	s.Cache.Invalidate(sm.ID, path.Dir(srcV))
	s.Cache.Invalidate(sm.ID, srcV)
	s.Cache.Invalidate(dm.ID, dstDirV)
	s.publishFSChanged(sm.ID, path.Dir(srcV))
	if dm.ID != sm.ID || dstDirV != path.Dir(srcV) {
		s.publishFSChanged(dm.ID, dstDirV)
	}
	ent, _, err := s.Stat(dm.ID, dstV)
	return ent, err
}

// Copy copies a file or directory into dstDirVPath (auto-suffixes if same parent conflict).
func (s *Service) Copy(srcMount, srcVPath, dstMount, dstDirVPath string) (FileEntry, error) {
	sm, srcV, srcAbs, err := s.Mounts.Resolve(srcMount, srcVPath)
	if err != nil {
		return FileEntry{}, err
	}
	if srcV == "/" {
		return FileEntry{}, ErrForbiddenTarget
	}
	dm, dstDirV, dstDirAbs, err := s.Mounts.Resolve(dstMount, dstDirVPath)
	if err != nil {
		return FileEntry{}, err
	}
	dirInfo, err := os.Stat(dstDirAbs)
	if err != nil || !dirInfo.IsDir() {
		return FileEntry{}, errors.New("destination must be an existing directory")
	}
	if sm.ID == dm.ID && (dstDirV == srcV || strings.HasPrefix(dstDirV+"/", srcV+"/")) {
		return FileEntry{}, ErrCycleDetected
	}

	base := path.Base(srcV)
	dstV := CleanVirtualPath(path.Join(dstDirV, base))
	_, _, dstAbs, err := s.Mounts.Resolve(dm.ID, dstV)
	if err != nil {
		return FileEntry{}, err
	}
	if _, err := os.Stat(dstAbs); err == nil {
		// Pick non-colliding copy name like "file (copy).ext"
		dstAbs, dstV = uniquePath(dstDirAbs, dstDirV, base)
	}

	if err := copyRecursive(srcAbs, dstAbs); err != nil {
		return FileEntry{}, err
	}
	s.Cache.Invalidate(dm.ID, dstDirV)
	s.publishFSChanged(dm.ID, dstDirV)
	ent, _, err := s.Stat(dm.ID, dstV)
	return ent, err
}

// DeletePermanent immediately deletes a file or folder permanently.
func (s *Service) DeletePermanent(mountID, vpath string) error {
	m, cleanV, abs, err := s.Mounts.Resolve(mountID, vpath)
	if err != nil {
		return err
	}
	if cleanV == "/" {
		return ErrForbiddenTarget
	}
	if err := os.RemoveAll(abs); err != nil {
		return err
	}
	s.Cache.Invalidate(m.ID, path.Dir(cleanV))
	s.Cache.Invalidate(m.ID, cleanV)
	s.publishFSChanged(m.ID, path.Dir(cleanV))
	return nil
}

// SaveText writes UTF-8 text sequentially to a file (<= 2 MB) in a FUSE-safe way.
func (s *Service) SaveText(mountID, vpath string, content []byte) (FileEntry, error) {
	if len(content) > 2*1024*1024 {
		return FileEntry{}, errors.New("text file exceeds 2 MB inline editor limit")
	}
	m, cleanV, abs, err := s.Mounts.Resolve(mountID, vpath)
	if err != nil {
		return FileEntry{}, err
	}
	if cleanV == "/" {
		return FileEntry{}, ErrForbiddenTarget
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return FileEntry{}, err
	}
	_, werr := f.Write(content)
	cerr := f.Close()
	if werr != nil {
		return FileEntry{}, werr
	}
	if cerr != nil {
		return FileEntry{}, cerr
	}
	s.Cache.Invalidate(m.ID, path.Dir(cleanV))
	s.publishFSChanged(m.ID, path.Dir(cleanV))
	ent, _, err := s.Stat(m.ID, cleanV)
	return ent, err
}

// Search performs a FUSE-friendly bounded, cancellable recursive search.
func (s *Service) Search(ctx context.Context, mountID, startVPath, query string, maxDepth, limit int) (SearchResult, error) {
	query = strings.ToLower(strings.TrimSpace(query))
	if query == "" {
		return SearchResult{Items: []FileEntry{}}, nil
	}
	if maxDepth <= 0 || maxDepth > s.MaxSearchDepth {
		maxDepth = s.MaxSearchDepth
	}
	if limit <= 0 || limit > 200 {
		limit = 200
	}

	m, cleanStart, startAbs, err := s.Mounts.Resolve(mountID, startVPath)
	if err != nil {
		return SearchResult{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var items []FileEntry
	truncated := false

	type queueNode struct {
		vpath string
		abs   string
		depth int
	}
	queue := []queueNode{{vpath: cleanStart, abs: startAbs, depth: 0}}

	for len(queue) > 0 {
		select {
		case <-ctx.Done():
			truncated = true
			return SearchResult{Items: items, Truncated: truncated}, nil
		default:
		}

		cur := queue[0]
		queue = queue[1:]

		entries, err := os.ReadDir(cur.abs)
		if err != nil {
			continue
		}
		for _, de := range entries {
			name := de.Name()
			if name == TrashDirName {
				continue
			}
			childV := CleanVirtualPath(path.Join(cur.vpath, name))
			childAbs := filepath.Join(cur.abs, name)

			if strings.Contains(strings.ToLower(name), query) {
				if info, ierr := de.Info(); ierr == nil {
					items = append(items, entryFromInfo(m.ID, childV, info))
					if len(items) >= limit {
						truncated = true
						return SearchResult{Items: items, Truncated: truncated}, nil
					}
				}
			}
			if de.IsDir() && cur.depth+1 < maxDepth {
				queue = append(queue, queueNode{vpath: childV, abs: childAbs, depth: cur.depth + 1})
			}
		}
	}

	return SearchResult{Items: items, Truncated: truncated}, nil
}

// StreamZip writes one or more files/folders directly as a streaming ZIP archive to w (zero temp disk).
func (s *Service) StreamZip(ctx context.Context, mountID string, vpaths []string, w io.Writer) error {
	zw := zip.NewWriter(w)
	defer zw.Close()

	buf := make([]byte, 256*1024)
	for _, vp := range vpaths {
		_, cleanV, abs, err := s.Mounts.Resolve(mountID, vp)
		if err != nil {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil {
			continue
		}
		baseName := path.Base(cleanV)
		if cleanV == "/" {
			baseName = "root"
		}
		if !info.IsDir() {
			if err := addFileToZip(zw, abs, baseName, info, buf); err != nil {
				return err
			}
			continue
		}
		err = filepath.WalkDir(abs, func(cur string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.Name() == TrashDirName {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(abs, cur)
			if rerr != nil {
				return nil
			}
			fi, ferr := d.Info()
			if ferr != nil {
				return nil
			}
			zipName := path.Join(baseName, filepath.ToSlash(rel))
			return addFileToZip(zw, cur, zipName, fi, buf)
		})
		if err != nil {
			return err
		}
	}
	return zw.Close()
}

// StreamSubtreeZip streams a single verified directory as a ZIP archive (for Public Share links).
func (s *Service) StreamSubtreeZip(ctx context.Context, absDir, archiveRootName string, w io.Writer) error {
	zw := zip.NewWriter(w)
	defer zw.Close()
	buf := make([]byte, 256*1024)
	err := filepath.WalkDir(absDir, func(cur string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.Name() == TrashDirName {
			return nil
		}
		rel, rerr := filepath.Rel(absDir, cur)
		if rerr != nil {
			return nil
		}
		fi, ferr := d.Info()
		if ferr != nil {
			return nil
		}
		zipName := path.Join(archiveRootName, filepath.ToSlash(rel))
		return addFileToZip(zw, cur, zipName, fi, buf)
	})
	if err != nil {
		return err
	}
	return zw.Close()
}

func addFileToZip(zw *zip.Writer, srcPath, zipName string, info fs.FileInfo, buf []byte) error {
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = zipName
	// Store already-compressed media without burning VPS CPU; deflate text/misc.
	if isAlreadyCompressed(zipName) {
		hdr.Method = zip.Store
	} else {
		hdr.Method = zip.Deflate
	}
	fw, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.CopyBuffer(fw, f, buf)
	return err
}

// StorageAll returns cached capacity and mount health for every configured mount.
func (s *Service) StorageAll(bypassCache bool) []MountStorageInfo {
	mounts := s.Mounts.List()
	out := make([]MountStorageInfo, 0, len(mounts))
	now := time.Now()

	for _, m := range mounts {
		if !bypassCache {
			s.storMu.RLock()
			cs, ok := s.storCache[m.ID]
			s.storMu.RUnlock()
			if ok && now.Before(cs.expiresAt) {
				out = append(out, cs.info)
				continue
			}
		}

		info := MountStorageInfo{
			ID:      m.ID,
			Name:    m.Name,
			Path:    m.RootPath,
			Healthy: true,
		}
		if _, err := os.Stat(m.RootPath); err != nil {
			info.Healthy = false
			info.Error = err.Error()
		} else if total, free, err := statDiskUsage(m.RootPath); err == nil {
			info.Total = total
			info.Free = free
			if total >= free {
				info.Used = total - free
			}
			if total > 0 {
				info.Percent = int((info.Used * 100) / total)
			}
		} else {
			info.Healthy = !IsStaleMountError(err)
			if !info.Healthy {
				info.Error = err.Error()
			}
		}

		s.storMu.Lock()
		s.storCache[m.ID] = cachedStorage{info: info, expiresAt: now.Add(60 * time.Second)}
		s.storMu.Unlock()
		out = append(out, info)
	}
	return out
}

// FindSiblingSubtitle searches the same folder for a matching .vtt or .srt subtitle file.
func (s *Service) FindSiblingSubtitle(mountID, videoVPath string) (subVPath string, subAbs string, isSRT bool, found bool) {
	m, cleanV, _, err := s.Mounts.Resolve(mountID, videoVPath)
	if err != nil {
		return "", "", false, false
	}
	ext := path.Ext(cleanV)
	base := strings.TrimSuffix(cleanV, ext)
	candidates := []struct {
		v   string
		srt bool
	}{
		{base + ".vtt", false},
		{base + ".srt", true},
		{base + ".en.vtt", false},
		{base + ".en.srt", true},
		{base + ".id.vtt", false},
		{base + ".id.srt", true},
	}
	for _, cand := range candidates {
		_, cv, abs, rerr := s.Mounts.Resolve(m.ID, cand.v)
		if rerr != nil {
			continue
		}
		if fi, serr := os.Stat(abs); serr == nil && !fi.IsDir() {
			return cv, abs, cand.srt, true
		}
	}
	return "", "", false, false
}

var srtTimestampRe = regexp.MustCompile(`(\d{2}:\d{2}:\d{2}),(\d{3})\s*-->\s*(\d{2}:\d{2}:\d{2}),(\d{3})`)

// ConvertSRTtoVTT converts SubRip (.srt) subtitle stream into WebVTT (.vtt) on the fly.
func ConvertSRTtoVTT(r io.Reader) string {
	var b strings.Builder
	b.WriteString("WEBVTT\n\n")
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\uFEFF")
			first = false
		}
		line = strings.TrimRight(line, "\r")
		if srtTimestampRe.MatchString(line) {
			line = srtTimestampRe.ReplaceAllString(line, "$1.$2 --> $3.$4")
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func (s *Service) publishFSChanged(mountID, dir string) {
	if s.Hub != nil {
		s.Hub.Publish("fs.changed", map[string]string{
			"mount": mountID,
			"path":  CleanVirtualPath(dir),
		})
	}
}

func copyRecursive(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return CopyFileSequential(src, dst, nil)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, de := range entries {
		if de.Name() == TrashDirName {
			continue
		}
		if err := copyRecursive(filepath.Join(src, de.Name()), filepath.Join(dst, de.Name())); err != nil {
			return err
		}
	}
	return nil
}

func uniquePath(dirAbs, dirV, base string) (string, string) {
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; i < 1000; i++ {
		cand := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		abs := filepath.Join(dirAbs, cand)
		if _, err := os.Stat(abs); os.IsNotExist(err) {
			return abs, CleanVirtualPath(path.Join(dirV, cand))
		}
	}
	cand := fmt.Sprintf("%s-%d%s", stem, time.Now().Unix(), ext)
	return filepath.Join(dirAbs, cand), CleanVirtualPath(path.Join(dirV, cand))
}

func entryFromInfo(mountID, cleanV string, info fs.FileInfo) FileEntry {
	name := info.Name()
	if cleanV == "/" {
		name = "/"
	}
	ent := FileEntry{
		Mount:   mountID,
		Path:    cleanV,
		Name:    name,
		IsDir:   info.IsDir(),
		Size:    info.Size(),
		ModTime: info.ModTime().UTC(),
	}
	if info.IsDir() {
		ent.Category = "dir"
		ent.Size = 0
		return ent
	}
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	ent.Ext = ext
	ent.MimeType = detectMime(name)
	ent.Category = classifyExt(ext, ent.MimeType)
	ent.Extractable = IsExtractableArchive(name)
	return ent
}

func detectMime(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	case ".mov":
		return "video/quicktime"
	case ".mp3":
		return "audio/mpeg"
	case ".flac":
		return "audio/flac"
	case ".ogg":
		return "audio/ogg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".pdf":
		return "application/pdf"
	case ".md", ".txt", ".log", ".service", ".conf", ".ini", ".env", ".yaml", ".yml", ".toml", ".json", ".go", ".js", ".ts", ".css", ".html", ".sh", ".py":
		return "text/plain; charset=utf-8"
	case ".vtt":
		return "text/vtt; charset=utf-8"
	}
	if m := mime.TypeByExtension(ext); m != "" {
		return m
	}
	return "application/octet-stream"
}

func classifyExt(ext, mimeType string) string {
	switch ext {
	case "mp4", "m4v", "webm", "mkv", "mov", "avi", "ts":
		return "video"
	case "mp3", "flac", "wav", "ogg", "m4a", "aac", "opus":
		return "audio"
	case "jpg", "jpeg", "png", "gif", "webp", "bmp", "avif", "ico":
		return "image"
	case "pdf":
		return "pdf"
	case "zip", "tar", "gz", "tgz", "zst", "rar", "7z", "xz", "bz2", "iso":
		return "archive"
	case "txt", "md", "json", "yaml", "yml", "toml", "ini", "conf", "cfg", "log", "env",
		"service", "sh", "bash", "zsh", "ps1", "go", "js", "mjs", "jsx", "tsx",
		"css", "html", "xml", "sql", "py", "rs", "c", "h", "cpp", "java", "srt", "vtt", "csv":
		return "text"
	}
	if strings.HasPrefix(mimeType, "video/") {
		return "video"
	}
	if strings.HasPrefix(mimeType, "audio/") {
		return "audio"
	}
	if strings.HasPrefix(mimeType, "image/") {
		return "image"
	}
	if strings.HasPrefix(mimeType, "text/") {
		return "text"
	}
	return "other"
}

func isAlreadyCompressed(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".mp4", ".mkv", ".mov", ".webm", ".mp3", ".flac", ".aac", ".ogg",
		".jpg", ".jpeg", ".png", ".webp", ".gif", ".zip", ".gz", ".tgz", ".zst", ".7z", ".rar", ".xz":
		return true
	}
	return false
}
