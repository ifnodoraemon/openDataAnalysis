package render

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
)

const (
	defaultCacheMaxEntries = 256
	defaultCacheMaxBytes   = 64 * 1024 * 1024 // 64 MiB
)

// Cache stores encoded slice PNGs so an unchanged block is not re-encoded and
// re-sent through the capture path.
type Cache interface {
	Get(key string) ([]byte, bool)
	Put(key string, value []byte)
}

type cacheEntry struct {
	key   string
	value []byte
}

// MemoryCache is an LRU cache bounded by both entry count and total byte size.
// It lives in process memory because slices are rebuildable: losing them costs
// a crop, not correctness.
type MemoryCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int64
	totalBytes int64
	entries    map[string]*list.Element
	lru        *list.List
}

func NewMemoryCache(maxEntries int) *MemoryCache {
	return NewMemoryCacheWithLimits(maxEntries, defaultCacheMaxBytes)
}

func NewMemoryCacheWithLimits(maxEntries int, maxBytes int64) *MemoryCache {
	if maxEntries <= 0 {
		maxEntries = defaultCacheMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = defaultCacheMaxBytes
	}
	return &MemoryCache{
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
		entries:    make(map[string]*list.Element, maxEntries),
		lru:        list.New(),
	}
}

func (c *MemoryCache) Get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	c.lru.MoveToFront(elem)
	return elem.Value.(*cacheEntry).value, true
}

func (c *MemoryCache) Put(key string, value []byte) {
	if key == "" || len(value) == 0 {
		return
	}
	entryBytes := int64(len(value))
	if entryBytes > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, exists := c.entries[key]; exists {
		entry := elem.Value.(*cacheEntry)
		c.totalBytes -= int64(len(entry.value))
		entry.value = value
		c.totalBytes += entryBytes
		c.lru.MoveToFront(elem)
		c.evictLocked()
		return
	}
	elem := c.lru.PushFront(&cacheEntry{key: key, value: value})
	c.entries[key] = elem
	c.totalBytes += entryBytes
	c.evictLocked()
}

func (c *MemoryCache) evictLocked() {
	for len(c.entries) > c.maxEntries || c.totalBytes > c.maxBytes {
		tail := c.lru.Back()
		if tail == nil {
			break
		}
		entry := tail.Value.(*cacheEntry)
		c.lru.Remove(tail)
		delete(c.entries, entry.key)
		c.totalBytes -= int64(len(entry.value))
	}
}

// SliceKey identifies one slice image. It must include everything that changes
// the pixels: report version, block identity, slice position, and the block's own
// content hash when the caller has one. Version alone is correct but coarse:
// every mutation invalidates the whole report, so a content hash is what makes
// dirty-block reuse possible.
func SliceKey(parts ...string) string {
	digest := sha256.New()
	for _, part := range parts {
		digest.Write([]byte(part))
		digest.Write([]byte{0})
	}
	return hex.EncodeToString(digest.Sum(nil))[:32]
}

// IsZeroKey reports whether a key is unusable, so callers can skip caching
// instead of silently colliding every slice on the empty string.
func IsZeroKey(key string) bool {
	return strings.TrimSpace(key) == ""
}
