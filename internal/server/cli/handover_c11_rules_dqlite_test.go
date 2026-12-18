//go:build linux && dqlite && hamatrix

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHandoverC11MeasuresFromLatestTakeover verifies that C11 measures the
// first health check within one round against the latest leadership term start
// when leadership moved again during the checks, while still rejecting any
// non-ok probe after the event and any check later than one round after the
// latest takeover.
func TestHandoverC11MeasuresFromLatestTakeover(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	since := now.Add(-3 * time.Minute)
	initialLedAt := now.Add(-2 * time.Minute)
	secondTakeover := initialLedAt.Add(79 * time.Second) // +1m19s after initial takeover

	writeTermLog := func(t *testing.T, starts ...time.Time) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "server.log")
		var b strings.Builder
		for _, at := range starts {
			fmt.Fprintf(&b, "time=%s level=INFO msg=\"starting controller on local database leader\"\n", at.Format(time.RFC3339Nano))
		}
		if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	healthHandler := func(status string, probes ...map[string]any) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"health": map[string]any{
					"status": status,
					"recent": probes,
				},
			})
		}
	}

	runC11 := func(t *testing.T, logTimes [][]time.Time, handler http.HandlerFunc) error {
		t.Helper()
		var members []*fakeMember
		for i, times := range logTimes {
			m := newFakeMember(t, fmt.Sprintf("m%d", i), handler)
			m.log = writeTermLog(t, times...)
			members = append(members, m)
		}
		c := fakeCluster(members...)
		c.ledAt = initialLedAt
		probes := c.rowProbes(1, 7)
		if probes[0].row != "C11" {
			t.Fatalf("first probe = %q, want C11", probes[0].row)
		}
		return probes[0].check(t, since)
	}

	t.Run("no second handover fails when first check is 1m19s late", func(t *testing.T) {
		err := runC11(t,
			[][]time.Time{{initialLedAt.Add(-30 * time.Second)}, {}},
			healthHandler("ok", map[string]any{"at_ms": secondTakeover.UnixMilli(), "status": "ok", "http_status": 200}),
		)
		if err == nil || !strings.Contains(err.Error(), "more than one round") {
			t.Fatalf("err = %v, want more than one round failure", err)
		}
	})

	t.Run("second handover measures from latest takeover and passes within one round", func(t *testing.T) {
		err := runC11(t,
			[][]time.Time{{initialLedAt.Add(-30 * time.Second)}, {secondTakeover}},
			healthHandler("ok", map[string]any{"at_ms": secondTakeover.Add(2 * time.Second).UnixMilli(), "status": "ok", "http_status": 200}),
		)
		if err != nil {
			t.Fatalf("unexpected error after second handover: %v", err)
		}
	})

	t.Run("second handover still fails when new leader checks more than one round late", func(t *testing.T) {
		err := runC11(t,
			[][]time.Time{{initialLedAt.Add(-30 * time.Second)}, {secondTakeover}},
			healthHandler("ok", map[string]any{"at_ms": secondTakeover.Add(time.Minute + 20*time.Second).UnixMilli(), "status": "ok", "http_status": 200}),
		)
		if err == nil || !strings.Contains(err.Error(), "more than one round") {
			t.Fatalf("err = %v, want more than one round failure", err)
		}
	})

	t.Run("second handover still rejects a failed probe after since", func(t *testing.T) {
		err := runC11(t,
			[][]time.Time{{initialLedAt.Add(-30 * time.Second)}, {secondTakeover}},
			healthHandler("ok",
				map[string]any{"at_ms": initialLedAt.Add(5 * time.Second).UnixMilli(), "status": "failed", "http_status": 503},
				map[string]any{"at_ms": secondTakeover.Add(2 * time.Second).UnixMilli(), "status": "ok", "http_status": 200},
			),
		)
		if err == nil || !strings.Contains(err.Error(), "ended failed") {
			t.Fatalf("err = %v, want failed probe error", err)
		}
	})
}
