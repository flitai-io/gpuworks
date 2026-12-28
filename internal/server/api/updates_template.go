package api

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/distribution"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

type templateCheckCall struct {
	done       chan struct{}
	cancel     context.CancelFunc
	waiters    int
	seq        uint64
	compatible bool
	err        error
}

// A schema number alone cannot establish compatibility: a package can add
// fields or validation rules without changing its archive format. Keep the
// parser's verdict for the same probe the index cache serves, so polling the
// update view does not download and parse the catalog again. A refreshed
// index also retries a failed download.
type templateUpdateCheck struct {
	mu         sync.Mutex
	fetched    *distribution.Fetched
	compatible bool
	err        error
	at         time.Time
	inflight   map[*distribution.Fetched]*templateCheckCall
	seq        uint64
	cachedSeq  uint64
}

// cached returns the stored verdict for fetched without waiting on an
// in-flight download or parse. fresh is true when the verdict does not need to
// be rechecked (a successful check, or a failed check within FailedCheckTTL).
func (c *templateUpdateCheck) cached(fetched *distribution.Fetched) (compatible bool, err error, fresh, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fetched != fetched {
		return false, nil, false, false
	}
	fresh = c.err == nil || time.Since(c.at) < distribution.FailedCheckTTL
	return c.compatible, c.err, fresh, true
}

func (c *templateUpdateCheck) check(ctx context.Context, client *distribution.Client, fetched *distribution.Fetched, allowFetch bool) (bool, error) {
	c.mu.Lock()
	if c.fetched == fetched && (c.err == nil || !allowFetch || time.Since(c.at) < distribution.FailedCheckTTL) {
		compatible, err := c.compatible, c.err
		c.mu.Unlock()
		return compatible, err
	}
	if !allowFetch {
		// Automatic checks may have been disabled after an index prefetch.
		// Until a manual check validates its package, do not claim compatibility
		// or contact the sources from a page load.
		c.mu.Unlock()
		return false, nil
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return false, ctx.Err()
	}
	call := c.inflight[fetched]
	if call != nil {
		call.waiters++
		c.mu.Unlock()
	} else {
		checkCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), updatesTimeout)
		c.seq++
		call = &templateCheckCall{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
			seq:     c.seq,
		}
		if c.inflight == nil {
			c.inflight = make(map[*distribution.Fetched]*templateCheckCall)
		}
		c.inflight[fetched] = call
		c.mu.Unlock()
		go c.runCheck(checkCtx, call, client, fetched)
	}

	select {
	case <-call.done:
		return call.compatible, call.err
	case <-ctx.Done():
		c.mu.Lock()
		call.waiters--
		if call.waiters == 0 {
			if c.inflight[fetched] == call {
				delete(c.inflight, fetched)
			}
			call.cancel()
		}
		c.mu.Unlock()
		return false, ctx.Err()
	}
}

func (c *templateUpdateCheck) runCheck(checkCtx context.Context, call *templateCheckCall, client *distribution.Client, fetched *distribution.Fetched) {
	var (
		compatible bool
		err        error
		done       bool
	)
	defer func() {
		c.mu.Lock()
		if c.inflight[fetched] == call {
			delete(c.inflight, fetched)
		}
		if done {
			if checkCtx.Err() == nil && call.seq >= c.cachedSeq {
				// A disconnected caller says nothing about the published catalog,
				// and an older in-flight check must not overwrite a newer result.
				c.fetched, c.compatible, c.err = fetched, compatible, err
				c.at = time.Now().UTC()
				c.cachedSeq = call.seq
			}
			call.compatible, call.err = compatible, err
		} else {
			call.err = errors.New("template update check panicked")
		}
		close(call.done)
		c.mu.Unlock()
		call.cancel()
	}()
	raw, _, readErr := client.ReadFile(checkCtx, fetched, fetched.Index.TemplateCatalog.File)
	err = readErr
	if err == nil {
		// Applying the package leaves out what this build cannot read, so
		// only a package it cannot read at all is incompatible.
		_, _, parseErr := inferencecatalog.ReadPackageArchiveTolerant(bytes.NewReader(raw))
		compatible = parseErr == nil
	}
	done = true
}
