package fsops

import (
	"path"
	"sync"
	"time"
)

type cacheEntry struct {
	items     []FileEntry
	expiresAt time.Time
}

// DirCache caches FUSE directory listings for a short TTL to save Google Drive API quota.
type DirCache struct {
	mu      sync.RWMutex
	ttl     time.Duration
	entries map[string]cacheEntry
}

// NewDirCache initializes a directory listing cache with the given TTL.
func NewDirCache(ttl time.Duration) *DirCache {
	return &DirCache{
		ttl:     ttl,
		entries: make(map[string]cacheEntry),
	}
}

func cacheKey(mountID, dir string) string {
	return mountID + ":" + CleanVirtualPath(dir)
}

// Get returns a copy of cached entries if valid and not expired.
func (c *DirCache) Get(mountID, dir string) ([]FileEntry, bool) {
	if c == nil || c.ttl <= 0 {
		return nil, false
	}
	c.mu.RLock()
	ent, ok := c.entries[cacheKey(mountID, dir)]
	c.mu.RUnlock()
	if !ok || time.Now().After(ent.expiresAt) {
		return nil, false
	}
	out := make([]FileEntry, len(ent.items))
	copy(out, ent.items)
	return out, true
}

// Set stores a directory listing snapshot.
func (c *DirCache) Set(mountID, dir string, items []FileEntry) {
	if c == nil || c.ttl <= 0 {
		return
	}
	cp := make([]FileEntry, len(items))
	copy(cp, items)
	c.mu.Lock()
	c.entries[cacheKey(mountID, dir)] = cacheEntry{
		items:     cp,
		expiresAt: time.Now().Add(c.ttl),
	}
	c.mu.Unlock()
}

// Invalidate drops cached entries for dir and its immediate parent.
func (c *DirCache) Invalidate(mountID, vpath string) {
	if c == nil {
		return
	}
	clean := CleanVirtualPath(vpath)
	parent := path.Dir(clean)
	c.mu.Lock()
	delete(c.entries, cacheKey(mountID, clean))
	delete(c.entries, cacheKey(mountID, parent))
	c.mu.Unlock()
}

// InvalidateMount clears all cached entries for a mount.
func (c *DirCache) InvalidateMount(mountID string) {
	if c == nil {
		return
	}
	prefix := mountID + ":"
	c.mu.Lock()
	for k := range c.entries {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}
