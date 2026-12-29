package marketplace

import (
	"errors"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/store/marketstate"
)

func TestIndexIsDecodedOncePerDocument(t *testing.T) {
	ctx, l := t.Context(), newReleaseLab(t)
	s := l.p.catalog
	seed := func(revision int64) {
		l.seed(t, func(i *planIndex) {
			i.Revision = revision
			i.ExpiresAt = testNow.Add(30 * time.Minute)
		})
	}
	read := func() (planIndex, error) {
		x, err := s.snapshot(ctx, "flitai")
		check(t, err)
		return x.current(s.now())
	}
	same := func(a, b planIndex) bool { return &a.Plans[0] == &b.Plans[0] }
	seed(1)
	first, err := read()
	check(t, err)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if again, err := read(); err != nil || !same(first, again) {
				t.Error("decoded an unchanged index again", err)
			}
		})
	}
	wg.Wait()
	x, err := s.snapshot(ctx, "flitai")
	check(t, err)
	listed, _, err := x.listing(s.now())
	check(t, err)
	row, _, err := x.releaseRow(s.now(), l.ref)
	check(t, err)
	if !same(first, listed) || row != &listed.Plans[1] && row != &listed.Plans[0] && row != &listed.Plans[2] && row != &listed.Plans[3] {
		t.Fatal("the other readers do not share the decoded index")
	}
	for revision := int64(2); revision < 6; revision++ {
		seed(revision)
		next, err := read()
		check(t, err)
		if next.Revision != revision || same(first, next) {
			t.Fatal("answered from an older document")
		}
	}
	if n := len(s.indexes.entries); n > maxCachedIndexes {
		t.Fatalf("%d documents retained", n)
	}

	// Trust is decided on every read, not when the document was decoded.
	s.now = func() time.Time { return testNow.Add(31 * time.Minute) }
	if _, err = read(); !errors.Is(err, ErrExpired) {
		t.Fatal("cached index outlived its expiry", err)
	}
	s.now = func() time.Time { return testNow }
	list := l.a.keys
	list.Revision++
	list.Keys = append([]onlineKey(nil), list.Keys...)
	for i := range list.Keys {
		if list.Keys[i].Purpose == indexPurpose {
			list.Keys[i].Status = "revoked"
		}
	}
	check(t, s.ImportKeys(ctx, "flitai", l.a.certificate(t, list)))
	if _, err = read(); !errors.Is(err, ErrUntrusted) {
		t.Fatal("cached index outlived its signer", err)
	}
}

func TestIndexCacheDecodeDoesNotHoldLockAgainstCachedHubRead(t *testing.T) {
	authA := newAuthority(t)
	authB := newAuthority(t)
	authB.hub.ID = "other-hub"
	authB.keys.HubID = "other-hub"

	var cache indexCache
	makeSnap := func(a authority) (snapshot, marketstate.Stream) {
		raw := signForTest(t, indexPurpose, "index-lab", a.index, planIndex{
			head:  head{HubID: a.hub.ID, Revision: 1, ExpiresAt: testNow.Add(time.Hour)},
			Plans: []Plan{},
		})
		row := marketstate.Stream{
			HubID:       a.hub.ID,
			Stream:      "index",
			Revision:    1,
			SignedBytes: raw,
			Digest:      digest(raw),
			VerifiedAt:  testNow,
			ExpiresAt:   testNow.Add(time.Hour),
		}
		return snapshot{
			hub:     a.hub,
			rows:    []marketstate.Stream{row},
			keys:    a.keys,
			indexes: &cache,
		}, row
	}

	snapA, rowA := makeSnap(authA)
	snapB, rowB := makeSnap(authB)

	// Warm hub A in the cache.
	if _, err := snapA.storedIndex(rowA, testNow); err != nil {
		t.Fatal(err)
	}

	// Pause hub B mid-decode using the cache hook; hub A's cached read MUST NOT block.
	startedB := make(chan struct{})
	releaseB := make(chan struct{})
	var closeB sync.Once
	t.Cleanup(func() { closeB.Do(func() { close(releaseB) }) })
	cache.onDecode = func(hub string) {
		if hub == authB.hub.ID {
			close(startedB)
			<-releaseB
		}
	}

	doneB := make(chan error, 1)
	go func() {
		_, err := snapB.storedIndex(rowB, testNow)
		doneB <- err
	}()
	select {
	case <-startedB:
	case <-time.After(time.Second):
		t.Fatal("hub B decode did not start")
	}

	// Hub A cached read must succeed immediately without blocking on hub B's decode.
	doneA := make(chan error, 1)
	go func() {
		_, err := snapA.storedIndex(rowA, testNow)
		doneA <- err
	}()
	select {
	case err := <-doneA:
		if err != nil {
			t.Fatalf("hub A cached read failed: %v", err)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("cached read for hub A blocked on miss/decode for hub B")
	}

	closeB.Do(func() { close(releaseB) })
	select {
	case err := <-doneB:
		if err != nil {
			t.Fatalf("hub B decode failed: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("hub B decode did not finish")
	}
}
