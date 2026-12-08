package server

import (
	"fmt"
	"net/http"
	"os"
	"path"
	"strconv"
	"time"

	"supersss/internal/fsops"
	"supersss/internal/share"
	"supersss/internal/upload"
)

type unlockCookiePayload struct {
	Token string `json:"t"`
	Exp   int64  `json:"exp"`
}

func unlockCookieName(kind, token string) string {
	return "sss_unlock_" + kind + "_" + token
}

// --- Admin Share & Drop-Box CRUD ---

func (s *Server) handleListShares(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	writeJSON(w, http.StatusOK, map[string]any{
		"items":   s.shares.List(kind),
		"baseUrl": s.publicBaseURL(r),
	})
}

func (s *Server) handleCreateShare(w http.ResponseWriter, r *http.Request) {
	var req share.CreateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	ent, _, err := s.fs.Stat(req.Mount, req.Path)
	if err != nil {
		writeFSError(w, err)
		return
	}
	req.Mount = ent.Mount
	req.Path = ent.Path

	link, err := s.shares.Create(req, ent.IsDir)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	prefix := "/s/"
	if link.Kind == share.KindDropbox {
		prefix = "/drop/"
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"link": link,
		"url":  s.publicBaseURL(r) + prefix + link.Token,
	})
}

func (s *Server) handleRevokeShare(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.shares.Revoke(id); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Public Read-Only Shares (/s/{token}) ---

func (s *Server) getValidPublicLink(token, expectedKind string) (share.Link, int, string) {
	link, ok := s.shares.GetByToken(token)
	if !ok || link.Kind != expectedKind {
		return share.Link{}, http.StatusNotFound, "link not found"
	}
	if err := link.CheckValid(); err != nil {
		return link, http.StatusGone, err.Error()
	}
	return link, http.StatusOK, ""
}

func (s *Server) isPublicUnlocked(r *http.Request, link share.Link) bool {
	if !link.HasPassword {
		return true
	}
	c, err := r.Cookie(unlockCookieName(link.Kind, link.Token))
	if err != nil || c.Value == "" {
		return false
	}
	var p unlockCookiePayload
	if err := s.sessions.VerifyScopedCookie(c.Value, &p); err != nil {
		return false
	}
	return p.Token == link.Token && time.Now().Unix() <= p.Exp
}

func (s *Server) handlePublicShareInfo(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindShare)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	ent, _, err := s.fs.Stat(link.Mount, link.Path)
	if err != nil {
		writeError(w, http.StatusNotFound, "shared target no longer exists")
		return
	}
	unlocked := s.isPublicUnlocked(r, link)
	name := path.Base(link.Path)
	if link.Path == "/" {
		name = ent.Mount
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":         link.Token,
		"name":          name,
		"label":         link.Label,
		"isDir":         ent.IsDir,
		"size":          ent.Size,
		"category":      ent.Category,
		"mimeType":      ent.MimeType,
		"hasPassword":   link.HasPassword,
		"unlocked":      unlocked,
		"expiresAt":     link.ExpiresAt,
		"downloadCount": link.DownloadCount,
		"maxDownloads":  link.MaxDownloads,
	})
}

func (s *Server) handlePublicShareUnlock(w http.ResponseWriter, r *http.Request) {
	s.handlePublicUnlockKind(w, r, share.KindShare)
}

func (s *Server) handlePublicDropUnlock(w http.ResponseWriter, r *http.Request) {
	s.handlePublicUnlockKind(w, r, share.KindDropbox)
}

func (s *Server) handlePublicUnlockKind(w http.ResponseWriter, r *http.Request, kind string) {
	if allowed, retryAfter := s.sessions.CheckRateLimit(r); !allowed {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", int(retryAfter.Seconds())+1))
		writeError(w, http.StatusTooManyRequests, "too many attempts")
		return
	}
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, kind)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !link.VerifyPasscode(req.Password) {
		s.sessions.RecordFailedLogin(r)
		writeError(w, http.StatusUnauthorized, "invalid passcode")
		return
	}
	s.sessions.ClearLoginAttempts(r)

	exp := time.Now().Add(12 * time.Hour)
	val, err := s.sessions.SignScopedCookie(unlockCookiePayload{Token: link.Token, Exp: exp.Unix()})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not unlock")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     unlockCookieName(kind, link.Token),
		Value:    val,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"unlocked": true})
}

func (s *Server) handlePublicShareList(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindShare)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if !s.isPublicUnlocked(r, link) {
		writeError(w, http.StatusUnauthorized, "passcode required")
		return
	}
	if !link.IsDir {
		writeError(w, http.StatusBadRequest, "shared target is not a directory")
		return
	}
	sub := fsops.CleanVirtualPath(r.URL.Query().Get("subpath"))
	_, joinedV, _, err := s.fs.Mounts.ResolveSubtree(link.Mount, link.Path, sub)
	if err != nil {
		writeFSError(w, err)
		return
	}
	items, _, _, err := s.fs.ListDir(link.Mount, joinedV, false)
	if err != nil {
		writeFSError(w, err)
		return
	}
	// Strip real mount root path; only expose relative subpath within the shared folder!
	publicItems := make([]map[string]any, 0, len(items))
	for _, it := range items {
		relSub := fsops.CleanVirtualPath(path.Join(sub, it.Name))
		publicItems = append(publicItems, map[string]any{
			"name":     it.Name,
			"subpath":  relSub,
			"isDir":    it.IsDir,
			"size":     it.Size,
			"modTime":  it.ModTime,
			"category": it.Category,
			"mimeType": it.MimeType,
			"ext":      it.Ext,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"subpath": sub,
		"items":   publicItems,
	})
}

func (s *Server) handlePublicShareRaw(w http.ResponseWriter, r *http.Request) {
	s.servePublicShareFile(w, r, false)
}

func (s *Server) handlePublicShareDownload(w http.ResponseWriter, r *http.Request) {
	s.servePublicShareFile(w, r, true)
}

func (s *Server) servePublicShareFile(w http.ResponseWriter, r *http.Request, forceDownload bool) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindShare)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if !s.isPublicUnlocked(r, link) {
		writeError(w, http.StatusUnauthorized, "passcode required")
		return
	}

	sub := r.URL.Query().Get("subpath")
	if !link.IsDir {
		sub = "/"
	}
	_, joinedV, abs, err := s.fs.Mounts.ResolveSubtree(link.Mount, link.Path, sub)
	if err != nil {
		writeFSError(w, err)
		return
	}
	ent, _, err := s.fs.Stat(link.Mount, joinedV)
	if err != nil {
		writeFSError(w, err)
		return
	}

	if ent.IsDir {
		if !forceDownload {
			writeError(w, http.StatusBadRequest, "cannot preview directory")
			return
		}
		if err := s.shares.IncrementDownloads(link.Token); err != nil {
			writeError(w, http.StatusGone, err.Error())
			return
		}
		zipName := ent.Name
		if zipName == "" || zipName == "/" {
			zipName = "shared"
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", contentDisposition("attachment", zipName+".zip"))
		_ = s.fs.StreamSubtreeZip(r.Context(), abs, zipName, w)
		return
	}

	if forceDownload {
		if err := s.shares.IncrementDownloads(link.Token); err != nil {
			writeError(w, http.StatusGone, err.Error())
			return
		}
	}
	serveFileSandboxed(w, r, abs, ent, forceDownload)
}

// --- Public Drop-Box Upload Requests (/drop/{token}) ---

func (s *Server) handlePublicDropInfo(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindDropbox)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	// Verify destination folder still exists
	ent, _, err := s.fs.Stat(link.Mount, link.Path)
	if err != nil || !ent.IsDir {
		writeError(w, http.StatusNotFound, "drop-box destination unavailable")
		return
	}
	title := link.Label
	if title == "" {
		title = path.Base(link.Path)
		if title == "/" {
			title = "Upload Drop-Box"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":       link.Token,
		"title":       title,
		"hasPassword": link.HasPassword,
		"unlocked":    s.isPublicUnlocked(r, link),
		"expiresAt":   link.ExpiresAt,
		"maxFileSize": link.MaxFileSize,
		"maxUploads":  link.MaxUploads,
		"uploadCount": link.UploadCount,
		"chunkSize":   s.cfg.ChunkSizeBytes,
	})
}

func (s *Server) handlePublicDropUploadInit(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindDropbox)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if !s.isPublicUnlocked(r, link) {
		writeError(w, http.StatusUnauthorized, "passcode required")
		return
	}
	var req struct {
		Filename     string `json:"filename"`
		Size         int64  `json:"size"`
		LastModified int64  `json:"lastModified"`
		ChunkSize    int64  `json:"chunkSize"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if link.MaxFileSize > 0 && req.Size > link.MaxFileSize {
		writeError(w, http.StatusRequestEntityTooLarge, "file exceeds drop-box size limit")
		return
	}
	// Ensure target dir exists
	_, _, dirAbs, err := s.fs.Mounts.Resolve(link.Mount, link.Path)
	if err != nil {
		writeFSError(w, err)
		return
	}
	if fi, serr := os.Stat(dirAbs); serr != nil || !fi.IsDir() {
		writeError(w, http.StatusNotFound, "drop-box destination unavailable")
		return
	}

	sess, err := s.uploads.Init(upload.InitRequest{
		Mount:        link.Mount,
		Dir:          link.Path,
		Filename:     req.Filename,
		Size:         req.Size,
		LastModified: req.LastModified,
		ChunkSize:    req.ChunkSize,
	}, link.Token)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handlePublicDropUploadChunk(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindDropbox)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if !s.isPublicUnlocked(r, link) {
		writeError(w, http.StatusUnauthorized, "passcode required")
		return
	}
	id := r.PathValue("id")
	index, err := strconv.Atoi(r.URL.Query().Get("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid chunk index")
		return
	}
	sess, err := s.uploads.WriteChunk(id, index, r.Body, link.Token)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handlePublicDropUploadComplete(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindDropbox)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if !s.isPublicUnlocked(r, link) {
		writeError(w, http.StatusUnauthorized, "passcode required")
		return
	}
	id := r.PathValue("id")
	sess, err := s.uploads.Complete(id, link.Token, func(_ upload.Session) {
		_ = s.shares.IncrementUploads(link.Token)
	})
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, sess)
}

func (s *Server) handlePublicDropUploadStatus(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, code, msg := s.getValidPublicLink(token, share.KindDropbox)
	if code != http.StatusOK {
		writeError(w, code, msg)
		return
	}
	if !s.isPublicUnlocked(r, link) {
		writeError(w, http.StatusUnauthorized, "passcode required")
		return
	}
	id := r.PathValue("id")
	sess, err := s.uploads.Status(id, link.Token)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}
