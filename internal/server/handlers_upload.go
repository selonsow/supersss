package server

import (
	"net/http"
	"strconv"

	"supersss/internal/upload"
)

func (s *Server) handleUploadInit(w http.ResponseWriter, r *http.Request) {
	var req upload.InitRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	sess, err := s.uploads.Init(req, "")
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	index, err := strconv.Atoi(r.URL.Query().Get("index"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid chunk index")
		return
	}
	sess, err := s.uploads.WriteChunk(id, index, r.Body, "")
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.uploads.Status(id, "")
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleUploadComplete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.uploads.Complete(id, "", nil)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, sess)
}

func (s *Server) handleUploadCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.uploads.Cancel(id, ""); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
