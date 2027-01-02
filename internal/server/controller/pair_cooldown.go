package controller

import (
	"sync"
	"time"
)

// peerCooldown is how long a pair of nodes that failed to copy to one another
// is not tried again automatically: a pair that cannot reach each other (two
// cloud containers behind their own NAT) fails fast, and retrying it on every
// launch would only delay the pull that works.
const peerCooldown = 3 * time.Hour

// pairDeadlines are when a pair may be tried again. A copy that can also come
// from a public repository waits for ordinary; one that only a peer can serve
// may have a shorter wait of its own (copyPolicy.retryDelay). Both are kept
// for the same pair, so that retrying a peer-only copy does not reopen the
// pair for images or ordinary models.
type pairDeadlines struct {
	ordinary, peerOnly time.Time
}

// pairCooldown remembers node pairs whose automatic copy failed, in memory: a
// server restart forgets them, which costs one more failed attempt. A target
// paired with managementPeers could not be connected to over the management
// network.
type pairCooldown struct {
	mu    sync.Mutex
	until map[[2]uint]pairDeadlines
	// relayed are the image copies sent through the relay, whose failure
	// rules the relay out for their target.
	relayed relayedCopies
}

// managementPeers stands for every holder a target reaches over the
// management network, relayPeers for every holder that could copy to it
// through the management server's relay. No node has either id.
const (
	managementPeers uint = 0
	relayPeers      uint = ^uint(0)
)

// cool rules the pair out for peerCooldown from failedAt, the time the copy
// failed: a failure read again on a later launch does not start the wait over.
func (p *pairCooldown) cool(source, target uint, failedAt time.Time) {
	p.coolFor(source, target, failedAt, peerCooldown)
}

// coolFor is cool with a wait of its own for peer-only copies.
func (p *pairCooldown) coolFor(source, target uint, failedAt time.Time, peerOnlyDelay time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.until == nil {
		p.until = map[[2]uint]pairDeadlines{}
	}
	key := [2]uint{source, target}
	d := p.until[key]
	// Never shorten a direct failure's deadline if reports arrive out of order.
	if until := failedAt.Add(peerCooldown); until.After(d.ordinary) {
		d.ordinary = until
	}
	if until := failedAt.Add(peerOnlyDelay); until.After(d.peerOnly) {
		d.peerOnly = until
	}
	p.until[key] = d
}

func (p *pairCooldown) cooling(source, target uint, now time.Time) bool {
	return p.coolingFor(source, target, now, false)
}

func (p *pairCooldown) coolingFor(source, target uint, now time.Time, peerOnly bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := [2]uint{source, target}
	d, ok := p.until[key]
	if !ok {
		return false
	}
	if now.After(d.ordinary) {
		delete(p.until, key)
		return false
	}
	return !peerOnly || now.Before(d.peerOnly)
}
