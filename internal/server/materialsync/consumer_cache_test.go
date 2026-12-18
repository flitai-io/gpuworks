package materialsync

import (
	"fmt"
	"sync"
	"testing"
)

func TestConsumerDigestCacheMemoizesAndInvalidatesOnAnyMetadataChange(t *testing.T) {
	var cache ConsumerDigestCache
	base := FileFingerprint{Dev: 1, Ino: 42, Size: 1024, Mtime: 1000, Ctime: 2000}
	key := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

	if got := cache.Lookup("images/a.tar", key, base); got != ConsumerUnknown {
		t.Fatalf("empty lookup = %v, want unknown", got)
	}

	cache.Record("images/a.tar", key, base, ConsumerMismatches)
	if got := cache.Lookup("images/a.tar", key, base); got != ConsumerMismatches {
		t.Fatalf("matching lookup = %v, want mismatch", got)
	}

	// Changing any single fingerprint field or the expected digest invalidates the hit.
	mutations := []struct {
		name string
		key  string
		fp   FileFingerprint
	}{
		{"dev", key, FileFingerprint{Dev: 2, Ino: 42, Size: 1024, Mtime: 1000, Ctime: 2000}},
		{"ino", key, FileFingerprint{Dev: 1, Ino: 43, Size: 1024, Mtime: 1000, Ctime: 2000}},
		{"size", key, FileFingerprint{Dev: 1, Ino: 42, Size: 2048, Mtime: 1000, Ctime: 2000}},
		{"mtime", key, FileFingerprint{Dev: 1, Ino: 42, Size: 1024, Mtime: 1001, Ctime: 2000}},
		{"ctime", key, FileFingerprint{Dev: 1, Ino: 42, Size: 1024, Mtime: 1000, Ctime: 2001}},
		{"expected_key", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", base},
	}
	for _, tc := range mutations {
		if got := cache.Lookup("images/a.tar", tc.key, tc.fp); got != ConsumerUnknown {
			t.Errorf("lookup after %s change = %v, want unknown", tc.name, got)
		}
	}

	cache.Record("images/a.tar", key, base, ConsumerMatches)
	if got := cache.Lookup("images/a.tar", key, base); got != ConsumerMatches {
		t.Fatalf("updated lookup = %v, want match", got)
	}

	cache.Invalidate("images/a.tar")
	if got := cache.Lookup("images/a.tar", key, base); got != ConsumerUnknown {
		t.Fatalf("lookup after invalidate = %v, want unknown", got)
	}
}

func TestConsumerDigestCacheRetainBoundsToWantedSet(t *testing.T) {
	var cache ConsumerDigestCache
	fp := FileFingerprint{Dev: 1, Ino: 10, Size: 64, Mtime: 500, Ctime: 500}
	key := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

	cache.Record("images/keep.tar", key, fp, ConsumerMatches)
	cache.Record("images/drop.tar", key, fp, ConsumerMismatches)
	if cache.Len() != 2 {
		t.Fatalf("len = %d, want 2", cache.Len())
	}

	cache.Retain(map[string]bool{"images/keep.tar": true})
	if cache.Len() != 1 {
		t.Fatalf("len after retain = %d, want 1", cache.Len())
	}
	if got := cache.Lookup("images/keep.tar", key, fp); got != ConsumerMatches {
		t.Fatalf("kept entry = %v, want match", got)
	}
	if got := cache.Lookup("images/drop.tar", key, fp); got != ConsumerUnknown {
		t.Fatalf("dropped entry = %v, want unknown", got)
	}
}

func TestConsumerDigestCacheConcurrentAccess(t *testing.T) {
	var cache ConsumerDigestCache
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 100 {
				p := fmt.Sprintf("images/f-%d.tar", i%10)
				fp := FileFingerprint{Dev: 1, Ino: uint64(id*100 + i), Size: 10, Mtime: int64(i), Ctime: int64(i)}
				cache.Record(p, "k", fp, ConsumerMismatches)
				_ = cache.Lookup(p, "k", fp)
				if i%17 == 0 {
					cache.Retain(map[string]bool{"images/f-0.tar": true, "images/f-1.tar": true})
				}
			}
		}(g)
	}
	wg.Wait()
}
