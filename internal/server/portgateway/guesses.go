package portgateway

import (
	"maps"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// How many passwords one address may try on one port before it waits, and how
// many are checked at once: a check takes 64 MiB.
const (
	guessesPerWindow = 10
	guessWindow      = time.Minute
	checksAtOnce     = 2
)

type guess int

const (
	guessWrong guess = iota
	guessRight
	guessLater
)

// guesses checks the passwords of ports, and slows down whoever guesses. Each
// member of a cluster counts its own.
type guesses struct {
	checks chan struct{}

	mu    sync.Mutex
	tried map[guesser]tries
}

type guesser struct {
	target Target
	from   netip.Prefix
}

type tries struct {
	n     int
	until time.Time
}

func newGuesses() guesses {
	return guesses{checks: make(chan struct{}, checksAtOnce), tried: map[guesser]tries{}}
}

// check compares password, which r brought for t, with hash. It counts before
// it compares, so that guesses made at once count too.
func (g *guesses) check(r *http.Request, t Target, password, hash string) guess {
	who := guesser{t, network(r.RemoteAddr)}
	if !g.count(who, time.Now()) {
		return guessLater
	}
	select {
	case g.checks <- struct{}{}:
		defer func() { <-g.checks }()
	case <-r.Context().Done():
		return guessLater
	}
	if !auth.VerifyPassword(password, hash) {
		return guessWrong
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.tried, who)
	return guessRight
}

// count is false when who tried too often.
func (g *guesses) count(who guesser, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	had, ok := g.tried[who]
	if !ok || !now.Before(had.until) {
		maps.DeleteFunc(g.tried, func(_ guesser, t tries) bool { return !now.Before(t.until) })
		had = tries{until: now.Add(guessWindow)}
	}
	if had.n >= guessesPerWindow {
		return false
	}
	had.n++
	g.tried[who] = had
	return true
}

// network is the address of remote, for IPv6 the /64 one customer has.
func network(remote string) netip.Prefix {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return netip.Prefix{}
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Prefix{}
	}
	bits := 64
	if a = a.Unmap(); a.Is4() {
		bits = 32
	}
	p, _ := a.WithZone("").Prefix(bits)
	return p
}
