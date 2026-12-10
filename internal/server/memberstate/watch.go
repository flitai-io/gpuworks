package memberstate

import "context"

// Watch calls fn on its own goroutine until ctx ends: first with a nil prev
// and the snapshot of the moment, then on every content change with the
// snapshot it last delivered and the current one. Calls never overlap; a
// slow fn delays only itself, and the snapshots published meanwhile merge
// into one call, so fn derives edges by comparing prev and cur. Watch
// returns at once; done is closed when the goroutine has returned.
func (o *Owner) Watch(ctx context.Context, fn func(prev, cur *Snapshot)) (done <-chan struct{}) {
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		var prev *Snapshot
		cur := o.Load()
		for {
			if ctx.Err() != nil {
				return
			}
			fn(prev, cur)
			select {
			case <-ctx.Done():
				return
			case <-cur.Changed():
			}
			prev, cur = cur, o.Load()
		}
	}()
	return finished
}
