package server

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"supersss/extensions"
	"supersss/internal/auth"
	"supersss/internal/config"
	"supersss/internal/download"
	"supersss/internal/events"
	"supersss/internal/fsops"
	"supersss/internal/share"
	"supersss/internal/upload"
	"supersss/web"
)

func startTestServer(t *testing.T) (*httptest.Server, *http.Client, string, string) {
	t.Helper()
	base := t.TempDir()
	m1 := filepath.Join(base, "gdrive")
	m2 := filepath.Join(base, "media")
	dataDir := filepath.Join(base, "data")
	tempDir := filepath.Join(base, "temp")
	for _, d := range []string{m1, m2, dataDir, tempDir} {
		_ = os.MkdirAll(d, 0o755)
	}

	// Seed sample files
	_ = os.WriteFile(filepath.Join(m1, "clip.mp4"), []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"), 0o644)
	_ = os.WriteFile(filepath.Join(m1, "clip.srt"), []byte("1\n00:00:00,500 --> 00:00:02,000\nHello Subtitle\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(m1, "Inbox"), 0o755)

	cfg := &config.Config{
		ListenAddr: ":0",
		Mounts: []config.MountConfig{
			{ID: "gdrive", Name: "GDrive", Path: m1},
			{ID: "media", Name: "Media", Path: m2},
		},
		DataDir:          dataDir,
		TempDir:          tempDir,
		Username:         "admin",
		Password:         "testpass",
		CORSOrigins:      []string{"chrome-extension://*"},
		CacheTTL:         15 * time.Second,
		ChunkSizeBytes:   64 * 1024,
		MaxSearchDepth:   5,
		MaxDownloads:     2,
		AllowPrivateURLs: true,
		SecureCookie:     "false",
		SessionTTL:       time.Hour,
	}

	hub := events.NewHub()
	sessions, err := auth.NewSessionManager(cfg.DataDir, cfg.Username, cfg.Password, "", cfg.SessionTTL, cfg.SecureCookie)
	if err != nil {
		t.Fatal(err)
	}
	apiKeys, err := auth.NewAPIKeyStore(cfg.DataDir, "")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := fsops.NewMountRegistry(cfg.Mounts)
	if err != nil {
		t.Fatal(err)
	}
	fsSvc := fsops.NewService(reg, cfg.CacheTTL, cfg.TempDir, cfg.MaxSearchDepth, hub)
	upMgr, err := upload.NewManager(fsSvc, cfg.TempDir, cfg.ChunkSizeBytes, hub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(upMgr.Close)
	dlMgr, err := download.NewManager(fsSvc, cfg.DataDir, cfg.TempDir, cfg.MaxDownloads, cfg.AllowPrivateURLs, hub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dlMgr.Close)
	shareStore, err := share.NewStore(cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}

	webFS, err := web.StaticFS()
	if err != nil {
		t.Fatal(err)
	}
	extFS, err := extensions.BrowserFS()
	if err != nil {
		t.Fatal(err)
	}

	srv := New(Deps{
		Cfg:         cfg,
		Sessions:    sessions,
		APIKeys:     apiKeys,
		FS:          fsSvc,
		Uploads:     upMgr,
		Downloads:   dlMgr,
		Shares:      shareStore,
		Hub:         hub,
		WebFS:       webFS,
		ExtensionFS: extFS,
	})

	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)

	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar}
	return ts, client, m1, m2
}

func doJSON(t *testing.T, client *http.Client, method, url string, body any, headers map[string]string) (*http.Response, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("X-Requested-With", "SuperSSS")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

func TestEndToEndServerFlows(t *testing.T) {
	ts, client, m1, _ := startTestServer(t)

	// 1. Login
	resp, body := doJSON(t, client, http.MethodPost, ts.URL+"/api/auth/login", map[string]string{
		"username": "admin",
		"password": "testpass",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %d %s", resp.StatusCode, string(body))
	}

	// 2. Mounts & Range 206 Streaming
	resp, body = doJSON(t, client, http.MethodGet, ts.URL+"/api/mounts", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"gdrive"`) || !strings.Contains(string(body), `"media"`) {
		t.Fatalf("mounts unexpected: %d %s", resp.StatusCode, string(body))
	}

	rangeReq, _ := http.NewRequest(http.MethodGet, ts.URL+"/api/file/raw?mount=gdrive&path=/clip.mp4", nil)
	rangeReq.Header.Set("Range", "bytes=0-9")
	rangeResp, err := client.Do(rangeReq)
	if err != nil {
		t.Fatal(err)
	}
	rangeBytes, _ := io.ReadAll(rangeResp.Body)
	rangeResp.Body.Close()
	if rangeResp.StatusCode != http.StatusPartialContent || string(rangeBytes) != "0123456789" {
		t.Fatalf("Range 206 failed: status=%d body=%q", rangeResp.StatusCode, string(rangeBytes))
	}

	// 3. Subtitle (.srt -> WebVTT)
	resp, body = doJSON(t, client, http.MethodGet, ts.URL+"/api/file/subtitle?mount=gdrive&path=/clip.mp4", nil, nil)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(string(body), "WEBVTT") {
		t.Fatalf("subtitle conversion failed: status=%d body=%q", resp.StatusCode, string(body))
	}

	// 4. Signed VLC Stream URL (no cookie!)
	resp, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/file/stream-url", map[string]string{
		"mount": "gdrive",
		"path":  "/clip.mp4",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create stream-url failed: %d %s", resp.StatusCode, string(body))
	}
	var streamOut struct {
		URL string `json:"url"`
	}
	_ = json.Unmarshal(body, &streamOut)
	noCookieClient := &http.Client{}
	vlcReq, _ := http.NewRequest(http.MethodGet, streamOut.URL, nil)
	vlcReq.Header.Set("Range", "bytes=10-15")
	vlcResp, err := noCookieClient.Do(vlcReq)
	if err != nil {
		t.Fatal(err)
	}
	vlcBytes, _ := io.ReadAll(vlcResp.Body)
	vlcResp.Body.Close()
	if vlcResp.StatusCode != http.StatusPartialContent || string(vlcBytes) != "ABCDEF" {
		t.Fatalf("signed stream failed: status=%d body=%q", vlcResp.StatusCode, string(vlcBytes))
	}

	// 5. Built-in Browser Grabber Extension (.zip) download
	extResp, err := client.Get(ts.URL + "/api/extension/download")
	if err != nil {
		t.Fatal(err)
	}
	extZipBytes, _ := io.ReadAll(extResp.Body)
	extResp.Body.Close()
	if extResp.StatusCode != http.StatusOK {
		t.Fatalf("extension download failed: %d", extResp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(extZipBytes), int64(len(extZipBytes)))
	if err != nil {
		t.Fatalf("invalid extension zip: %v", err)
	}
	foundFiles := map[string]bool{}
	for _, f := range zr.File {
		foundFiles[f.Name] = true
	}
	for _, want := range []string{
		"supersss-grabber/manifest.json",
		"supersss-grabber/background.js",
		"supersss-grabber/popup.html",
		"supersss-grabber/icons/icon128.png",
	} {
		if !foundFiles[want] {
			t.Fatalf("extension zip missing %s (have: %v)", want, foundFiles)
		}
	}

	// 6. API Key -> Bearer Batch Download + Aria2 JSON-RPC
	resp, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/apikeys", map[string]string{
		"name":  "Test Grabber",
		"scope": "downloads:write",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create api key failed: %d %s", resp.StatusCode, string(body))
	}
	var keyOut struct {
		Key string `json:"key"`
	}
	_ = json.Unmarshal(body, &keyOut)

	fileSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("remote-file-ok"))
	}))
	defer fileSrv.Close()

	// Batch enqueue using Bearer key (simulating Browser Grabber!)
	resp, body = doJSON(t, noCookieClient, http.MethodPost, ts.URL+"/api/downloads", map[string]any{
		"mount": "gdrive",
		"dir":   "/Grabbed",
		"items": []map[string]any{
			{"url": fileSrv.URL + "/one.txt", "filename": "one.txt"},
		},
	}, map[string]string{"Authorization": "Bearer " + keyOut.Key})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("bearer batch download failed: %d %s", resp.StatusCode, string(body))
	}

	// Aria2 JSON-RPC addUri
	resp, body = doJSON(t, noCookieClient, http.MethodPost, ts.URL+"/jsonrpc", map[string]any{
		"jsonrpc": "2.0",
		"id":      "1",
		"method":  "aria2.addUri",
		"params": []any{
			"token:" + keyOut.Key,
			[]string{fileSrv.URL + "/aria.txt"},
			map[string]any{"dir": "/AriaOut", "out": "aria.txt"},
		},
	}, nil)
	if resp.StatusCode != http.StatusOK || strings.Contains(string(body), `"error"`) {
		t.Fatalf("aria2 jsonrpc failed: %d %s", resp.StatusCode, string(body))
	}

	// Wait briefly for both downloads to land
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, e1 := os.Stat(filepath.Join(m1, "Grabbed", "one.txt"))
		_, e2 := os.Stat(filepath.Join(m1, "AriaOut", "aria.txt"))
		if e1 == nil && e2 == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(m1, "Grabbed", "one.txt")); err != nil {
		t.Fatalf("grabbed file did not commit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m1, "AriaOut", "aria.txt")); err != nil {
		t.Fatalf("aria2 file did not commit: %v", err)
	}

	// 7. Public Share Link (/s/) & Drop-Box (/drop/)
	resp, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/shares", map[string]any{
		"kind":  "share",
		"mount": "gdrive",
		"path":  "/clip.mp4",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create share failed: %d %s", resp.StatusCode, string(body))
	}
	var shOut struct {
		Link struct {
			Token string `json:"token"`
		} `json:"link"`
	}
	_ = json.Unmarshal(body, &shOut)
	pubDl, err := noCookieClient.Get(ts.URL + "/api/public/shares/" + shOut.Link.Token + "/download")
	if err != nil {
		t.Fatal(err)
	}
	pubBytes, _ := io.ReadAll(pubDl.Body)
	pubDl.Body.Close()
	if pubDl.StatusCode != http.StatusOK || !strings.HasPrefix(string(pubBytes), "0123456789") {
		t.Fatalf("public share download failed: %d", pubDl.StatusCode)
	}

	// Drop-Box guest upload
	resp, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/shares", map[string]any{
		"kind":  "dropbox",
		"mount": "gdrive",
		"path":  "/Inbox",
	}, nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create dropbox failed: %d %s", resp.StatusCode, string(body))
	}
	var dbOut struct {
		Link struct {
			Token string `json:"token"`
		} `json:"link"`
	}
	_ = json.Unmarshal(body, &dbOut)

	guestPayload := []byte("guest-upload-payload")
	resp, body = doJSON(t, noCookieClient, http.MethodPost, ts.URL+"/api/public/drop/"+dbOut.Link.Token+"/uploads/init", map[string]any{
		"filename": "guest.txt",
		"size":     len(guestPayload),
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("dropbox init failed: %d %s", resp.StatusCode, string(body))
	}
	var upInit struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &upInit)
	putReq, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/public/drop/"+dbOut.Link.Token+"/uploads/"+upInit.ID+"/chunk?index=0", bytes.NewReader(guestPayload))
	putResp, err := noCookieClient.Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("dropbox chunk failed: resp=%v err=%v", putResp, err)
	}
	putResp.Body.Close()
	resp, body = doJSON(t, noCookieClient, http.MethodPost, ts.URL+"/api/public/drop/"+dbOut.Link.Token+"/uploads/"+upInit.ID+"/complete", nil, nil)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("dropbox complete failed: %d %s", resp.StatusCode, string(body))
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(filepath.Join(m1, "Inbox", "guest.txt")); err == nil && string(b) == string(guestPayload) {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if b, err := os.ReadFile(filepath.Join(m1, "Inbox", "guest.txt")); err != nil || string(b) != string(guestPayload) {
		t.Fatalf("dropbox guest file not committed: %q err=%v", string(b), err)
	}

	// 8. Real-Time SSE (/api/events)
	sseResp, err := noCookieClient.Get(ts.URL + "/api/events?api_key=" + keyOut.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(sseResp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE failed: status=%d ct=%s", sseResp.StatusCode, sseResp.Header.Get("Content-Type"))
	}
	line, err := bufio.NewReader(sseResp.Body).ReadString('\n')
	if err != nil || !strings.Contains(line, "event: ready") {
		t.Fatalf("expected SSE ready event, got %q err=%v", line, err)
	}
}
