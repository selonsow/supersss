package fsops

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// TrashItem represents a soft-deleted entry stored inside <mount>/.supersss-trash/<id>.
type TrashItem struct {
	ID           string    `json:"id"`
	Mount        string    `json:"mount"`
	Name         string    `json:"name"`
	OriginalPath string    `json:"originalPath"`
	IsDir        bool      `json:"isDir"`
	Size         int64     `json:"size"`
	DeletedAt    time.Time `json:"deletedAt"`
}

func trashRoot(m *Mount) string {
	return filepath.Join(m.RootPath, TrashDirName)
}

// MoveToTrash soft-deletes a file or folder by moving it into the mount's .supersss-trash directory.
func (s *Service) MoveToTrash(mountID, vpath string) (TrashItem, error) {
	m, cleanV, srcAbs, err := s.Mounts.Resolve(mountID, vpath)
	if err != nil {
		return TrashItem{}, err
	}
	if cleanV == "/" {
		return TrashItem{}, ErrForbiddenTarget
	}
	info, err := os.Stat(srcAbs)
	if err != nil {
		return TrashItem{}, err
	}

	idBuf := make([]byte, 8)
	if _, err := rand.Read(idBuf); err != nil {
		return TrashItem{}, err
	}
	id := hex.EncodeToString(idBuf)
	itemDir := filepath.Join(trashRoot(m), id)
	if err := os.MkdirAll(itemDir, 0o755); err != nil {
		return TrashItem{}, err
	}

	payloadPath := filepath.Join(itemDir, "payload")
	if err := os.Rename(srcAbs, payloadPath); err != nil {
		if copyErr := copyRecursive(srcAbs, payloadPath); copyErr != nil {
			_ = os.RemoveAll(itemDir)
			return TrashItem{}, copyErr
		}
		if rmErr := os.RemoveAll(srcAbs); rmErr != nil {
			_ = os.RemoveAll(itemDir)
			return TrashItem{}, rmErr
		}
	}

	size := info.Size()
	if info.IsDir() {
		size = 0
	}
	meta := TrashItem{
		ID:           id,
		Mount:        m.ID,
		Name:         path.Base(cleanV),
		OriginalPath: cleanV,
		IsDir:        info.IsDir(),
		Size:         size,
		DeletedAt:    time.Now().UTC(),
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return TrashItem{}, err
	}
	if err := os.WriteFile(filepath.Join(itemDir, "meta.json"), metaBytes, 0o644); err != nil {
		return TrashItem{}, err
	}

	s.Cache.Invalidate(m.ID, path.Dir(cleanV))
	s.Cache.Invalidate(m.ID, cleanV)
	s.publishFSChanged(m.ID, path.Dir(cleanV))
	return meta, nil
}

// ListTrash lists all soft-deleted items for a mount (or across all mounts if mountID == "").
func (s *Service) ListTrash(mountID string) ([]TrashItem, error) {
	var targetMounts []*Mount
	if strings.TrimSpace(mountID) == "" {
		targetMounts = s.Mounts.List()
	} else {
		m, err := s.Mounts.Get(mountID)
		if err != nil {
			return nil, err
		}
		targetMounts = []*Mount{m}
	}

	out := make([]TrashItem, 0)
	for _, m := range targetMounts {
		entries, err := os.ReadDir(trashRoot(m))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			continue
		}
		for _, de := range entries {
			if !de.IsDir() {
				continue
			}
			metaPath := filepath.Join(trashRoot(m), de.Name(), "meta.json")
			raw, rerr := os.ReadFile(metaPath)
			if rerr != nil {
				continue
			}
			var item TrashItem
			if jerr := json.Unmarshal(raw, &item); jerr != nil {
				continue
			}
			item.Mount = m.ID
			item.ID = de.Name()
			out = append(out, item)
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].DeletedAt.After(out[j].DeletedAt)
	})
	return out, nil
}

// RestoreTrashItem restores a trashed item to its original path (or auto-suffixed if occupied).
func (s *Service) RestoreTrashItem(mountID, id string) (FileEntry, error) {
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return FileEntry{}, errors.New("invalid trash id")
	}
	m, err := s.Mounts.Get(mountID)
	if err != nil {
		return FileEntry{}, err
	}
	itemDir := filepath.Join(trashRoot(m), id)
	raw, err := os.ReadFile(filepath.Join(itemDir, "meta.json"))
	if err != nil {
		return FileEntry{}, err
	}
	var item TrashItem
	if err := json.Unmarshal(raw, &item); err != nil {
		return FileEntry{}, err
	}

	dstV := CleanVirtualPath(item.OriginalPath)
	parentV := path.Dir(dstV)
	_, _, parentAbs, err := s.Mounts.Resolve(m.ID, parentV)
	if err != nil {
		return FileEntry{}, err
	}
	if err := os.MkdirAll(parentAbs, 0o755); err != nil {
		return FileEntry{}, err
	}
	_, _, dstAbs, err := s.Mounts.Resolve(m.ID, dstV)
	if err != nil {
		return FileEntry{}, err
	}
	if _, err := os.Stat(dstAbs); err == nil {
		dstAbs, dstV = uniquePath(parentAbs, parentV, path.Base(dstV))
	}

	payloadPath := filepath.Join(itemDir, "payload")
	if err := os.Rename(payloadPath, dstAbs); err != nil {
		if copyErr := copyRecursive(payloadPath, dstAbs); copyErr != nil {
			return FileEntry{}, copyErr
		}
	}
	_ = os.RemoveAll(itemDir)

	s.Cache.Invalidate(m.ID, parentV)
	s.publishFSChanged(m.ID, parentV)
	ent, _, err := s.Stat(m.ID, dstV)
	return ent, err
}

// DeleteTrashItem permanently deletes a single item from Trash.
func (s *Service) DeleteTrashItem(mountID, id string) error {
	if id == "" || strings.ContainsAny(id, "/\\.") {
		return errors.New("invalid trash id")
	}
	m, err := s.Mounts.Get(mountID)
	if err != nil {
		return err
	}
	itemDir := filepath.Join(trashRoot(m), id)
	if _, err := os.Stat(itemDir); err != nil {
		return err
	}
	return os.RemoveAll(itemDir)
}

// EmptyTrash permanently deletes all items in Trash for mountID (or all mounts if empty).
func (s *Service) EmptyTrash(mountID string) error {
	var targetMounts []*Mount
	if strings.TrimSpace(mountID) == "" {
		targetMounts = s.Mounts.List()
	} else {
		m, err := s.Mounts.Get(mountID)
		if err != nil {
			return err
		}
		targetMounts = []*Mount{m}
	}
	for _, m := range targetMounts {
		if err := os.RemoveAll(trashRoot(m)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
