package server

import (
	"net/http"

	"supersss/internal/download"
)

func (s *Server) handleDownloadCapabilities(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.downloads.Capabilities())
}

func (s *Server) handleListDownloads(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"items":        s.downloads.List(),
		"capabilities": s.downloads.Capabilities(),
	})
}

func (s *Server) handleEnqueueDownload(w http.ResponseWriter, r *http.Request) {
	// Support both single {url, ...} and batch {items: [{url, ...}]} payloads (great for Browser Grabber!)
	var raw struct {
		URL      string                    `json:"url"`
		Mount    string                    `json:"mount"`
		Dir      string                    `json:"dir"`
		Filename string                    `json:"filename"`
		Mode     string                    `json:"mode"`
		Headers  map[string]string         `json:"headers"`
		Items    []download.EnqueueRequest `json:"items"`
	}
	if err := decodeJSON(r, &raw); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	if len(raw.Items) > 0 {
		created := make([]*download.Job, 0, len(raw.Items))
		for _, it := range raw.Items {
			if it.Mount == "" {
				it.Mount = raw.Mount
			}
			if it.Dir == "" {
				it.Dir = raw.Dir
			}
			job, err := s.downloads.Enqueue(it)
			if err != nil {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			created = append(created, job)
		}
		writeJSON(w, http.StatusCreated, map[string]any{"items": created})
		return
	}

	job, err := s.downloads.Enqueue(download.EnqueueRequest{
		URL:      raw.URL,
		Mount:    raw.Mount,
		Dir:      raw.Dir,
		Filename: raw.Filename,
		Mode:     raw.Mode,
		Headers:  raw.Headers,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, job)
}

func (s *Server) handlePauseDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.downloads.Pause(id)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleResumeDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	job, err := s.downloads.Resume(id)
	if err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleDeleteDownload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.downloads.Delete(id); err != nil {
		writeFSError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePauseAllDownloads(w http.ResponseWriter, r *http.Request) {
	s.downloads.PauseAll()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleClearDownloads(w http.ResponseWriter, r *http.Request) {
	n := s.downloads.ClearDone()
	writeJSON(w, http.StatusOK, map[string]int{"removed": n})
}
