package server

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"supersss/internal/auth"
	"supersss/internal/config"
	"supersss/internal/download"
	"supersss/internal/events"
	"supersss/internal/fsops"
	"supersss/internal/share"
	"supersss/internal/upload"
)

// Server wires all SuperSSS subsystems into a single http.Handler.
type Server struct {
	cfg         *config.Config
	sessions    *auth.SessionManager
	apiKeys     *auth.APIKeyStore
	fs          *fsops.Service
	uploads     *upload.Manager
	downloads   *download.Manager
	shares      *share.Store
	hub         *events.Hub
	webFS       fs.FS
	extensionFS fs.FS
	handler     http.Handler
}

// Deps bundles dependencies needed to construct Server.
type Deps struct {
	Cfg         *config.Config
	Sessions    *auth.SessionManager
	APIKeys     *auth.APIKeyStore
	FS          *fsops.Service
	Uploads     *upload.Manager
	Downloads   *download.Manager
	Shares      *share.Store
	Hub         *events.Hub
	WebFS       fs.FS
	ExtensionFS fs.FS
}

// New constructs and wires all HTTP routes.
func New(d Deps) *Server {
	s := &Server{
		cfg:         d.Cfg,
		sessions:    d.Sessions,
		apiKeys:     d.APIKeys,
		fs:          d.FS,
		uploads:     d.Uploads,
		downloads:   d.Downloads,
		shares:      d.Shares,
		hub:         d.Hub,
		webFS:       d.WebFS,
		extensionFS: d.ExtensionFS,
	}

	mux := http.NewServeMux()

	requireFull := func(h http.HandlerFunc) http.Handler {
		return auth.RequireAuth(s.sessions, s.apiKeys, false, h)
	}
	requireDL := func(h http.HandlerFunc) http.Handler {
		return auth.RequireAuth(s.sessions, s.apiKeys, true, h)
	}

	// Health
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "app": "SuperSSS"})
	})

	// Auth
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/auth/me", s.handleMe)

	// API Keys (admin only)
	mux.Handle("GET /api/apikeys", requireFull(s.handleListAPIKeys))
	mux.Handle("POST /api/apikeys", requireFull(s.handleCreateAPIKey))
	mux.Handle("DELETE /api/apikeys/{id}", requireFull(s.handleRevokeAPIKey))

	// Built-in Browser Grabber Extension (.zip) download
	mux.Handle("GET /api/extension/download", requireFull(s.handleDownloadExtensionZip))

	// Real-Time SSE (accessible to web UI & extension with download scope)
	mux.Handle("GET /api/events", requireDL(s.handleSSE))

	// Mounts & Storage (downloads:write can read mount list for destination picker)
	mux.Handle("GET /api/mounts", requireDL(s.handleMounts))

	// Filesystem operations
	mux.Handle("GET /api/files", requireFull(s.handleListFiles))
	mux.Handle("GET /api/file/raw", requireFull(s.handleRawFile))
	mux.Handle("GET /api/file/download", requireFull(s.handleDownloadFile))
	mux.Handle("GET /api/file/subtitle", requireFull(s.handleSubtitle))
	mux.Handle("POST /api/file/stream-url", requireFull(s.handleCreateStreamURL))
	mux.Handle("PUT /api/file/content", requireFull(s.handleSaveText))
	mux.Handle("GET /api/files/zip", requireFull(s.handleZipDownload))
	mux.Handle("POST /api/folders", requireFull(s.handleMkdir))
	mux.Handle("POST /api/files/rename", requireFull(s.handleRename))
	mux.Handle("POST /api/files/batch-rename", requireFull(s.handleBatchRename))
	mux.Handle("POST /api/files/move", requireFull(s.handleMove))
	mux.Handle("POST /api/files/copy", requireFull(s.handleCopy))
	mux.Handle("POST /api/files/delete", requireFull(s.handleDelete))
	mux.Handle("POST /api/files/extract", requireFull(s.handleExtract))
	mux.Handle("GET /api/search", requireFull(s.handleSearch))

	// Trash / Recycle Bin
	mux.Handle("GET /api/trash", requireFull(s.handleListTrash))
	mux.Handle("POST /api/trash/restore", requireFull(s.handleRestoreTrash))
	mux.Handle("POST /api/trash/delete", requireFull(s.handleDeleteTrashItem))
	mux.Handle("POST /api/trash/empty", requireFull(s.handleEmptyTrash))

	// Signed external stream endpoint (VLC / MPV / MX Player — no cookie needed, HMAC-signed ticket)
	mux.HandleFunc("GET /api/stream/{ticket}", s.handleSignedStream)
	mux.HandleFunc("HEAD /api/stream/{ticket}", s.handleSignedStream)

	// Chunked & Resumable Uploads
	mux.Handle("POST /api/uploads/init", requireFull(s.handleUploadInit))
	mux.Handle("PUT /api/uploads/{id}/chunk", requireFull(s.handleUploadChunk))
	mux.Handle("GET /api/uploads/{id}", requireFull(s.handleUploadStatus))
	mux.Handle("POST /api/uploads/{id}/complete", requireFull(s.handleUploadComplete))
	mux.Handle("DELETE /api/uploads/{id}", requireFull(s.handleUploadCancel))

	// Remote URL & HLS Downloader (accepts downloads:write API keys from Browser Grabber!)
	mux.Handle("GET /api/downloads/capabilities", requireDL(s.handleDownloadCapabilities))
	mux.Handle("GET /api/downloads", requireDL(s.handleListDownloads))
	mux.Handle("POST /api/downloads", requireDL(s.handleEnqueueDownload))
	mux.Handle("POST /api/downloads/pause-all", requireDL(s.handlePauseAllDownloads))
	mux.Handle("POST /api/downloads/clear", requireDL(s.handleClearDownloads))
	mux.Handle("POST /api/downloads/{id}/pause", requireDL(s.handlePauseDownload))
	mux.Handle("POST /api/downloads/{id}/resume", requireDL(s.handleResumeDownload))
	mux.Handle("POST /api/downloads/{id}/retry", requireDL(s.handleResumeDownload))
	mux.Handle("DELETE /api/downloads/{id}", requireDL(s.handleDeleteDownload))

	// Aria2 JSON-RPC 2.0 Compatibility Shim (authenticates via token:<api_key>)
	mux.HandleFunc("POST /jsonrpc", s.handleAria2RPC)

	// Share & Drop-Box Admin CRUD
	mux.Handle("GET /api/shares", requireFull(s.handleListShares))
	mux.Handle("POST /api/shares", requireFull(s.handleCreateShare))
	mux.Handle("DELETE /api/shares/{id}", requireFull(s.handleRevokeShare))

	// Public Share Links (/s/{token})
	mux.HandleFunc("GET /s/{token}", s.handleServeSharePage)
	mux.HandleFunc("GET /api/public/shares/{token}/info", s.handlePublicShareInfo)
	mux.HandleFunc("POST /api/public/shares/{token}/unlock", s.handlePublicShareUnlock)
	mux.HandleFunc("GET /api/public/shares/{token}/list", s.handlePublicShareList)
	mux.HandleFunc("GET /api/public/shares/{token}/raw", s.handlePublicShareRaw)
	mux.HandleFunc("GET /api/public/shares/{token}/download", s.handlePublicShareDownload)

	// Public Drop-Box Upload Requests (/drop/{token})
	mux.HandleFunc("GET /drop/{token}", s.handleServeDropPage)
	mux.HandleFunc("GET /api/public/drop/{token}/info", s.handlePublicDropInfo)
	mux.HandleFunc("POST /api/public/drop/{token}/unlock", s.handlePublicDropUnlock)
	mux.HandleFunc("POST /api/public/drop/{token}/uploads/init", s.handlePublicDropUploadInit)
	mux.HandleFunc("PUT /api/public/drop/{token}/uploads/{id}/chunk", s.handlePublicDropUploadChunk)
	mux.HandleFunc("POST /api/public/drop/{token}/uploads/{id}/complete", s.handlePublicDropUploadComplete)
	mux.HandleFunc("GET /api/public/drop/{token}/uploads/{id}", s.handlePublicDropUploadStatus)

	// Static Embedded Web UI
	mux.HandleFunc("GET /", s.handleStatic)

	s.handler = auth.SecurityAndCORS(s.cfg.CORSOrigins, recoverMiddleware(mux))
	return s
}

// ServeHTTP satisfies http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if s.webFS == nil {
		http.NotFound(w, r)
		return
	}
	clean := path.Clean("/" + r.URL.Path)
	rel := strings.TrimPrefix(clean, "/")
	if rel == "" {
		rel = "index.html"
	}
	f, err := s.webFS.Open(rel)
	if err != nil {
		// SPA fallback for unknown non-API routes
		if strings.HasPrefix(clean, "/api/") {
			writeError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		rel = "index.html"
		f, err = s.webFS.Open(rel)
		if err != nil {
			http.NotFound(w, r)
			return
		}
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || stat.IsDir() {
		http.NotFound(w, r)
		return
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			http.Error(w, "read asset error", http.StatusInternalServerError)
			return
		}
		w.Write(data)
		return
	}
	if strings.HasSuffix(rel, ".html") {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	http.ServeContent(w, r, stat.Name(), stat.ModTime(), rs)
}

func (s *Server) handleServeSharePage(w http.ResponseWriter, r *http.Request) {
	s.serveStaticFile(w, r, "share.html")
}

func (s *Server) handleServeDropPage(w http.ResponseWriter, r *http.Request) {
	s.serveStaticFile(w, r, "drop.html")
}

func (s *Server) serveStaticFile(w http.ResponseWriter, r *http.Request, rel string) {
	if s.webFS == nil {
		http.NotFound(w, r)
		return
	}
	f, err := s.webFS.Open(rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, stat.Name(), stat.ModTime(), rs)
		return
	}
	_, _ = io.Copy(w, f)
}

func (s *Server) handleDownloadExtensionZip(w http.ResponseWriter, r *http.Request) {
	if s.extensionFS == nil {
		writeError(w, http.StatusNotFound, "browser extension bundle unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="supersss-grabber-extension.zip"`)

	zw := zip.NewWriter(w)
	defer zw.Close()

	_ = fs.WalkDir(s.extensionFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == "." {
			return nil
		}
		data, rerr := fs.ReadFile(s.extensionFS, p)
		if rerr != nil {
			return rerr
		}
		fw, cerr := zw.Create("supersss-grabber/" + p)
		if cerr != nil {
			return cerr
		}
		_, werr := fw.Write(data)
		return werr
	})
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable Nginx proxy buffering for instant SSE

	ch, unsub := s.hub.Subscribe()
	defer unsub()

	// Send initial hello frame
	fmt.Fprintf(w, "event: ready\ndata: {\"ok\":true}\n\n")
	flusher.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-heartbeat.C:
			fmt.Fprintf(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (s *Server) publicBaseURL(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		return s.cfg.BaseURL
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeFSError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, "not found")
	case errors.Is(err, os.ErrExist):
		writeError(w, http.StatusConflict, "target already exists")
	case errors.Is(err, fsops.ErrPathEscape), errors.Is(err, fsops.ErrForbiddenTarget), errors.Is(err, fsops.ErrCycleDetected):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, fsops.ErrMountNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, fsops.ErrMountStale):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func decodeJSON(r *http.Request, out any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 4*1024*1024))
	return dec.Decode(out)
}

func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
