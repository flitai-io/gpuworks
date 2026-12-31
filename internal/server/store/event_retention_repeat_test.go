package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A failed sweep is tried again after the short wait, a finished one after the
// long one, and the end of the context ends either wait.
func TestAFailedEventSweepIsTriedAgainSoon(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sweeps := make(chan int, 8)
	done := make(chan struct{})
	n := 0
	go func() {
		defer close(done)
		RepeatEventSweep(ctx, time.Hour, time.Millisecond, func() error {
			n++
			sweeps <- n
			if n < 3 {
				return errors.New("database is locked")
			}
			return nil
		})
	}()
	for want := 1; want <= 3; want++ {
		select {
		case <-sweeps:
		case <-time.After(10 * time.Second):
			t.Fatalf("sweep %d did not come after a failed one", want)
		}
	}
	select {
	case <-sweeps:
		t.Fatal("a finished sweep was repeated at once")
	case <-time.After(100 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop outlived its context")
	}
}
