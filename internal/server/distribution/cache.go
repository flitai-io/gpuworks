package distribution

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// A server checks its channel when the sign-in page opens and when the
// console asks; the sources are asked at most once per CheckTTL for a channel
// (a failed check is retried after FailedCheckTTL), and a manual check
// always asks (ADR 0040).
const (
	CheckTTL       = time.Hour
	FailedCheckTTL = 5 * time.Minute
)

type checkCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	refresh bool
	seq     uint64
	fetched *Fetched
	err     error
	at      time.Time
}

// CheckCache keeps the last probe of a channel's sources. The zero value is
// ready to use.
type CheckCache struct {
	mu      sync.Mutex
	channel string
	at      time.Time
	fetched *Fetched
	err     error
	// inflight tracks active network probes by channel so concurrent callers
	// share one request and cached readers never wait for network I/O.
	inflight  map[string]*checkCall
	seq       uint64
	cachedSeq uint64
	// prefetching is set while a Prefetch probe runs, so however many callers
	// ask, at most one runs in the background.
	prefetching atomic.Bool
}

// fresh reports whether the cached probe of channel can still be served. The
// caller holds c.mu.
func (c *CheckCache) fresh(channel string, now time.Time) bool {
	ttl := CheckTTL
	if c.err != nil {
		ttl = FailedCheckTTL
	}
	return c.channel == channel && !c.at.IsZero() && now.Sub(c.at) < ttl
}

// Probe returns the cached probe of channel when it is fresh, and asks the
// sources otherwise (refresh always asks). It answers with the first index
// that verifies, so a slow source never holds a check up; the sources it did
// not wait for are marked ErrNotAwaited. Concurrent callers wait for one
// probe instead of each starting their own, without holding the cache lock
// across network I/O. It also returns when the probe was made.
func (c *CheckCache) Probe(ctx context.Context, client *Client, channel string, refresh bool, report func() url.Values) (*Fetched, error, time.Time) {
	c.mu.Lock()
	now := time.Now().UTC()
	if !refresh && c.fresh(channel, now) {
		fetched, err, at := c.fetched, c.err, c.at
		c.mu.Unlock()
		return fetched, err, at
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return nil, ctx.Err(), now
	}
	call := c.inflight[channel]
	if call != nil && (!refresh || call.refresh) {
		call.waiters++
		c.mu.Unlock()
	} else {
		probeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), client.indexTimeout()+time.Minute)
		c.seq++
		call = &checkCall{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
			refresh: refresh,
			seq:     c.seq,
		}
		if c.inflight == nil {
			c.inflight = make(map[string]*checkCall)
		}
		c.inflight[channel] = call
		c.mu.Unlock()
		go c.runProbe(probeCtx, call, client, channel, report)
	}

	select {
	case <-call.done:
		return call.fetched, call.err, call.at
	case <-ctx.Done():
		c.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if c.inflight[channel] == call {
				delete(c.inflight, channel)
			}
			call.cancel()
		}
		c.mu.Unlock()
		return nil, ctx.Err(), time.Now().UTC()
	}
}

func (c *CheckCache) runProbe(probeCtx context.Context, call *checkCall, client *Client, channel string, report func() url.Values) {
	var (
		fetched *Fetched
		err     error
		done    bool
	)
	defer func() {
		at := time.Now().UTC()
		c.mu.Lock()
		if c.inflight[channel] == call {
			delete(c.inflight, channel)
		}
		if done {
			// A cancelled probe says nothing about the sources; an older probe must
			// not overwrite a newer channel switch's or refresh's completed result.
			if !(err != nil && probeCtx.Err() != nil) && call.seq >= c.cachedSeq {
				c.channel, c.at, c.fetched, c.err = channel, at, fetched, err
				c.cachedSeq = call.seq
			}
			call.fetched, call.err, call.at = fetched, err, at
		} else {
			call.err, call.at = errors.New("update probe panicked"), at
		}
		close(call.done)
		c.mu.Unlock()
		call.cancel()
	}()
	var described url.Values
	if report != nil {
		described = report()
	}
	fetched, err = client.FetchIndexReporting(probeCtx, channel, described)
	done = true
}

// Prefetch starts a probe of channel in the background, bounded by timeout,
// unless the cache is fresh or a probe is already running, and returns at
// once.
func (c *CheckCache) Prefetch(client *Client, channel string, timeout time.Duration, report func() url.Values) {
	if !c.prefetching.CompareAndSwap(false, true) {
		return
	}
	c.mu.Lock()
	stale := !c.fresh(channel, time.Now().UTC())
	busy := c.inflight[channel] != nil
	c.mu.Unlock()
	if !stale || busy {
		c.prefetching.Store(false)
		return
	}
	go func() {
		defer c.prefetching.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_, _, _ = c.Probe(ctx, client, channel, false, report) // Prefetch has no result consumer; Probe retains non-cancellation outcomes.
	}()
}

// Cached returns the last probe of channel, however old, without asking
// anyone or waiting on an in-flight probe; ok is false when there is none. It
// serves the installations that have switched automatic checking off.
func (c *CheckCache) Cached(channel string) (fetched *Fetched, err error, at time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cachedLocked(channel)
}

// TryCached returns the same snapshot as Cached without waiting on an
// in-flight source probe.
func (c *CheckCache) TryCached(channel string) (fetched *Fetched, err error, at time.Time, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cachedLocked(channel)
}

// Snapshot returns the last completed probe of channel without waiting on an
// in-flight probe, together with whether it is still fresh and whether a probe
// for channel is currently running.
func (c *CheckCache) Snapshot(channel string) (fetched *Fetched, err error, at time.Time, ok, fresh, checking bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fetched, err, at, ok = c.cachedLocked(channel)
	fresh = c.fresh(channel, time.Now().UTC())
	checking = c.inflight[channel] != nil
	return fetched, err, at, ok, fresh, checking
}

func (c *CheckCache) cachedLocked(channel string) (fetched *Fetched, err error, at time.Time, ok bool) {
	if c.channel != channel || c.at.IsZero() {
		return nil, nil, time.Time{}, false
	}
	return c.fetched, c.err, c.at, true
}
