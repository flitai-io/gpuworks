package gpu

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPrivateParserTimeoutDoesNotMarkTheDriverSlow(t *testing.T) {
	queryTimings(t, 200*time.Millisecond, 5*time.Second, time.Minute)
	const name = "gw-private-parser-slow-smi"
	_, _ = countingCLI(t, name)

	out, err := QueryVendorCLI(t.Context(), name, "q")
	if err != nil || out != "answer 1\n" {
		t.Fatalf("public warm-up: out=%q err=%v", out, err)
	}

	parserEntered := make(chan struct{})
	releaseParser := make(chan struct{})
	var releaseOnce sync.Once
	unblockParser := func() {
		releaseOnce.Do(func() { close(releaseParser) })
	}
	t.Cleanup(unblockParser)

	privateOut := make(chan string, 1)
	pending := vendorCLI{name: name}.startPrivateQuery([]string{"q"}, func(out string, _ time.Time, _ time.Time, _ error) {
		privateOut <- out
		close(parserEntered)
		<-releaseParser
	})

	<-parserEntered
	pending.outwaited()
	if VendorCLISlow(name) {
		t.Fatal("private parser wait marked the driver slow")
	}

	unblockParser()
	<-pending.done
	if got := <-privateOut; got != "answer 2\n" {
		t.Fatalf("private query out=%q", got)
	}
	if VendorCLISlow(name) {
		t.Fatal("private parser wait left the driver slow")
	}

	out, err = QueryVendorCLI(t.Context(), name, "q")
	if err != nil || out != "answer 3\n" {
		t.Fatalf("public query after private wait: out=%q err=%v", out, err)
	}
	waitIdle(t, name)
}

func TestQueryCacheSeparatesCommandEnvironments(t *testing.T) {
	queryTimings(t, 2*time.Second, 5*time.Second, time.Minute)
	const name = "gw-env-cache-smi"
	dir := fakeCLI(t, name, `printf '%s\n' "$GW_QUERY_ENV"`)
	tool := filepath.Join(dir, name)
	cliA := vendorCLI{name: tool, env: []string{"GW_QUERY_ENV=A"}}
	cliB := vendorCLI{name: tool, env: []string{"GW_QUERY_ENV=B"}}

	out, err := cliA.query(t.Context(), false, "q")
	if err != nil || out != "A\n" {
		t.Fatalf("environment A warm-up: out=%q err=%v", out, err)
	}

	vendorQueries.Lock()
	b := vendorBinaryLocked(tool)
	select {
	case b.slot <- struct{}{}:
	default:
		vendorQueries.Unlock()
		t.Fatal("binary slot was already occupied")
	}
	b.outwaited = true
	vendorQueries.Unlock()

	var releaseOnce sync.Once
	releaseSlot := func() {
		releaseOnce.Do(func() { <-b.slot })
	}
	t.Cleanup(releaseSlot)

	ctxB, cancelB := context.WithTimeout(t.Context(), 150*time.Millisecond)
	_, err = cliB.query(ctxB, false, "q")
	cancelB()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("environment B read another environment's cache: err=%v", err)
	}

	ctxA, cancelA := context.WithTimeout(t.Context(), 500*time.Millisecond)
	out, err = cliA.query(ctxA, false, "q")
	cancelA()
	if err != nil || out != "A\n" {
		t.Fatalf("environment A cache: out=%q err=%v", out, err)
	}

	releaseSlot()
	waitIdle(t, name)
}

// A change to a device applies to every cached view of the same CLI.
func TestInvalidateVendorCLIIncludesCommandEnvironments(t *testing.T) {
	queryTimings(t, time.Second, 5*time.Second, time.Minute)
	const name = "gw-env-invalidate-smi"
	dir, _ := countingCLI(t, name)
	cli := vendorCLI{name: filepath.Join(dir, name), env: []string{"GW_QUERY_ENV=A"}}
	for _, stdoutOnly := range []bool{false, true} {
		if _, err := cli.query(t.Context(), stdoutOnly, "q"); err != nil {
			t.Fatal(err)
		}
	}

	// A slow driver would serve a cached result immediately.
	InvalidateVendorCLI(name)
	for i, stdoutOnly := range []bool{false, true} {
		vendorQueries.Lock()
		vendorBinaryLocked(name).outwaited = true
		vendorQueries.Unlock()
		out, err := cli.query(t.Context(), stdoutOnly, "q")
		if want := []string{"answer 3\n", "answer 4\n"}[i]; err != nil || out != want {
			t.Errorf("stdoutOnly=%t: got %q, %v, want %q", stdoutOnly, out, err, want)
		}
		waitIdle(t, name)
	}
}

func TestPrivateQueryTimeoutLogsOnlyTheToolAndDuration(t *testing.T) {
	queryTimings(t, 100*time.Millisecond, time.Second, time.Minute)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	const name = "gpu-private-timeout"
	dir := fakeCLI(t, name, `echo "sensitive-output"
echo "sensitive-diagnostic" >&2
exec /bin/sleep 30`)
	tool := filepath.Join(dir, name)
	var queryErr error
	pending := vendorCLI{name: tool, env: []string{"TEST=sensitive-env"}}.startPrivateQuery([]string{"sensitive-argument"}, func(_ string, _, _ time.Time, err error) {
		queryErr = err
	})
	<-pending.done
	if !IsCLIUnresponsive(queryErr) {
		t.Fatalf("driver did not time out: %v", queryErr)
	}
	line := logs.String()
	if strings.Contains(line, "sensitive-") || strings.Contains(line, dir) {
		t.Fatal("private query timeout logged private data")
	}
	if !strings.Contains(line, `"level":"WARN"`) || !strings.Contains(line, `"command":"`+name+`"`) || !strings.Contains(line, `"took":`) {
		t.Fatal("missing driver timeout warning, tool name or duration")
	}
}
