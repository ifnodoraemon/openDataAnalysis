package render

import "testing"

func TestMemoryCacheEvictsLRUByCount(t *testing.T) {
	t.Parallel()

	cache := NewMemoryCacheWithLimits(2, 1024)
	cache.Put("a", []byte("1"))
	cache.Put("b", []byte("2"))
	// Touch "a" so "b" becomes least-recently-used.
	if _, ok := cache.Get("a"); !ok {
		t.Fatal("expected a to be cached")
	}
	cache.Put("c", []byte("3"))

	if _, ok := cache.Get("b"); ok {
		t.Fatal("expected least-recently-used key b to be evicted")
	}
	if _, ok := cache.Get("a"); !ok {
		t.Fatal("expected recently accessed key a to survive")
	}
	if _, ok := cache.Get("c"); !ok {
		t.Fatal("expected new key c to be cached")
	}
}

func TestMemoryCacheEvictsByTotalBytes(t *testing.T) {
	t.Parallel()

	cache := NewMemoryCacheWithLimits(100, 10)
	cache.Put("k1", []byte("12345")) // 5 bytes
	cache.Put("k2", []byte("67890")) // 5 bytes -> total 10
	cache.Put("k3", []byte("abcde")) // 5 bytes -> evicts k1 -> total 10

	if _, ok := cache.Get("k1"); ok {
		t.Fatal("expected k1 to be evicted when byte budget exceeded")
	}
	if _, ok := cache.Get("k2"); !ok {
		t.Fatal("expected k2 to remain within byte budget")
	}
	if _, ok := cache.Get("k3"); !ok {
		t.Fatal("expected k3 to be cached")
	}

	// Single entry larger than maxBytes must be skipped rather than breaking the bound.
	cache.Put("huge", make([]byte, 11))
	if _, ok := cache.Get("huge"); ok {
		t.Fatal("expected oversized entry not to be cached")
	}
	if cache.totalBytes > 10 {
		t.Fatalf("totalBytes %d exceeded budget 10", cache.totalBytes)
	}
}
