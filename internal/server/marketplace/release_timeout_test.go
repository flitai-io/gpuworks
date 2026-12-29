package marketplace

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

func TestReleaseReadTimeoutStrictlyExceedsCatalogClientTimeout(t *testing.T) {
	if releaseReadTimeout <= catalogClientTimeout {
		t.Fatalf("releaseReadTimeout (%v) must strictly exceed catalogClientTimeout (%v) for 4-step live release verification", releaseReadTimeout, catalogClientTimeout)
	}
	if releaseReadTimeout < 4*catalogClientTimeout {
		t.Fatalf("releaseReadTimeout (%v) should cover 4 sequential GETs (>= 4 * %v)", releaseReadTimeout, catalogClientTimeout)
	}
}

func TestLiveReleaseMultiStepCompletesPastSingleRequestTimeout(t *testing.T) {
	// Each of the 4 sequential GETs (keys, revocations, manifest, display) takes
	// 120ms (< catalogClientTimeout=250ms), totaling ~480ms (> 250ms). With the
	// old releaseReadTimeout == catalogClientTimeout this failed mid-verification.
	withCatalogTimeouts(t, 250*time.Millisecond, 5*time.Second, 5*time.Second, 4*250*time.Millisecond)
	l := newReleaseLab(t)
	l.p.catalog.client.Timeout = catalogClientTimeout
	l.hook.Store(func(w http.ResponseWriter, r *http.Request) bool {
		select {
		case <-time.After(120 * time.Millisecond):
		case <-r.Context().Done():
			return true
		}
		return false
	})

	v, err := l.p.PlanDetail(t.Context(), l.ref, dto.CommunityCatalogAccess{Account: 7})
	check(t, err)
	if got, ok := v.(dto.CommunityReleaseDetail); !ok || got.CommunityRelease != l.ref {
		t.Fatalf("unexpected release detail: %T %+v", v, v)
	}
}

func TestLargeSlowRevocationsStreamUsesIdleAndOuterBudgets(t *testing.T) {
	withCatalogTimeouts(t, 200*time.Millisecond, 5*time.Second, 5*time.Second, 5*time.Second)
	l := newReleaseLab(t)
	l.p.catalog.client.Timeout = catalogClientTimeout

	// Build a valid signed revocations document (~256 KiB) streamed in 8 chunks
	// separated by 50ms (~350ms total > catalogClientTimeout=200ms, while each
	// gap 50ms < 200ms idle budget).
	items := make([]Revocation, 0, 2000)
	for i := range 2000 {
		items = append(items, Revocation{
			PlanID:    fmt.Sprintf("P%05d", i),
			ReleaseID: fmt.Sprintf("R%05d", i),
			Reason:    strings.Repeat("revoked ", 8),
			RevokedAt: testNow.Add(-time.Minute),
		})
	}
	largeRev := l.a.revocations(t, 2, items)

	var stall atomic.Bool
	l.hook.Store(func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != revPath {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(largeRev)))
		chunks := 8
		step := max(len(largeRev)/chunks, 1)
		for off, i := 0, 0; off < len(largeRev); off, i = off+step, i+1 {
			end := min(off+step, len(largeRev))
			if _, err := w.Write(largeRev[off:end]); err != nil {
				return true
			}
			_ = http.NewResponseController(w).Flush()
			if stall.Load() && i == 1 {
				<-r.Context().Done()
				return true
			}
			if end < len(largeRev) {
				select {
				case <-r.Context().Done():
					return true
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
		return true
	})

	// Slow-but-making-progress revocations transfer must succeed past catalogClientTimeout.
	v, err := l.p.PlanDetail(t.Context(), l.ref, dto.CommunityCatalogAccess{Account: 8})
	if err != nil {
		t.Fatalf("slow streaming revocations.json failed: %v", err)
	}
	if got, ok := v.(dto.CommunityReleaseDetail); !ok || got.CommunityRelease != l.ref {
		t.Fatalf("unexpected release detail: %T %+v", v, v)
	}

	// Mid-body stall on revocations.json must abort promptly at the idle budget
	// (~200ms), well before the 5s outer budget.
	stall.Store(true)
	snap, err := l.p.catalog.snapshot(t.Context(), flitai)
	check(t, err)
	started := time.Now()
	_, err = l.p.catalog.refreshStreams(t.Context(), snap, false)
	elapsed := time.Since(started)
	if !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("stalled revocations.json err = %v, want ErrUnavailable wrapping context.DeadlineExceeded", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("stalled revocations.json took %v, expected idle timeout (~200ms, well under 5s outer budget)", elapsed)
	}
}
