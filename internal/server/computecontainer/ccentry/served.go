package ccentry

import "context"

// door is a way in that can be served.
type door interface {
	// serve listens until ctx ends.
	serve(ctx context.Context)
	// recheck looks at once at the open connections of container, or of all
	// for "", when what they rest on changed. The gateways also look by
	// themselves from time to time.
	recheck(ctx context.Context, container string)
}

// doorOf is d as a door, nil for none.
func doorOf[T any, P interface {
	*T
	door
}](d P) door {
	if d == nil {
		return nil
	}
	return d
}

// served is the door of one kind that is being served, if any.
type served struct {
	door   door
	cancel context.CancelFunc
	done   chan struct{}
}

// follow serves next in place of what it served, and does nothing when that is
// the same door. The old one has let go of its addresses before the new one
// asks for them.
func (s *served) follow(ctx context.Context, next door) {
	if s.door == next {
		return
	}
	s.stop()
	if next == nil {
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); next.serve(ctx) }()
	*s = served{door: next, cancel: cancel, done: done}
}

func (s *served) stop() {
	if s.door == nil {
		return
	}
	s.cancel()
	<-s.done
	*s = served{}
}

func (s *served) recheck(ctx context.Context, container string) {
	if s.door != nil {
		s.door.recheck(ctx, container)
	}
}
