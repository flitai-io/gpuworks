package marketplace

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"slices"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/store/marketstate"
)

type indexCacheKey struct {
	hub, digest string
}

type indexDecodeFlight struct {
	done  chan struct{}
	entry cachedIndex
	err   error
}

// indexCache keeps the last decoded plan indexes, so that a page of plans
// does not parse a whole signed document again. It belongs to one Service and
// therefore to one repository generation: switching the source starts empty.
//
// Only what the document says is kept. Whether its signer is still active and
// whether anything has expired is decided on every read. The plans are shared
// between requests; callers must not change them.
type indexCache struct {
	mu       sync.Mutex
	entries  []cachedIndex // most recent last
	inflight map[indexCacheKey]*indexDecodeFlight
	onDecode func(hub string) // optional test hook called off-lock before decoding
}

type cachedIndex struct {
	hub, digest string
	signer      string
	public      ed25519.PublicKey
	index       planIndex
}

// A Service reads one active hub. The second entry spares a decode when an
// installed copy of another hub is looked at in between.
const maxCachedIndexes = 2

// storedIndex decodes a stored index row under the signers active at the
// given time. The snapshot already checked the bytes of the row against its
// digest, so the digest identifies the document. Signature verification and
// JSON decoding run outside c.mu so cached reads for another hub never block.
func (x snapshot) storedIndex(row marketstate.Stream, at time.Time) (planIndex, error) {
	if x.indexes == nil {
		return x.decodeIndex(row.SignedBytes, at)
	}
	signers := x.keys.active(indexPurpose, at)
	c := x.indexes
	key := indexCacheKey{hub: x.hub.ID, digest: row.Digest}

	c.mu.Lock()
	if i := slices.IndexFunc(c.entries, func(e cachedIndex) bool { return e.hub == key.hub && e.digest == key.digest }); i >= 0 {
		e := c.entries[i]
		c.mu.Unlock()
		if pub := signers[e.signer]; pub == nil || !bytes.Equal(pub, e.public) {
			return planIndex{}, ErrUntrusted
		}
		return e.index, nil
	}
	if f := c.inflight[key]; f != nil {
		c.mu.Unlock()
		<-f.done
		if f.err == nil {
			if pub := signers[f.entry.signer]; pub == nil || !bytes.Equal(pub, f.entry.public) {
				return planIndex{}, ErrUntrusted
			}
			return f.entry.index, nil
		}
		if errors.Is(f.err, ErrUntrusted) {
			return x.decodeIndex(row.SignedBytes, at)
		}
		return planIndex{}, f.err
	}
	if c.inflight == nil {
		c.inflight = make(map[indexCacheKey]*indexDecodeFlight)
	}
	f := &indexDecodeFlight{done: make(chan struct{})}
	c.inflight[key] = f
	hook := c.onDecode
	c.mu.Unlock()

	var (
		entry     cachedIndex
		err       error
		completed bool
	)
	defer func() {
		if !completed {
			err = errors.New("marketplace: index decode panicked")
		}
		c.mu.Lock()
		if c.inflight[key] == f {
			delete(c.inflight, key)
		}
		if completed && err == nil {
			if i := slices.IndexFunc(c.entries, func(e cachedIndex) bool { return e.hub == key.hub && e.digest == key.digest }); i >= 0 {
				c.entries[i] = entry
			} else {
				if len(c.entries) >= maxCachedIndexes {
					c.entries = slices.Delete(c.entries, 0, 1)
				}
				c.entries = append(c.entries, entry)
			}
		}
		f.entry, f.err = entry, err
		close(f.done)
		c.mu.Unlock()
	}()

	if hook != nil {
		hook(x.hub.ID)
	}
	index, decodeErr := x.decodeIndex(row.SignedBytes, at)
	if decodeErr != nil {
		err = decodeErr
		completed = true
		return planIndex{}, err
	}
	var env envelope
	if envErr := strictJSON(row.SignedBytes, &env); envErr != nil {
		err = envErr
		completed = true
		return planIndex{}, err
	}
	entry = cachedIndex{
		hub:    x.hub.ID,
		digest: row.Digest,
		signer: env.KeyID,
		public: bytes.Clone(signers[env.KeyID]),
		index:  index,
	}
	completed = true
	return index, nil
}
