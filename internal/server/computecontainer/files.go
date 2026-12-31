package computecontainer

import (
	"context"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// What users delete is only marked: these are the passes that have the nodes
// bring the files after it, of data volumes and of saved images.

// nodesAtOnce bounds the nodes asked at the same time, so that some that hang
// hold up no others.
const nodesAtOnce = 16

// keepFiles runs settle whenever files are to be moved, and every passEvery
// for what could not be done before, until ctx ends. It is apart from Run's
// own loop: a slow storage must not hold up the queue.
func (s *Service) keepFiles(ctx context.Context, b *bus.Bus, what string, settle func(context.Context) error) {
	sub := b.Subscribe(eventBuffer, ccrow.TopicFiles)
	defer sub.Close()
	pass := time.NewTicker(passEvery)
	defer pass.Stop()
	for {
		s.warn(ctx, what, settle(ctx))
		select {
		case <-ctx.Done():
			return
		case _, ok := <-sub.C():
			if !ok {
				return
			}
			for len(sub.C()) > 0 { // one pass does for all of them
				<-sub.C()
			}
		case <-pass.C:
		}
	}
}

// eachNode does the items of each node one after another, of nodesAtOnce nodes
// at the same time, and returns when all are done or ctx has ended.
func eachNode[T any](ctx context.Context, byNode map[string][]T, do func(node string, item T)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, nodesAtOnce)
	for node, items := range byNode {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			for _, item := range items {
				if ctx.Err() != nil {
					return
				}
				do(node, item)
			}
		})
	}
	wg.Wait()
}
