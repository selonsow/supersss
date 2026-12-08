package share

import (
	"testing"
)

func TestShareAndDropboxStore(t *testing.T) {
	dir := t.TempDir()
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	// 1. Read-only share with passcode & maxDownloads=1
	sh, err := st.Create(CreateRequest{
		Kind:         KindShare,
		Mount:        "gdrive",
		Path:         "/Docs/guide.pdf",
		ExpiresIn:    "24h",
		Password:     "pin123",
		MaxDownloads: 1,
	}, false)
	if err != nil {
		t.Fatalf("Create share: %v", err)
	}
	if !sh.HasPassword || sh.PasswordHash != "" {
		t.Fatalf("expected HasPassword=true and scrubbed PasswordHash in public return")
	}

	got, ok := st.GetByToken(sh.Token)
	if !ok {
		t.Fatalf("GetByToken failed")
	}
	if !got.VerifyPasscode("pin123") || got.VerifyPasscode("wrong") {
		t.Fatalf("VerifyPasscode unexpected")
	}
	if err := st.IncrementDownloads(sh.Token); err != nil {
		t.Fatalf("IncrementDownloads 1: %v", err)
	}
	if err := st.IncrementDownloads(sh.Token); err == nil {
		t.Fatalf("expected maxDownloads=1 limit error on 2nd download")
	}

	// 2. Drop-Box requires a directory
	if _, err := st.Create(CreateRequest{Kind: KindDropbox, Mount: "gdrive", Path: "/file.txt"}, false); err == nil {
		t.Fatalf("expected dropbox on file to fail")
	}
	db, err := st.Create(CreateRequest{
		Kind:        KindDropbox,
		Mount:       "gdrive",
		Path:        "/Inbox",
		Label:       "Client Uploads",
		ExpiresIn:   "7d",
		MaxUploads:  2,
		MaxFileSize: 1024 * 1024,
	}, true)
	if err != nil {
		t.Fatalf("Create dropbox: %v", err)
	}
	if err := st.IncrementUploads(db.Token); err != nil {
		t.Fatalf("IncrementUploads: %v", err)
	}

	// Persistence reload
	st2, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	if len(st2.List("")) != 2 || len(st2.List(KindDropbox)) != 1 {
		t.Fatalf("persisted list count mismatch")
	}
	if err := st2.Revoke(sh.ID); err != nil {
		t.Fatalf("Revoke: %v", err)
	}
	if _, ok := st2.GetByToken(sh.Token); ok {
		t.Fatalf("revoked link still accessible")
	}
}
