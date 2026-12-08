package upload

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"supersss/internal/config"
	"supersss/internal/events"
	"supersss/internal/fsops"
)

func TestChunkedParallelUploadResumeAndCommit(t *testing.T) {
	mountDir := filepath.Join(t.TempDir(), "gdrive")
	stageDir := filepath.Join(t.TempDir(), "staging")
	_ = os.MkdirAll(mountDir, 0o755)
	_ = os.MkdirAll(stageDir, 0o755)

	reg, err := fsops.NewMountRegistry([]config.MountConfig{{ID: "gdrive", Name: "GDrive", Path: mountDir}})
	if err != nil {
		t.Fatal(err)
	}
	hub := events.NewHub()
	fsSvc := fsops.NewService(reg, 15*time.Second, stageDir, 5, hub)

	const chunkSize int64 = 64 * 1024
	mgr, err := NewManager(fsSvc, stageDir, chunkSize, hub)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	// 200 KB random file -> 4 chunks (64k, 64k, 64k, 8k)
	payload := make([]byte, 200*1024)
	if _, err := rand.Read(payload); err != nil {
		t.Fatal(err)
	}

	req := InitRequest{
		Mount:        "gdrive",
		Dir:          "/Uploads",
		Filename:     "video.bin",
		Size:         int64(len(payload)),
		LastModified: 1733640000000,
		ChunkSize:    chunkSize,
	}
	sess, err := mgr.Init(req, "")
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if sess.TotalChunks != 4 {
		t.Fatalf("expected 4 chunks, got %d", sess.TotalChunks)
	}

	// Upload chunk 0 & chunk 2 first (out-of-order)
	if _, err := mgr.WriteChunk(sess.ID, 2, bytes.NewReader(payload[2*chunkSize:3*chunkSize]), ""); err != nil {
		t.Fatalf("WriteChunk 2: %v", err)
	}
	if _, err := mgr.WriteChunk(sess.ID, 0, bytes.NewReader(payload[0:chunkSize]), ""); err != nil {
		t.Fatalf("WriteChunk 0: %v", err)
	}

	// Resume check via identical fingerprint
	resumed, err := mgr.Init(req, "")
	if err != nil {
		t.Fatalf("Resume Init: %v", err)
	}
	if resumed.ID != sess.ID || len(resumed.CompletedChunks) != 2 {
		t.Fatalf("expected resumed session %s with 2 chunks, got id=%s chunks=%v", sess.ID, resumed.ID, resumed.CompletedChunks)
	}

	// Upload remaining chunks 1 & 3 concurrently
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, idx := range []int{1, 3} {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			start := int64(i) * chunkSize
			end := start + chunkSize
			if end > int64(len(payload)) {
				end = int64(len(payload))
			}
			_, werr := mgr.WriteChunk(sess.ID, i, bytes.NewReader(payload[start:end]), "")
			if werr != nil {
				errs <- werr
			}
		}(idx)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent chunk write failed: %v", e)
	}

	doneCh := make(chan Session, 1)
	if _, err := mgr.Complete(sess.ID, "", func(s Session) { doneCh <- s }); err != nil {
		t.Fatalf("Complete: %v", err)
	}

	select {
	case finished := <-doneCh:
		if finished.State != StateDone {
			t.Fatalf("expected done state, got %s (err=%s)", finished.State, finished.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for async upload commit")
	}

	got, err := os.ReadFile(filepath.Join(mountDir, "Uploads", "video.bin"))
	if err != nil {
		t.Fatalf("read committed file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("committed file bytes mismatch: len=%d want=%d", len(got), len(payload))
	}
}
