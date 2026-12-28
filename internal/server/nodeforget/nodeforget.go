// Package nodeforget drops what a member keeps in memory of deleted nodes.
package nodeforget

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/server/bus"
)

// Announcements are where changes to the fleet's nodes are heard.
type Announcements struct {
	Topic  string
	Buffer int                                // what overflows is coalesced by the bus, one event per node
	NodeOf func(bus.Event) (id uint, ok bool) // the node an event is about
}

// retry is how long after a failed read the nodes it was for are
// read again, when no fleet change wakes the loop first.
const retry = 5 * time.Second

// NodeReader is what forgetting deleted nodes reads: which of the nodes
// it heard of are still there (store.Store.ExistingNodeIDs).
type NodeReader interface {
	ExistingNodeIDs(ctx context.Context, ids []uint) (map[uint]bool, error)
}

// Deleted drops what this member keeps in memory of the nodes
// that are deleted, whoever deleted them (a handler, a sweep, a create's
// rollback): forgetting is the deletion's subscribers' work, never its
// callers' (ADR 0138 decision 6). It follows on, coalesced: each wake takes every event waiting,
// reads once which of their nodes are still there, and hands the ids of the
// others to each of forget in one call. It goes by what the read says, not
// by the events' kinds: the bus keeps only a node's latest event for a
// subscriber that falls behind, and a status report racing the deletion may
// be announced after it. Node ids are never used again, so a node found
// gone stays gone. A failed read forgets nothing and is retried after
// retry, or sooner with the next wake's nodes.
func Deleted(ctx context.Context, b *bus.Bus, on Announcements, nodes NodeReader, log *slog.Logger, forget ...func(ids []uint)) {
	if b == nil {
		return
	}
	sub := b.Subscribe(on.Buffer, on.Topic)
	defer sub.Close()
	from(ctx, sub, on.NodeOf, nodes, log, retry, forget...)
}

// from is Deleted over the subscription sub, until ctx
// ends, reading again retryAfter a failed read.
func from(ctx context.Context, sub *bus.Subscription, nodeOf func(bus.Event) (uint, bool), nodes NodeReader, log *slog.Logger, retryAfter time.Duration, forget ...func(ids []uint)) {
	heard := map[uint]bool{}
	take := func(ev bus.Event) {
		if id, ok := nodeOf(ev); ok {
			heard[id] = true
		}
	}
	var again <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case ev := <-sub.C():
			take(ev)
		case <-again:
		}
		again = nil
	drain:
		for {
			select {
			case ev := <-sub.C():
				take(ev)
			default:
				break drain
			}
		}
		ids := make([]uint, 0, len(heard))
		for id := range heard {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		still, err := nodes.ExistingNodeIDs(ctx, ids)
		if err != nil {
			if ctx.Err() == nil && log != nil {
				log.Warn("could not read which nodes were deleted; read again shortly", "nodes", len(ids), "retry_in", retryAfter, "err", err)
			}
			again = time.After(retryAfter)
			continue
		}
		var gone []uint
		for _, id := range ids {
			if !still[id] {
				gone = append(gone, id)
			}
		}
		clear(heard)
		if len(gone) == 0 {
			continue
		}
		for _, f := range forget {
			f(gone)
		}
	}
}
