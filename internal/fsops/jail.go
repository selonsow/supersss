package fsops

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"supersss/internal/config"
)

const TrashDirName = ".supersss-trash"

var (
	ErrMountNotFound   = errors.New("mount not found")
	ErrPathEscape      = errors.New("path escapes mount root")
	ErrForbiddenTarget = errors.New("operation forbidden on mount root or reserved path")
	ErrCycleDetected   = errors.New("cannot move or copy directory into itself")
	ErrMountStale      = errors.New("mount point is disconnected or stale")
)

// Mount represents a configured filesystem/FUSE root.
type Mount struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	RootPath string `json:"path"`
	RealRoot string `json:"-"`
}

// MountRegistry stores all configured mounts and safely resolves virtual paths into OS paths.
type MountRegistry struct {
	ordered []*Mount
	byID    map[string]*Mount
}

// NewMountRegistry creates a validated multi-mount registry.
func NewMountRegistry(configs []config.MountConfig) (*MountRegistry, error) {
	if len(configs) == 0 {
		return nil, errors.New("no mounts configured")
	}
	r := &MountRegistry{
		ordered: make([]*Mount, 0, len(configs)),
		byID:    make(map[string]*Mount, len(configs)),
	}
	for _, mc := range configs {
		abs, err := filepath.Abs(mc.Path)
		if err != nil {
			return nil, fmt.Errorf("mount %q abs path: %w", mc.ID, err)
		}
		realRoot := abs
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			realRoot = resolved
		}
		m := &Mount{
			ID:       mc.ID,
			Name:     mc.Name,
			RootPath: abs,
			RealRoot: realRoot,
		}
		r.ordered = append(r.ordered, m)
		r.byID[m.ID] = m
	}
	return r, nil
}

// List returns all configured mounts in declaration order.
func (r *MountRegistry) List() []*Mount {
	out := make([]*Mount, len(r.ordered))
	copy(out, r.ordered)
	return out
}

// DefaultMount returns the primary mount.
func (r *MountRegistry) DefaultMount() *Mount {
	return r.ordered[0]
}

// Get returns the mount for id, or the default mount if id is empty.
func (r *MountRegistry) Get(id string) (*Mount, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return r.ordered[0], nil
	}
	m, ok := r.byID[id]
	if !ok {
		return nil, ErrMountNotFound
	}
	return m, nil
}

// CleanVirtualPath normalizes a user-supplied virtual path to "/a/b/c" or "/".
func CleanVirtualPath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if p == "" {
		return "/"
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	cleaned := path.Clean(p)
	if !strings.HasPrefix(cleaned, "/") {
		return "/"
	}
	return cleaned
}

// Resolve maps (mountID, virtualPath) to a verified OS path inside the mount root,
// rejecting path traversal and symlink escapes.
func (r *MountRegistry) Resolve(mountID, vpath string) (*Mount, string, string, error) {
	m, err := r.Get(mountID)
	if err != nil {
		return nil, "", "", err
	}
	cleanV := CleanVirtualPath(vpath)
	if IsReservedTrashPath(cleanV) {
		return nil, "", "", ErrForbiddenTarget
	}
	abs, err := resolveInsideRoot(m.RootPath, m.RealRoot, cleanV)
	if err != nil {
		return nil, "", "", err
	}
	return m, cleanV, abs, nil
}

// ResolveSubtree maps subpath strictly inside a jailed base virtual directory (for Share / Drop-Box).
func (r *MountRegistry) ResolveSubtree(mountID, baseVPath, subVPath string) (*Mount, string, string, error) {
	m, err := r.Get(mountID)
	if err != nil {
		return nil, "", "", err
	}
	cleanBase := CleanVirtualPath(baseVPath)
	cleanSub := CleanVirtualPath(subVPath)

	joinedV := cleanBase
	if cleanSub != "/" {
		joinedV = CleanVirtualPath(path.Join(cleanBase, strings.TrimPrefix(cleanSub, "/")))
	}
	if cleanBase != "/" && joinedV != cleanBase && !strings.HasPrefix(joinedV, cleanBase+"/") {
		return nil, "", "", ErrPathEscape
	}
	if IsReservedTrashPath(joinedV) {
		return nil, "", "", ErrForbiddenTarget
	}
	abs, err := resolveInsideRoot(m.RootPath, m.RealRoot, joinedV)
	if err != nil {
		return nil, "", "", err
	}
	return m, joinedV, abs, nil
}

// IsReservedTrashPath checks if a virtual path points at or inside .supersss-trash.
func IsReservedTrashPath(cleanV string) bool {
	trimmed := strings.TrimPrefix(cleanV, "/")
	return trimmed == TrashDirName || strings.HasPrefix(trimmed, TrashDirName+"/")
}

// ValidateEntryName validates a single filename or folder name (no slashes or control chars).
func ValidateEntryName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || name == TrashDirName {
		return "", errors.New("invalid name")
	}
	if strings.ContainsAny(name, "/\\\x00") {
		return "", errors.New("name cannot contain path separators")
	}
	return name, nil
}

func resolveInsideRoot(rootPath, realRoot, cleanV string) (string, error) {
	rel := strings.TrimPrefix(cleanV, "/")
	target := filepath.Join(rootPath, filepath.FromSlash(rel))

	// 1. Lexical containment check
	if !isWithin(rootPath, target) {
		return "", ErrPathEscape
	}

	// 2. Symlink containment check: walk up until an existing ancestor is found, then EvalSymlinks.
	probe := target
	for {
		resolved, err := filepath.EvalSymlinks(probe)
		if err == nil {
			if !isWithin(realRoot, resolved) {
				return "", ErrPathEscape
			}
			break
		}
		if os.IsNotExist(err) {
			parent := filepath.Dir(probe)
			if parent == probe {
				break
			}
			probe = parent
			continue
		}
		if IsStaleMountError(err) {
			return "", fmt.Errorf("%w: %v", ErrMountStale, err)
		}
		// Other stat error (e.g. permission denied on leaf) — rely on lexical containment.
		break
	}
	return target, nil
}

func isWithin(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

// IsStaleMountError detects common Linux FUSE / rclone mount disconnect errors (ENOTCONN, ESTALE).
func IsStaleMountError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "transport endpoint is not connected") ||
		strings.Contains(msg, "stale file handle") ||
		strings.Contains(msg, "socket is not connected")
}

// CopyFileSequential copies src to dst sequentially using a 256KB buffer (FUSE-safe, zero random writes).
func CopyFileSequential(srcPath, dstPath string, onProgress func(copied int64)) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}

	buf := make([]byte, 256*1024)
	var total int64
	for {
		n, rerr := src.Read(buf)
		if n > 0 {
			wn, werr := dst.Write(buf[:n])
			if werr != nil {
				_ = dst.Close()
				_ = os.Remove(dstPath)
				return werr
			}
			if wn != n {
				_ = dst.Close()
				_ = os.Remove(dstPath)
				return io.ErrShortWrite
			}
			total += int64(wn)
			if onProgress != nil {
				onProgress(total)
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			_ = dst.Close()
			_ = os.Remove(dstPath)
			return rerr
		}
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	return nil
}
