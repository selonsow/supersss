package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"supersss/internal/download"
)

type rpcRequest struct {
	JSONRPC string            `json:"jsonrpc"`
	ID      any               `json:"id"`
	Method  string            `json:"method"`
	Params  []json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

// handleAria2RPC implements an Aria2 JSON-RPC 2.0 compatibility shim at POST /jsonrpc
// so third-party Aria2 browser extensions (Aria2 Explorer, Motrix, etc.) can send downloads straight to SuperSSS.
func (s *Server) handleAria2RPC(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 4*1024*1024))
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		writeError(w, http.StatusBadRequest, "empty rpc body")
		return
	}

	if strings.HasPrefix(trimmed, "[") {
		var batch []rpcRequest
		if err := json.Unmarshal([]byte(trimmed), &batch); err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
			return
		}
		resps := make([]rpcResponse, len(batch))
		for i, req := range batch {
			resps[i] = s.execAria2Call(req)
		}
		writeJSON(w, http.StatusOK, resps)
		return
	}

	var req rpcRequest
	if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}
	writeJSON(w, http.StatusOK, s.execAria2Call(req))
}

func (s *Server) execAria2Call(req rpcRequest) rpcResponse {
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}

	// Authenticate using Aria2's standard first param "token:<api_key>"
	params := req.Params
	var token string
	if len(params) > 0 {
		var firstStr string
		if err := json.Unmarshal(params[0], &firstStr); err == nil && strings.HasPrefix(firstStr, "token:") {
			token = strings.TrimPrefix(firstStr, "token:")
			params = params[1:]
		}
	}
	if _, ok := s.apiKeys.Validate(token); !ok {
		resp.Error = &rpcError{Code: 1, Message: "Unauthorized (provide SuperSSS API key as RPC secret token)"}
		return resp
	}

	switch req.Method {
	case "aria2.getVersion":
		resp.Result = map[string]any{
			"version":         "1.37.0-supersss",
			"enabledFeatures": []string{"HTTPS", "SuperSSS-FUSE", "HLS"},
		}
	case "aria2.getGlobalStat":
		jobs := s.downloads.List()
		var active, waiting, stopped int
		var speed int64
		for _, j := range jobs {
			switch j.Status {
			case download.StatusDownloading, download.StatusSyncing:
				active++
				speed += j.Speed
			case download.StatusQueued, download.StatusPaused:
				waiting++
			default:
				stopped++
			}
		}
		resp.Result = map[string]string{
			"downloadSpeed": strconv.FormatInt(speed, 10),
			"uploadSpeed":   "0",
			"numActive":     strconv.Itoa(active),
			"numWaiting":    strconv.Itoa(waiting),
			"numStopped":    strconv.Itoa(stopped),
		}
	case "aria2.addUri":
		if len(params) < 1 {
			resp.Error = &rpcError{Code: -32602, Message: "missing uris param"}
			return resp
		}
		var uris []string
		if err := json.Unmarshal(params[0], &uris); err != nil || len(uris) == 0 {
			resp.Error = &rpcError{Code: -32602, Message: "invalid uris array"}
			return resp
		}
		enq := download.EnqueueRequest{
			URL:     uris[0],
			Headers: make(map[string]string),
		}
		if len(params) >= 2 {
			var opts map[string]any
			if err := json.Unmarshal(params[1], &opts); err == nil {
				if dir, ok := opts["dir"].(string); ok && dir != "" {
					enq.Dir = dir
				}
				if out, ok := opts["out"].(string); ok && out != "" {
					enq.Filename = out
				}
				if ref, ok := opts["referer"].(string); ok && ref != "" {
					enq.Headers["Referer"] = ref
				}
				if ua, ok := opts["user-agent"].(string); ok && ua != "" {
					enq.Headers["User-Agent"] = ua
				}
				// Aria2 passes headers as array of "Name: Value" strings or single string
				if rawHdrs, ok := opts["header"]; ok {
					switch v := rawHdrs.(type) {
					case string:
						parseColonHeader(v, enq.Headers)
					case []any:
						for _, elem := range v {
							if s, ok := elem.(string); ok {
								parseColonHeader(s, enq.Headers)
							}
						}
					}
				}
			}
		}
		job, err := s.downloads.Enqueue(enq)
		if err != nil {
			resp.Error = &rpcError{Code: 1, Message: err.Error()}
			return resp
		}
		resp.Result = job.ID
	case "aria2.tellActive":
		resp.Result = filterAria2Jobs(s.downloads.List(), download.StatusDownloading, download.StatusSyncing)
	case "aria2.tellWaiting":
		resp.Result = filterAria2Jobs(s.downloads.List(), download.StatusQueued, download.StatusPaused)
	case "aria2.tellStopped":
		resp.Result = filterAria2Jobs(s.downloads.List(), download.StatusDone, download.StatusFailed)
	case "aria2.tellStatus":
		var gid string
		if len(params) > 0 {
			_ = json.Unmarshal(params[0], &gid)
		}
		j, ok := s.downloads.Get(gid)
		if !ok {
			resp.Error = &rpcError{Code: 1, Message: "GID not found"}
			return resp
		}
		resp.Result = jobToAria2Status(j)
	case "aria2.pause", "aria2.forcePause":
		var gid string
		if len(params) > 0 {
			_ = json.Unmarshal(params[0], &gid)
		}
		if _, err := s.downloads.Pause(gid); err != nil {
			resp.Error = &rpcError{Code: 1, Message: err.Error()}
			return resp
		}
		resp.Result = gid
	case "aria2.unpause":
		var gid string
		if len(params) > 0 {
			_ = json.Unmarshal(params[0], &gid)
		}
		if _, err := s.downloads.Resume(gid); err != nil {
			resp.Error = &rpcError{Code: 1, Message: err.Error()}
			return resp
		}
		resp.Result = gid
	case "aria2.remove", "aria2.forceRemove", "aria2.removeDownloadResult":
		var gid string
		if len(params) > 0 {
			_ = json.Unmarshal(params[0], &gid)
		}
		if err := s.downloads.Delete(gid); err != nil {
			resp.Error = &rpcError{Code: 1, Message: err.Error()}
			return resp
		}
		resp.Result = gid
	default:
		resp.Error = &rpcError{Code: -32601, Message: fmt.Sprintf("method %s not supported", req.Method)}
	}
	return resp
}

func parseColonHeader(line string, dst map[string]string) {
	if idx := strings.IndexByte(line, ':'); idx > 0 {
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		if k != "" && v != "" {
			dst[k] = v
		}
	}
}

func filterAria2Jobs(all []download.Job, statuses ...string) []map[string]any {
	want := make(map[string]bool, len(statuses))
	for _, st := range statuses {
		want[st] = true
	}
	out := make([]map[string]any, 0)
	for _, j := range all {
		if want[j.Status] {
			out = append(out, jobToAria2Status(j))
		}
	}
	return out
}

func jobToAria2Status(j download.Job) map[string]any {
	status := "waiting"
	switch j.Status {
	case download.StatusDownloading, download.StatusSyncing:
		status = "active"
	case download.StatusPaused:
		status = "paused"
	case download.StatusDone:
		status = "complete"
	case download.StatusFailed:
		status = "error"
	}
	return map[string]any{
		"gid":             j.ID,
		"status":          status,
		"totalLength":     strconv.FormatInt(j.TotalSize, 10),
		"completedLength": strconv.FormatInt(j.Downloaded, 10),
		"downloadSpeed":   strconv.FormatInt(j.Speed, 10),
		"dir":             j.Dir,
		"errorMessage":    j.Error,
		"files": []map[string]any{
			{
				"index": "1",
				"path":  j.Filename,
				"uris":  []map[string]string{{"uri": j.URL, "status": "used"}},
			},
		},
	}
}
