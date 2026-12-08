package fsops

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"supersss/internal/config"
)

func setupTestFS(t *testing.T) (*Service, string, string) {
	t.Helper()
	m1 := filepath.Join(t.TempDir(), "gdrive")
	m2 := filepath.Join(t.TempDir(), "media")
	tmp := filepath.Join(t.TempDir(), "staging")
	for _, d := range []string{m1, m2, tmp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	reg, err := NewMountRegistry([]config.MountConfig{
		{ID: "gdrive", Name: "GDrive", Path: m1},
		{ID: "media", Name: "Media", Path: m2},
	})
	if err != nil {
		t.Fatalf("NewMountRegistry: %v", err)
	}
	svc := NewService(reg, 15*time.Second, tmp, 5, nil)
	return svc, m1, m2
}

func TestMultiMountJailAndCRUD(t *testing.T) {
	svc, m1, m2 := setupTestFS(t)

	// Path traversal attempt is safely jailed or rejected
	_, cv, abs, err := svc.Mounts.Resolve("gdrive", "/../../etc/passwd")
	if err == nil {
		// CleanVirtualPath normalizes leading .. to /etc/passwd inside mount root, never outside m1!
		if !strings.HasPrefix(abs, m1) {
			t.Fatalf("path escaped mount root: cv=%s abs=%s root=%s", cv, abs, m1)
		}
	}

	// Mkdir + SaveText + Cache invalidation
	if _, err := svc.Mkdir("gdrive", "/", "Docs"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := svc.SaveText("gdrive", "/Docs/note.txt", []byte("hello supersss")); err != nil {
		t.Fatalf("SaveText: %v", err)
	}
	items, _, _, err := svc.ListDir("gdrive", "/Docs", false)
	if err != nil || len(items) != 1 || items[0].Name != "note.txt" {
		t.Fatalf("ListDir unexpected: items=%+v err=%v", items, err)
	}

	// Rename
	if _, err := svc.Rename("gdrive", "/Docs/note.txt", "readme.txt"); err != nil {
		t.Fatalf("Rename: %v", err)
	}

	// Cross-mount Copy & Move
	if _, err := svc.Copy("gdrive", "/Docs", "media", "/"); err != nil {
		t.Fatalf("Cross-mount Copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m2, "Docs", "readme.txt")); err != nil {
		t.Fatalf("copied file missing on media mount: %v", err)
	}
	// Anti-cycle check
	if _, err := svc.Copy("gdrive", "/Docs", "gdrive", "/Docs"); err != ErrCycleDetected {
		t.Fatalf("expected ErrCycleDetected, got %v", err)
	}
	if _, err := svc.Move("gdrive", "/Docs/readme.txt", "media", "/"); err != nil {
		t.Fatalf("Cross-mount Move: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m2, "readme.txt")); err != nil {
		t.Fatalf("moved file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m1, "Docs", "readme.txt")); !os.IsNotExist(err) {
		t.Fatalf("source file should be removed after Move")
	}

	// Search & StreamZip
	sr, err := svc.Search(context.Background(), "media", "/", "readme", 5, 50)
	if err != nil || len(sr.Items) < 2 {
		t.Fatalf("Search unexpected: %+v err=%v", sr, err)
	}
	var zipBuf bytes.Buffer
	if err := svc.StreamZip(context.Background(), "media", []string{"/Docs", "/readme.txt"}, &zipBuf); err != nil {
		t.Fatalf("StreamZip: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil || len(zr.File) != 2 {
		t.Fatalf("invalid streamed zip: count=%d err=%v", len(zr.File), err)
	}
}

func TestTrashAndRestore(t *testing.T) {
	svc, m1, _ := setupTestFS(t)

	if _, err := svc.Mkdir("gdrive", "/", "Work"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := svc.SaveText("gdrive", "/Work/report.txt", []byte("v1")); err != nil {
		t.Fatalf("SaveText: %v", err)
	}

	ti, err := svc.MoveToTrash("gdrive", "/Work/report.txt")
	if err != nil {
		t.Fatalf("MoveToTrash: %v", err)
	}
	if _, err := os.Stat(filepath.Join(m1, "Work", "report.txt")); !os.IsNotExist(err) {
		t.Fatalf("file still exists after MoveToTrash")
	}
	// .supersss-trash must be hidden from normal listing
	rootItems, _, _, _ := svc.ListDir("gdrive", "/", true)
	for _, it := range rootItems {
		if it.Name == TrashDirName {
			t.Fatalf(".supersss-trash leaked into directory listing")
		}
	}

	trashed, err := svc.ListTrash("gdrive")
	if err != nil || len(trashed) != 1 || trashed[0].ID != ti.ID {
		t.Fatalf("ListTrash mismatch: %+v err=%v", trashed, err)
	}

	// Delete parent dir, then restore -> should recreate parent dir cleanly!
	if err := svc.DeletePermanent("gdrive", "/Work"); err != nil {
		t.Fatalf("DeletePermanent: %v", err)
	}
	restored, err := svc.RestoreTrashItem("gdrive", ti.ID)
	if err != nil || restored.Path != "/Work/report.txt" {
		t.Fatalf("RestoreTrashItem failed: %+v err=%v", restored, err)
	}
	data, err := os.ReadFile(filepath.Join(m1, "Work", "report.txt"))
	if err != nil || string(data) != "v1" {
		t.Fatalf("restored content mismatch: %q err=%v", string(data), err)
	}

	// Trash again and EmptyTrash
	if _, err := svc.MoveToTrash("gdrive", "/Work/report.txt"); err != nil {
		t.Fatalf("MoveToTrash 2: %v", err)
	}
	if err := svc.EmptyTrash("gdrive"); err != nil {
		t.Fatalf("EmptyTrash: %v", err)
	}
	if after, _ := svc.ListTrash("gdrive"); len(after) != 0 {
		t.Fatalf("expected empty trash, got %d items", len(after))
	}
}

func TestExtractArchiveAndZipSlip(t *testing.T) {
	svc, m1, _ := setupTestFS(t)

	// 1. Valid ZIP
	zipPath := filepath.Join(m1, "bundle.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w1, _ := zw.Create("sub/hello.txt")
	_, _ = w1.Write([]byte("zip-content"))
	zw.Close()
	f.Close()

	res, err := svc.ExtractArchive(context.Background(), "gdrive", "/bundle.zip", "")
	if err != nil {
		t.Fatalf("ExtractArchive zip: %v", err)
	}
	if res.FilesCount != 1 || res.Destination != "/bundle" {
		t.Fatalf("unexpected zip extract result: %+v", res)
	}
	got, err := os.ReadFile(filepath.Join(m1, "bundle", "sub", "hello.txt"))
	if err != nil || string(got) != "zip-content" {
		t.Fatalf("extracted zip content mismatch: %q err=%v", string(got), err)
	}

	// 2. Malicious Zip-Slip archive must be rejected
	evilZip := filepath.Join(m1, "evil.zip")
	ef, _ := os.Create(evilZip)
	ezw := zip.NewWriter(ef)
	ew, _ := ezw.Create("../../pwned.txt")
	_, _ = ew.Write([]byte("nope"))
	ezw.Close()
	ef.Close()

	if _, err := svc.ExtractArchive(context.Background(), "gdrive", "/evil.zip", "/out"); err == nil {
		t.Fatalf("expected zip-slip archive to be rejected")
	}

	// 3. Valid .tar.gz archive
	tgzPath := filepath.Join(m1, "archive.tar.gz")
	tf, _ := os.Create(tgzPath)
	gw := gzip.NewWriter(tf)
	tw := tar.NewWriter(gw)
	payload := []byte("tar-gz-ok")
	_ = tw.WriteHeader(&tar.Header{Name: "nested/info.txt", Mode: 0o644, Size: int64(len(payload))})
	_, _ = tw.Write(payload)
	tw.Close()
	gw.Close()
	tf.Close()

	res2, err := svc.ExtractArchive(context.Background(), "gdrive", "/archive.tar.gz", "/extracted-tgz")
	if err != nil || res2.FilesCount != 1 {
		t.Fatalf("ExtractArchive tar.gz failed: %+v err=%v", res2, err)
	}
	got2, err := os.ReadFile(filepath.Join(m1, "extracted-tgz", "nested", "info.txt"))
	if err != nil || string(got2) != "tar-gz-ok" {
		t.Fatalf("extracted tar.gz content mismatch: %q err=%v", string(got2), err)
	}
}

func TestBatchRenameAndSubtitles(t *testing.T) {
	svc, m1, _ := setupTestFS(t)

	for _, name := range []string{"ep_a.mp4", "ep_b.mp4", "ep_c.mp4"} {
		if err := os.WriteFile(filepath.Join(m1, name), []byte("vid"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Dry-run preview with regex + numbering
	preview, err := svc.BatchRename(BatchRenameRequest{
		Mount:     "gdrive",
		Paths:     []string{"/ep_a.mp4", "/ep_b.mp4", "/ep_c.mp4"},
		Find:      `ep_[a-z]`,
		Replace:   "Episode",
		UseRegex:  true,
		Numbering: true,
		StartAt:   1,
		PadDigits: 2,
		KeepExt:   true,
		DryRun:    true,
	})
	if err != nil || preview.HasConflicts || preview.Applied {
		t.Fatalf("BatchRename dry-run unexpected: %+v err=%v", preview, err)
	}
	if preview.Items[0].NewName != "Episode_01.mp4" || preview.Items[2].NewName != "Episode_03.mp4" {
		t.Fatalf("unexpected dry-run names: %+v", preview.Items)
	}

	// Conflict detection: all rename to same name without numbering
	conflict, err := svc.BatchRename(BatchRenameRequest{
		Mount:   "gdrive",
		Paths:   []string{"/ep_a.mp4", "/ep_b.mp4"},
		Find:    `ep_[a-z]`,
		Replace: "Same",
		UseRegex: true,
		KeepExt: true,
		DryRun:  true,
	})
	if err != nil || !conflict.HasConflicts {
		t.Fatalf("expected conflict detection, got %+v err=%v", conflict, err)
	}

	// Apply valid batch rename
	applied, err := svc.BatchRename(BatchRenameRequest{
		Mount:     "gdrive",
		Paths:     []string{"/ep_a.mp4", "/ep_b.mp4", "/ep_c.mp4"},
		Find:      `ep_[a-z]`,
		Replace:   "Episode",
		UseRegex:  true,
		Numbering: true,
		StartAt:   1,
		PadDigits: 2,
		KeepExt:   true,
		DryRun:    false,
	})
	if err != nil || !applied.Applied {
		t.Fatalf("BatchRename apply failed: %+v err=%v", applied, err)
	}
	if _, err := os.Stat(filepath.Join(m1, "Episode_01.mp4")); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}

	// Sibling SRT detection & SRT->VTT conversion
	srt := "\uFEFF1\r\n00:00:01,250 --> 00:00:04,500\r\nHalo SuperSSS!\r\n"
	if err := os.WriteFile(filepath.Join(m1, "Episode_01.srt"), []byte(srt), 0o644); err != nil {
		t.Fatal(err)
	}
	subV, _, isSRT, found := svc.FindSiblingSubtitle("gdrive", "/Episode_01.mp4")
	if !found || !isSRT || subV != "/Episode_01.srt" {
		t.Fatalf("FindSiblingSubtitle unexpected: v=%s isSRT=%v found=%v", subV, isSRT, found)
	}
	vtt := ConvertSRTtoVTT(strings.NewReader(srt))
	if !strings.HasPrefix(vtt, "WEBVTT\n\n") || !strings.Contains(vtt, "00:00:01.250 --> 00:00:04.500") {
		t.Fatalf("ConvertSRTtoVTT unexpected output:\n%s", vtt)
	}
}
