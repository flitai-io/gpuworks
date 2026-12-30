package cardsmoke

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// While a card is being asked, and for a grace period after, it reads as
// touched; WaitIdle waits for the attempt and no longer.
func TestAttemptsAreSeenWhileInFlightAndJustAfter(t *testing.T) {
	now, advance := clock(t)
	release := make(chan struct{})
	started := make(chan struct{})
	r := New(Config{
		Cards: func(context.Context) []Card { return cards("a") },
		Try: func(ctx context.Context, c Card) error {
			close(started)
			<-release
			return nil
		},
		Interval: time.Hour, Timeout: 10 * time.Second, Now: now,
	})
	if r.Touched("a", 15*time.Second) {
		t.Fatal("touched before any attempt")
	}
	done := make(chan struct{})
	go func() { r.RunOnce(context.Background()); close(done) }()
	<-started
	if !r.Touched("a", 0) || r.Touched("b", time.Hour) {
		t.Fatal("an attempt in flight is not seen on its card alone")
	}
	if r.WaitIdle(t.Context(), []string{"a"}, 100*time.Millisecond) {
		t.Fatal("WaitIdle returned free while the attempt was running")
	}
	go func() { time.Sleep(100 * time.Millisecond); close(release) }()
	if !r.WaitIdle(t.Context(), []string{"x", "a"}, 5*time.Second) {
		t.Fatal("WaitIdle did not see the attempt end")
	}
	<-done
	if !r.Touched("a", 15*time.Second) {
		t.Fatal("a card asked a moment ago is not touched")
	}
	advance(16 * time.Second)
	if r.Touched("a", 15*time.Second) {
		t.Fatal("still touched past the grace period")
	}
	var nilRunner *Runner
	if nilRunner.Touched("a", time.Hour) || !nilRunner.WaitIdle(t.Context(), []string{"a"}, time.Second) {
		t.Fatal("a node without a runner must read as untouched and idle")
	}
}

// A card that an instance or a foreign process took while it was being asked
// is not blamed for the failure, and earns no backoff; a card that failed on
// its own still is.
func TestAFailureOnACardClaimedMeanwhileIsNotTheCards(t *testing.T) {
	now, advance := clock(t)
	var claimed, foreign atomic.Bool
	tries := 0
	r := New(Config{
		Cards: func(context.Context) []Card { return cards("a") },
		Try: func(context.Context, Card) error {
			tries++
			if tries == 1 {
				claimed.Store(true) // the engine opened the die first
			}
			if tries == 2 {
				foreign.Store(true)
			}
			return errors.New("aclrtSetDevice=507033")
		},
		Busy:     func(Card) bool { return claimed.Load() },
		Foreign:  func(Card) bool { return foreign.Load() },
		Interval: time.Hour, Now: now,
	})
	r.RunOnce(context.Background())
	if _, ok := r.Outcomes()["a"]; ok {
		t.Fatalf("outcome recorded for a card an instance took mid-check: %+v", r.Outcomes()["a"])
	}

	// CheckNow asks a held card on purpose; only a foreign claim excuses it.
	r.CheckNow(context.Background(), map[string]bool{"a": true})
	if _, ok := r.Outcomes()["a"]; ok {
		t.Fatalf("outcome recorded for a card taken outside the platform mid-check")
	}

	claimed.Store(false)
	foreign.Store(false)
	advance(2 * time.Hour)
	r.RunOnce(context.Background())
	if got := r.Outcomes()["a"]; got.OK || got.Failures != 1 {
		t.Fatalf("outcome = %+v, want the card's own failure recorded", got)
	}
}

// When a replacement instance starts on the cards a failed instance just
// triggered CheckNow for, WaitIdle cancels the in-flight probe, skips the
// remaining cards of that CheckNow wave, records no failure or stuck mark,
// and still lets a later CheckNow probe a truly broken card.
func TestWaitIdleCancelsInFlightCheckNowAndSkipsRemainingCards(t *testing.T) {
	now, _ := clock(t)
	var mu sync.Mutex
	var asked []string
	var secondPass atomic.Bool
	firstStarted := make(chan struct{})
	r := New(Config{
		Cards: func(context.Context) []Card { return cards("a", "b", "c") },
		Try: func(ctx context.Context, c Card) error {
			mu.Lock()
			asked = append(asked, c.Ident)
			mu.Unlock()
			if !secondPass.Load() && c.Ident == "a" {
				close(firstStarted)
				<-ctx.Done()
				// Even a host-level inconclusive error returned on cancel must
				// be discarded as a yield rather than marking the round skipped.
				return Inconclusive("container run cancelled: " + ctx.Err().Error())
			}
			if secondPass.Load() && c.Ident == "b" {
				return errors.New("aclrtSetDevice=507033")
			}
			return nil
		},
		Interval: time.Hour, Timeout: 10 * time.Second, Now: now,
	})

	done := make(chan struct{})
	go func() {
		r.CheckNow(context.Background(), map[string]bool{"a": true, "b": true, "c": true})
		close(done)
	}()
	<-firstStarted

	start := time.Now()
	if !r.WaitIdle(t.Context(), []string{"a", "b", "c"}, 2*time.Second) {
		t.Fatal("WaitIdle did not release after cancelling CheckNow")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("WaitIdle took %s after cancelling CheckNow, want fast release", elapsed)
	}
	<-done

	mu.Lock()
	gotAsked := append([]string(nil), asked...)
	mu.Unlock()
	if !slices.Equal(gotAsked, []string{"a"}) {
		t.Fatalf("asked = %v, want only the cancelled first card [a]", gotAsked)
	}
	if outcomes := r.Outcomes(); len(outcomes) != 0 {
		t.Fatalf("outcomes after yield = %+v, want none recorded", outcomes)
	}
	if r.Skipped() != "" {
		t.Fatalf("skipped after yield = %q, want empty", r.Skipped())
	}

	// If the replacement instance later fails as well, a fresh CheckNow must
	// still probe the cards and catch a genuinely broken die.
	secondPass.Store(true)
	r.CheckNow(context.Background(), map[string]bool{"b": true})
	got, ok := r.Outcomes()["b"]
	if !ok || got.OK || got.Failures != 1 {
		t.Fatalf("outcome after second CheckNow = %+v (ok=%v), want failure", got, ok)
	}
}

// A periodic round yields the claimed cards to a starting instance (marking
// remaining claimed cards SkipBusy without probing them) while finishing any
// unrelated cards in the same round.
func TestWaitIdleCancelsInFlightPeriodicRoundWithoutBlamingCard(t *testing.T) {
	now, _ := clock(t)
	var mu sync.Mutex
	var asked []string
	startedA := make(chan struct{})
	r := New(Config{
		Cards: func(context.Context) []Card { return cards("a", "b", "c") },
		Try: func(ctx context.Context, c Card) error {
			mu.Lock()
			asked = append(asked, c.Ident)
			mu.Unlock()
			if c.Ident == "a" {
				close(startedA)
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		},
		Interval: time.Hour, Timeout: 10 * time.Second, Now: now,
	})

	done := make(chan struct{})
	go func() {
		r.RunOnce(context.Background())
		close(done)
	}()
	<-startedA

	if !r.WaitIdle(t.Context(), []string{"a", "b"}, 2*time.Second) {
		t.Fatal("WaitIdle did not release after cancelling periodic check")
	}
	<-done

	mu.Lock()
	gotAsked := append([]string(nil), asked...)
	mu.Unlock()
	if !slices.Equal(gotAsked, []string{"a", "c"}) {
		t.Fatalf("asked = %v, want [a c] (b skipped, unrelated c checked)", gotAsked)
	}
	outcomes := r.Outcomes()
	if _, ok := outcomes["a"]; ok {
		t.Fatalf("yielded card a recorded outcome %+v", outcomes["a"])
	}
	if _, ok := outcomes["b"]; ok {
		t.Fatalf("claimed card b recorded outcome %+v", outcomes["b"])
	}
	if !outcomes["c"].OK {
		t.Fatalf("unrelated card c outcome = %+v, want OK", outcomes["c"])
	}
	if skip := r.Skips()["a"]; skip.Reason != SkipBusy {
		t.Fatalf("yielded card a skip = %+v, want %q", skip, SkipBusy)
	}
	if skip := r.Skips()["b"]; skip.Reason != SkipBusy {
		t.Fatalf("card b skip = %+v, want %q", skip, SkipBusy)
	}
}

// On-demand CheckCard (Doctor) is not cancelled by WaitIdle; WaitIdle simply
// waits for it to finish.
func TestWaitIdleDoesNotCancelOnDemandCheckCard(t *testing.T) {
	now, _ := clock(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var ctxCancelled atomic.Bool
	r := New(Config{
		Cards: func(context.Context) []Card { return cards("a") },
		Try: func(ctx context.Context, c Card) error {
			close(started)
			select {
			case <-ctx.Done():
				ctxCancelled.Store(true)
				return ctx.Err()
			case <-release:
				return nil
			}
		},
		Interval: time.Hour, Timeout: 10 * time.Second, Now: now,
	})

	type res struct {
		outcome Outcome
		skip    string
	}
	done := make(chan res, 1)
	go func() {
		o, s := r.CheckCard(context.Background(), "a")
		done <- res{o, s}
	}()
	<-started

	go func() { time.Sleep(80 * time.Millisecond); close(release) }()
	if !r.WaitIdle(t.Context(), []string{"a"}, 2*time.Second) {
		t.Fatal("WaitIdle did not see on-demand CheckCard finish")
	}
	got := <-done
	if ctxCancelled.Load() || got.skip != "" || !got.outcome.OK {
		t.Fatalf("on-demand CheckCard cancelled=%v outcome=%+v skip=%q, want clean OK", ctxCancelled.Load(), got.outcome, got.skip)
	}
}

// Even if WaitIdle runs after a check captured startSeq and before
// beginAttempt acquires the lock (the TOCTOU slip-in window), beginAttempt
// rejects the check under the same mutex so Try is never started and no
// false failure is recorded.
func TestBeginAttemptLinearizesAgainstWaitIdle(t *testing.T) {
	now, _ := clock(t)
	var tried atomic.Bool
	r := New(Config{
		Cards: func(context.Context) []Card { return cards("a") },
		Try: func(context.Context, Card) error {
			tried.Store(true)
			return errors.New("should not run after WaitIdle")
		},
		Interval: time.Hour, Timeout: 10 * time.Second, Now: now,
	})
	startSeq := r.YieldSeq()
	if !r.WaitIdle(t.Context(), []string{"a"}, time.Second) {
		t.Fatal("WaitIdle on idle card returned false")
	}
	res := r.attempt(context.Background(), cards("a")[0], time.Second, true, startSeq)
	if !res.cancelled {
		t.Fatalf("attempt = %+v, want cancelled after WaitIdle advanced yieldSeq", res)
	}
	if tried.Load() {
		t.Fatal("Try ran after WaitIdle had already claimed the card")
	}
	if outcomes := r.Outcomes(); len(outcomes) != 0 {
		t.Fatalf("outcomes = %+v, want none", outcomes)
	}
}

// If a first attempt has already exhausted its timeout and entered settle /
// ReapGrace with r.stuck set, a WaitIdle arriving before Try finishes
// unwinding must not drop r.rechecking while r.stuck is still held, must wait
// for Try to clear r.stuck, must skip the wide re-check, and must leave
// unrelated cards in the same RunOnce free to run cleanly.
func TestWaitIdleDuringTimeoutSettlePreservesStuckInvariant(t *testing.T) {
	now, _ := clock(t)
	var triesA, triesC atomic.Int32
	timedOutA := make(chan struct{})
	releaseA := make(chan struct{})
	r := New(Config{
		Cards: func(context.Context) []Card { return cards("a", "c") },
		Try: func(ctx context.Context, c Card) error {
			if c.Ident == "a" {
				triesA.Add(1)
				<-ctx.Done()
				// Stay in Try past the 250 ms settle window so r.stuck is
				// still held when WaitIdle arrives, then exit well within
				// ReapGrace.
				close(timedOutA)
				<-releaseA
				return ctx.Err()
			}
			triesC.Add(1)
			return nil
		},
		Interval:  time.Hour,
		Timeout:   50 * time.Millisecond,
		ReapGrace: 2 * time.Second,
		Now:       now,
	})

	done := make(chan struct{})
	go func() {
		r.RunOnce(context.Background())
		close(done)
	}()

	<-timedOutA
	// Wait until attempt() has recorded r.stuck["a"] and entered settle/cameBack.
	deadline := time.Now().Add(2 * time.Second)
	for {
		r.mu.Lock()
		stuck := r.stuck["a"]
		r.mu.Unlock()
		if stuck > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("r.stuck[a] was never set after timeout")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// Trigger WaitIdle while Try is still unwinding; release Try shortly after
	// so it clears r.stuck within ReapGrace.
	go func() {
		time.Sleep(350 * time.Millisecond)
		close(releaseA)
	}()
	if !r.WaitIdle(t.Context(), []string{"a"}, 2*time.Second) {
		t.Fatal("WaitIdle did not release after unwinding check finished")
	}
	<-done

	if got := triesA.Load(); got != 1 {
		t.Fatalf("card a tries = %d, want 1 (no wide re-check after yield)", got)
	}
	if got := triesC.Load(); got != 1 {
		t.Fatalf("unrelated card c tries = %d, want 1 (must not be aborted by dangling stuck mark)", got)
	}
	r.mu.Lock()
	stuckLen := len(r.stuck)
	recheckingLen := len(r.rechecking)
	r.mu.Unlock()
	if stuckLen != 0 || recheckingLen != 0 {
		t.Fatalf("dangling marks after RunOnce: stuck=%d rechecking=%d", stuckLen, recheckingLen)
	}
	if _, ok := r.Outcomes()["a"]; ok {
		t.Fatalf("yielded card a recorded outcome %+v, want none", r.Outcomes()["a"])
	}
	if !r.Outcomes()["c"].OK {
		t.Fatalf("unrelated card c outcome = %+v, want OK", r.Outcomes()["c"])
	}
}

// If Unavailable becomes true while card 0 is running (for example, host-level
// VF pool maintenance begins), neither RunOnce nor CheckNow may start card 1.
func TestUnavailableDuringMultiCardLoopStopsRemainingCards(t *testing.T) {
	t.Run("RunOnce", func(t *testing.T) {
		now, _ := clock(t)
		var unavailable atomic.Bool
		var attempted []string
		r := New(Config{
			Cards: func(context.Context) []Card { return cards("a", "b", "c") },
			Try: func(_ context.Context, card Card) error {
				attempted = append(attempted, card.Ident)
				if card.Ident == "a" {
					unavailable.Store(true)
				}
				return nil
			},
			Unavailable: func() string {
				if unavailable.Load() {
					return "VF pool maintenance in progress"
				}
				return ""
			},
			Now: now,
		})
		r.RunOnce(t.Context())
		if len(attempted) != 1 || attempted[0] != "a" {
			t.Fatalf("attempted = %v, want only [a]", attempted)
		}
		if got := r.Skipped(); got != "VF pool maintenance in progress" {
			t.Fatalf("Skipped() = %q, want maintenance reason", got)
		}
		skips := r.Skips()
		if skips["b"].Reason != SkipUnavailable || skips["c"].Reason != SkipUnavailable {
			t.Fatalf("remaining cards skips = %+v, want SkipUnavailable", skips)
		}
	})

	t.Run("CheckNow", func(t *testing.T) {
		now, _ := clock(t)
		var unavailable atomic.Bool
		var attempted []string
		r := New(Config{
			Cards: func(context.Context) []Card { return cards("a", "b") },
			Try: func(_ context.Context, card Card) error {
				attempted = append(attempted, card.Ident)
				if card.Ident == "a" {
					unavailable.Store(true)
				}
				return nil
			},
			Unavailable: func() string {
				if unavailable.Load() {
					return "VF pool maintenance in progress"
				}
				return ""
			},
			Interval: time.Hour,
			Now:      now,
		})
		r.CheckNow(t.Context(), map[string]bool{"a": true, "b": true})
		if len(attempted) != 1 || attempted[0] != "a" {
			t.Fatalf("CheckNow attempted = %v, want only [a]", attempted)
		}
	})
}

// Even when WaitIdleAll fires after Unavailable() already returned "" and
// before beginAttempt acquires attempts.mu (e.g., while Foreign/Busy runs),
// WaitIdleAll's monotonic lastYieldAll fence suppresses Try under the same lock.
func TestWaitIdleAllFencesTOCTOUBetweenUnavailableAndBeginAttempt(t *testing.T) {
	now, _ := clock(t)
	var r *Runner
	var tried atomic.Bool
	var waited atomic.Bool
	r = New(Config{
		Cards: func(context.Context) []Card { return cards("a") },
		Busy: func(Card) bool {
			if waited.CompareAndSwap(false, true) {
				if !r.WaitIdleAll(t.Context(), time.Second) {
					t.Error("WaitIdleAll returned false on idle runner")
				}
			}
			return false
		},
		Try: func(context.Context, Card) error {
			tried.Store(true)
			return errors.New("Try must not run after WaitIdleAll fenced the wave")
		},
		Interval: time.Hour,
		Now:      now,
	})
	r.RunOnce(t.Context())
	if !waited.Load() {
		t.Fatal("Busy hook did not run")
	}
	if tried.Load() {
		t.Fatal("Try launched after WaitIdleAll returned true")
	}
	if outcomes := r.Outcomes(); len(outcomes) != 0 {
		t.Fatalf("outcomes = %+v, want none", outcomes)
	}
}
