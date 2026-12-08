package server

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"supersss/internal/fsops"
)

func (s *Server) handleMounts(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh") == "1"
	writeJSON(w, http.StatusOK, map[string]any{
		"mounts": s.fs.StorageAll(refresh),
	})
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mountID := q.Get("mount")
	vpath := q.Get("path")
	refresh := q.Get("refresh") == "1"

	items, resolvedMount, cleanV, err := s.fs.ListDir(mountID, vpath, refresh)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"mount": resolvedMount,
		"path":  cleanV,
		"items": items,
	})
}

func (s *Server) handleRawFile(w http.ResponseWriter, r *http.Request) {
	mountID := r.URL.Query().Get("mount")
	vpath := r.URL.Query().Get("path")
	entry, abs, err := s.fs.Stat(mountID, vpath)
	if err != nil {
		writeFSError(w, err)
		return
	}
	if entry.IsDir {
		writeError(w, http.StatusBadRequest, "cannot stream directory")
		return
	}
	serveFileSandboxed(w, r, abs, entry, false)
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	mountID := r.URL.Query().Get("mount")
	vpath := r.URL.Query().Get("path")
	entry, abs, err := s.fs.Stat(mountID, vpath)
	if err != nil {
		writeFSError(w, err)
		return
	}
	if entry.IsDir {
		writeError(w, http.StatusBadRequest, "use /api/files/zip for directories")
		return
	}
	serveFileSandboxed(w, r, abs, entry, true)
}

func (s *Server) handleSubtitle(w http.ResponseWriter, r *http.Request) {
	mountID := r.URL.Query().Get("mount")
	vpath := r.URL.Query().Get("path")
	checkOnly := r.URL.Query().Get("check") == "1"

	subV, subAbs, isSRT, found := s.fs.FindSiblingSubtitle(mountID, vpath)
	if checkOnly {
		writeJSON(w, http.StatusOK, map[string]any{
			"found": found,
			"path":  subV,
		})
		return
	}
	if !found {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(subAbs)
	if err != nil {
		writeFSError(w, err)
		return
	}
	defer f.Close()

	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if isSRT {
		vtt := fsops.ConvertSRTtoVTT(f)
		_, _ = io.WriteString(w, vtt)
		return
	}
	_, _ = io.Copy(w, f)
}

func (s *Server) handleCreateStreamURL(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount string `json:"mount"`
		Path  string `json:"path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	entry, _, err := s.fs.Stat(req.Mount, req.Path)
	if err != nil {
		writeFSError(w, err)
		return
	}
	if entry.IsDir {
		writeError(w, http.StatusBadRequest, "cannot create stream url for directory")
		return
	}
	ticket, exp, err := s.sessions.IssueStreamTicket(entry.Mount, entry.Path, 6*time.Hour)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	streamURL := s.publicBaseURL(r) + "/api/stream/" + url.PathEscape(ticket) + "?name=" + url.QueryEscape(entry.Name)
	writeJSON(w, http.StatusOK, map[string]any{
		"url":       streamURL,
		"vlcUrl":    "vlc://" + streamURL,
		"expiresAt": exp.UTC(),
	})
}

func (s *Server) handleSignedStream(w http.ResponseWriter, r *http.Request) {
	ticket := r.PathValue("ticket")
	t, err := s.sessions.VerifyStreamTicket(ticket)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	entry, abs, err := s.fs.Stat(t.Mount, t.Path)
	if err != nil {
		writeFSError(w, err)
		return
	}
	if entry.IsDir {
		writeError(w, http.StatusBadRequest, "cannot stream directory")
		return
	}
	serveFileSandboxed(w, r, abs, entry, false)
}

func (s *Server) handleSaveText(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount   string `json:"mount"`
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ent, err := s.fs.SaveText(req.Mount, req.Path, []byte(req.Content))
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ent)
}

func (s *Server) handleZipDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mountID := q.Get("mount")
	paths := q["path"]
	if len(paths) == 0 {
		if single := q.Get("paths"); single != "" {
			paths = strings.Split(single, ",")
		}
	}
	if len(paths) == 0 {
		writeError(w, http.StatusBadRequest, "path parameter is required")
		return
	}

	zipName := "supersss-archive.zip"
	if len(paths) == 1 {
		base := path.Base(fsops.CleanVirtualPath(paths[0]))
		if base != "" && base != "/" && base != "." {
			zipName = base + ".zip"
		}
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", contentDisposition("attachment", zipName))
	if err := s.fs.StreamZip(r.Context(), mountID, paths, w); err != nil {
		return
	}
}

func (s *Server) handleMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount string `json:"mount"`
		Path  string `json:"path"`
		Name  string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ent, err := s.fs.Mkdir(req.Mount, req.Path, req.Name)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ent)
}

func (s *Server) handleRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount   string `json:"mount"`
		Path    string `json:"path"`
		NewName string `json:"newName"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ent, err := s.fs.Rename(req.Mount, req.Path, req.NewName)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ent)
}

func (s *Server) handleBatchRename(w http.ResponseWriter, r *http.Request) {
	var req fsops.BatchRenameRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := s.fs.BatchRename(req)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleMove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount    string   `json:"mount"`
		Paths    []string `json:"paths"`
		DstMount string   `json:"dstMount"`
		DstDir   string   `json:"dstDir"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.DstMount == "" {
		req.DstMount = req.Mount
	}
	moved := make([]fsops.FileEntry, 0, len(req.Paths))
	for _, p := range req.Paths {
		ent, err := s.fs.Move(req.Mount, p, req.DstMount, req.DstDir)
		if err != nil {
			writeFSError(w, err)
			return
		}
		moved = append(moved, ent)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": moved})
}

func (s *Server) handleCopy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount    string   `json:"mount"`
		Paths    []string `json:"paths"`
		DstMount string   `json:"dstMount"`
		DstDir   string   `json:"dstDir"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.DstMount == "" {
		req.DstMount = req.Mount
	}
	copied := make([]fsops.FileEntry, 0, len(req.Paths))
	for _, p := range req.Paths {
		ent, err := s.fs.Copy(req.Mount, p, req.DstMount, req.DstDir)
		if err != nil {
			writeFSError(w, err)
			return
		}
		copied = append(copied, ent)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": copied})
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount     string   `json:"mount"`
		Paths     []string `json:"paths"`
		Permanent bool     `json:"permanent"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	for _, p := range req.Paths {
		var err error
		if req.Permanent {
			err = s.fs.DeletePermanent(req.Mount, p)
		} else {
			_, err = s.fs.MoveToTrash(req.Mount, p)
		}
		if err != nil {
			writeFSError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleExtract(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount  string `json:"mount"`
		Path   string `json:"path"`
		DstDir string `json:"dstDir"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	res, err := s.fs.ExtractArchive(r.Context(), req.Mount, req.Path, req.DstDir)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	mountID := q.Get("mount")
	startPath := q.Get("path")
	query := q.Get("q")
	maxDepth, _ := strconv.Atoi(q.Get("depth"))
	limit, _ := strconv.Atoi(q.Get("limit"))

	res, err := s.fs.Search(r.Context(), mountID, startPath, query, maxDepth, limit)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleListTrash(w http.ResponseWriter, r *http.Request) {
	mountID := r.URL.Query().Get("mount")
	items, err := s.fs.ListTrash(mountID)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleRestoreTrash(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount string `json:"mount"`
		ID    string `json:"id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ent, err := s.fs.RestoreTrashItem(req.Mount, req.ID)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ent)
}

func (s *Server) handleDeleteTrashItem(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount string `json:"mount"`
		ID    string `json:"id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if err := s.fs.DeleteTrashItem(req.Mount, req.ID); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Mount string `json:"mount"`
	}
	_ = decodeJSON(r, &req)
	if err := s.fs.EmptyTrash(req.Mount); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// serveFileSandboxed streams a file via http.ServeContent (full Range 206 support)
// while hardening against XSS from uploaded HTML/SVG files.
func serveFileSandboxed(w http.ResponseWriter, r *http.Request, absPath string, entry fsops.FileEntry, forceDownload bool) {
	f, err := os.Open(absPath)
	if err != nil {
		writeFSError(w, err)
		return
	}
	defer f.Close()

	w.Header().Set("X-Content-Type-Options", "nosniff")
	if forceDownload {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", contentDisposition("attachment", entry.Name))
	} else {
		ext := strings.ToLower(entry.Ext)
		// Never allow active HTML/SVG scripts to execute in the app's origin
		if ext == "html" || ext == "htm" || ext == "svg" || ext == "xhtml" || ext == "xml" {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		} else if entry.MimeType != "" {
			w.Header().Set("Content-Type", entry.MimeType)
		}
		w.Header().Set("Content-Disposition", contentDisposition("inline", entry.Name))
	}

	http.ServeContent(w, r, entry.Name, entry.ModTime, f)
}

func contentDisposition(dispType, filename string) string {
	safeASCII := strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '\r' || r == '\n' {
			return '_'
		}
		if r < 32 || r > 126 {
			return '_'
		}
		return r
	}, filename)
	return fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, dispType, safeASCII, url.PathEscape(filename))
}
