package download

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"supersss/internal/config"
	"supersss/internal/events"
	"supersss/internal/fsops"
)

func setupDownloadEnv(t *testing.T, allowPrivate bool) (*Manager, string) {
	t.Helper()
	mountDir := filepath.Join(t.TempDir(), "gdrive")
	dataDir := filepath.Join(t.TempDir(), "data")
	tempDir := filepath.Join(t.TempDir(), "temp")
	for _, d := range []string{mountDir, dataDir, tempDir} {
		_ = os.MkdirAll(d, 0o755)
	}
	reg, err := fsops.NewMountRegistry([]config.MountConfig{{ID: "gdrive", Name: "GDrive", Path: mountDir}})
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	fsSvc := fsops.NewService(reg, 15*time.Second, tempDir, 5, hub)
	mgr, err := NewManager(fsSvc, dataDir, tempDir, 2, allowPrivate, hub)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mgr.Close)
	return mgr, mountDir
}

func waitForJob(t *testing.T, mgr *Manager, id string) Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range mgr.List() {
			if j.ID == id && (j.Status == StatusDone || j.Status == StatusFailed) {
				return j
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for download job %s", id)
	return Job{}
}

func TestDirectDownloadWithHeadersAndRange(t *testing.T) {
	content := bytes.Repeat([]byte("SuperSSS-Range-Test-"), 4096) // ~80 KB
	var gotReferer, gotCookie string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReferer = r.Header.Get("Referer")
		gotCookie = r.Header.Get("Cookie")
		http.ServeContent(w, r, "sample.bin", time.Now(), bytes.NewReader(content))
	}))
	defer ts.Close()

	mgr, mountDir := setupDownloadEnv(t, true)
	job, err := mgr.Enqueue(EnqueueRequest{
		URL:      ts.URL + "/files/sample.bin",
		Mount:    "gdrive",
		Dir:      "/Downloads",
		Filename: "sample.bin",
		Headers: map[string]string{
			"Referer": "https://example.org/watch",
			"Cookie":  "token=abc123",
		},
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	done := waitForJob(t, mgr, job.ID)
	if done.Status != StatusDone {
		t.Fatalf("expected done, got %s (err=%s)", done.Status, done.Error)
	}
	if gotReferer != "https://example.org/watch" || gotCookie != "token=abc123" {
		t.Fatalf("headers not forwarded: referer=%q cookie=%q", gotReferer, gotCookie)
	}

	saved, err := os.ReadFile(filepath.Join(mountDir, "Downloads", "sample.bin"))
	if err != nil {
		t.Fatalf("read saved file: %v", err)
	}
	if !bytes.Equal(saved, content) {
		t.Fatalf("downloaded bytes mismatch: got %d want %d", len(saved), len(content))
	}
}

func TestNativeHLSAES128Download(t *testing.T) {
	aesKey := []byte("0123456789abcdef") // 16-byte AES-128 key
	seg0Plain := []byte("SEGMENT-ZERO-PAYLOAD-SUPERSSS-111111")
	seg1Plain := []byte("SEGMENT-ONE-PAYLOAD-SUPERSSS-2222222")

	encryptSeg := func(plain []byte, seq uint64) []byte {
		block, _ := aes.NewCipher(aesKey)
		pad := aes.BlockSize - (len(plain) % aes.BlockSize)
		padded := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
		iv := make([]byte, 16)
		iv[15] = byte(seq)
		out := make([]byte, len(padded))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
		return out
	}

	seg0Enc := encryptSeg(seg0Plain, 0)
	seg1Enc := encryptSeg(seg1Plain, 1)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/master.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=500000\nlow.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=2500000\nhigh.m3u8\n")
		case "/high.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n#EXTINF:4.0,\nseg0.ts\n#EXTINF:4.0,\nseg1.ts\n#EXT-X-ENDLIST\n")
		case "/key.bin":
			w.Write(aesKey)
		case "/seg0.ts":
			w.Write(seg0Enc)
		case "/seg1.ts":
			w.Write(seg1Enc)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	mgr, mountDir := setupDownloadEnv(t, true)
	// Force pure-Go .ts path (no external ffmpeg remux needed in test)
	mgr.ffmpegPath = ""

	job, err := mgr.Enqueue(EnqueueRequest{
		URL:      ts.URL + "/master.m3u8",
		Mount:    "gdrive",
		Dir:      "/HLS",
		Filename: "movie",
		Mode:     "hls",
	})
	if err != nil {
		t.Fatalf("Enqueue HLS: %v", err)
	}
	done := waitForJob(t, mgr, job.ID)
	if done.Status != StatusDone {
		t.Fatalf("HLS job failed: status=%s err=%s", done.Status, done.Error)
	}

	// Verify decrypted concatenated bytes exist inside /HLS
	entries, err := os.ReadDir(filepath.Join(mountDir, "HLS"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 HLS output file, got %v err=%v", entries, err)
	}
	got, err := os.ReadFile(filepath.Join(mountDir, "HLS", entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte{}, seg0Plain...), seg1Plain...)
	if !bytes.Equal(got, want) {
		t.Fatalf("HLS decrypted bytes mismatch: got=%q want=%q", string(got), string(want))
	}
}

func TestSSRFGuardBlocksPrivateURL(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("secret-local"))
	}))
	defer ts.Close()

	mgr, _ := setupDownloadEnv(t, false)
	job, err := mgr.Enqueue(EnqueueRequest{
		URL:   ts.URL + "/secret",
		Mount: "gdrive",
		Dir:   "/Downloads",
	})
	if err != nil {
		// Synchronous rejection is also valid
		if !strings.Contains(strings.ToLower(err.Error()), "private") && !strings.Contains(strings.ToLower(err.Error()), "blocked") {
			t.Fatalf("unexpected sync error: %v", err)
		}
		return
	}
	done := waitForJob(t, mgr, job.ID)
	if done.Status != StatusFailed {
		t.Fatalf("expected SSRF guard to fail localhost download, got status=%s", done.Status)
	}
}
