package appentry

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
	"time"
)

// ticketTable holds outstanding tickets in memory, keyed by the ticket's
// SHA-256 so the table never holds a redeemable value. Tickets are one-time
// and short-lived; a full table fails closed instead of evicting live ones.
// It is process-local: a restart forgets every ticket, which only means the
// console asks for a new one.
type ticketTable struct {
	mu        sync.Mutex
	entries   map[[sha256.Size]byte]ticketEntry
	nextSweep time.Time
}

type ticketEntry struct {
	req     TicketRequest
	expires time.Time
}

func (t *ticketTable) issue(req TicketRequest, now time.Time) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	ticket := base64.RawURLEncoding.EncodeToString(raw[:])
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.entries == nil {
		t.entries = map[[sha256.Size]byte]ticketEntry{}
	}
	if !now.Before(t.nextSweep) || len(t.entries) >= MaxTickets {
		t.sweep(now)
	}
	if len(t.entries) >= MaxTickets {
		return "", ErrTicketsFull
	}
	t.entries[sha256.Sum256([]byte(ticket))] = ticketEntry{req: req, expires: now.Add(TicketTTL)}
	return ticket, nil
}

// redeem removes the ticket whatever the outcome and returns what it bound
// if it had not expired.
func (t *ticketTable) redeem(ticket string, now time.Time) (TicketRequest, bool) {
	if ticket == "" {
		return TicketRequest{}, false
	}
	key := sha256.Sum256([]byte(ticket))
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.entries[key]
	if !ok {
		return TicketRequest{}, false
	}
	delete(t.entries, key)
	if !now.Before(e.expires) {
		return TicketRequest{}, false
	}
	return e.req, true
}

func (t *ticketTable) sweep(now time.Time) {
	for k, e := range t.entries {
		if !now.Before(e.expires) {
			delete(t.entries, k)
		}
	}
	t.nextSweep = now.Add(TicketTTL)
}

func (t *ticketTable) size() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.entries)
}
