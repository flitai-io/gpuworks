package gpu

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// queryTimings shortens the query clocks for one test and gives it an empty
// query table.
func queryTimings(t *testing.T, wait, limit, maxAge time.Duration) {
	t.Helper()
	oldWait, oldLimit, oldAge := vendorCLITimeout, vendorQueryLimit, vendorQueryMaxAge
	vendorCLITimeout, vendorQueryLimit, vendorQueryMaxAge = wait, limit, maxAge
	reset := func() {
		vendorQueries.Lock()
		vendorQueries.byKey = map[vendorQueryKey]*vendorQuery{}
		vendorQueries.binaries = map[string]*vendorBinary{}
		vendorQueries.Unlock()
	}
	reset()
	t.Cleanup(func() {
		// Background queries read the clocks; let them finish first.
		waitIdle(t, "")
		vendorCLITimeout, vendorQueryLimit, vendorQueryMaxAge = oldWait, oldLimit, oldAge
		reset()
	})
}

// countingCLI installs a fake CLI that logs each start and prints its start
// number, sleeping for the duration in the file "delay" (seconds, default 0).
func countingCLI(t *testing.T, name string) (dir string, starts func() int) {
	t.Helper()
	dir = fakeCLI(t, name, `d="$(dirname "$0")"
echo "start $* $(date +%s.%N)" >> "$d/starts"
n=$(grep -c . "$d/starts")
[ -e "$d/delay" ] && sleep "$(cat "$d/delay")"
[ -e "$d/fail" ] && { echo "boom"; exit 3; }
echo "answer $n"
`)
	return dir, func() int {
		raw, _ := os.ReadFile(filepath.Join(dir, "starts"))
		return strings.Count(string(raw), "start ")
	}
}

func setDelay(t *testing.T, dir, seconds string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "delay"), []byte(seconds), 0o644); err != nil {
		t.Fatal(err)
	}
}

// waitIdle waits until no query of name (of any CLI when empty) runs.
func waitIdle(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		vendorQueries.Lock()
		busy := false
		for key, b := range vendorQueries.binaries {
			if (name == "" || key == binaryKey(name)) && b.pending > 0 {
				busy = true
			}
		}
		vendorQueries.Unlock()
		if !busy {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s queries never finished", name)
}

func TestQueryVendorCLIAnswersFreshWhileTheDriverIsQuick(t *testing.T) {
	queryTimings(t, 2*time.Second, 10*time.Second, time.Minute)
	_, starts := countingCLI(t, "gw-quick-smi")
	for want := 1; want <= 2; want++ {
		out, err := QueryVendorCLI(t.Context(), "gw-quick-smi", "q")
		if err != nil || out != "answer "+string(rune('0'+want))+"\n" || starts() != want {
			t.Fatalf("call %d: out=%q err=%v starts=%d; each call must run its own query", want, out, err, starts())
		}
	}
}

// A slow query outlives its caller instead of being killed; the next caller
// gets its answer while a new query runs, and concurrent callers share one
// process.
func TestQueryVendorCLIServesTheLastAnswerOfASlowDriver(t *testing.T) {
	queryTimings(t, 100*time.Millisecond, 10*time.Second, time.Minute)
	dir, starts := countingCLI(t, "gw-slow-q-smi")
	setDelay(t, dir, "0.4")

	start := time.Now()
	if _, err := QueryVendorCLI(t.Context(), "gw-slow-q-smi", "q"); !IsCLIUnresponsive(err) {
		t.Fatalf("first call without an earlier answer: err = %v", err)
	}
	if took := time.Since(start); took > 300*time.Millisecond {
		t.Fatalf("caller waited %s for a slow query", took)
	}
	waitIdle(t, "gw-slow-q-smi")
	firstDone := time.Now()

	ctx, answered := WithResultTime(t.Context())
	var wg sync.WaitGroup
	outs := make([]string, 5)
	errs := make([]error, 5)
	for i := range outs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], errs[i] = QueryVendorCLI(ctx, "gw-slow-q-smi", "q")
		}()
	}
	wg.Wait()
	for i := range outs {
		if errs[i] != nil || outs[i] != "answer 1\n" {
			t.Fatalf("caller %d: out=%q err=%v; want the finished first answer", i, outs[i], errs[i])
		}
	}
	if at := answered.Oldest(); at.IsZero() || at.After(firstDone) {
		t.Fatalf("answer time = %s, want when the first query finished (by %s)", at, firstDone)
	}
	// The answer is also dated by when its run started: what a 0.4 s run
	// shows may have been read at any point of it, so a caller asking
	// whether the answer can know of something that happened meanwhile
	// compares against the start.
	if began, at := answered.Began(), answered.Oldest(); began.Before(start) || at.Sub(began) < 350*time.Millisecond {
		t.Fatalf("answer run began %s and completed %s, want the first query's whole 0.4 s run from %s", began, at, start)
	}
	waitIdle(t, "gw-slow-q-smi")
	if starts() != 2 {
		t.Fatalf("starts = %d; five concurrent callers must share one new query", starts())
	}
	if out, err := QueryVendorCLI(t.Context(), "gw-slow-q-smi", "q"); err != nil || out != "answer 2\n" {
		t.Fatalf("after the second query finished: out=%q err=%v", out, err)
	}
}

func TestQueryVendorCLIStopsServingAnAnswerPastItsAge(t *testing.T) {
	// The first call only primes an answer, so it may wait as long as a
	// loaded runner needs to start the fake CLI; the 100 ms wait applies to the
	// slow calls after it. The age is long enough that the young answer is
	// still young by the time the second call has waited.
	queryTimings(t, 10*time.Second, 10*time.Second, time.Second)
	dir, _ := countingCLI(t, "gw-aged-smi")
	if _, err := QueryVendorCLI(t.Context(), "gw-aged-smi", "q"); err != nil {
		t.Fatal(err)
	}
	vendorCLITimeout = 100 * time.Millisecond
	setDelay(t, dir, "2")
	if out, err := QueryVendorCLI(t.Context(), "gw-aged-smi", "q"); err != nil || out != "answer 1\n" {
		t.Fatalf("young answer: out=%q err=%v", out, err)
	}
	time.Sleep(1100 * time.Millisecond)
	if _, err := QueryVendorCLI(t.Context(), "gw-aged-smi", "q"); !IsCLIUnresponsive(err) {
		t.Fatalf("answer past its age: err = %v, want unresponsive", err)
	}
}

// A query that finished with an error reports it as is, even when an earlier
// answer exists: only slowness is covered by the last answer.
func TestQueryVendorCLIReportsAFinishedFailure(t *testing.T) {
	queryTimings(t, time.Second, 10*time.Second, time.Minute)
	dir, _ := countingCLI(t, "gw-failing-smi")
	if _, err := QueryVendorCLI(t.Context(), "gw-failing-smi", "q"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fail"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := QueryVendorCLI(t.Context(), "gw-failing-smi", "q")
	var exitErr interface{ ExitCode() int }
	if err == nil || IsCLIUnresponsive(err) || !strings.Contains(out, "boom") {
		t.Fatalf("finished failure: out=%q err=%v", out, err)
	}
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("err = %v, want the exit status", err)
	}
}

// The background query is killed at its own limit, and while one query of a
// binary runs, another query of it waits for its turn instead of joining the
// driver's queue.
func TestQueryVendorCLIRunsOneQueryPerBinaryAndKillsAtTheLimit(t *testing.T) {
	queryTimings(t, 50*time.Millisecond, 500*time.Millisecond, time.Minute)
	dir, starts := countingCLI(t, "gw-limit-smi")
	setDelay(t, dir, "5")
	start := time.Now()
	if _, err := QueryVendorCLI(t.Context(), "gw-limit-smi", "a"); !IsCLIUnresponsive(err) {
		t.Fatalf("a: err = %v", err)
	}
	if _, err := QueryVendorCLI(t.Context(), "gw-limit-smi", "b"); !IsCLIUnresponsive(err) {
		t.Fatalf("b: err = %v", err)
	}
	// Starting the fake CLI takes however long a loaded runner needs, so a
	// has not necessarily run by now; wait for its start, and b, which is
	// queued behind it, must not have run beside it.
	deadline := time.Now().Add(5 * time.Second)
	for starts() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if starts() != 1 {
		t.Fatalf("starts while a runs = %d; b must wait for the binary's slot", starts())
	}
	waitIdle(t, "gw-limit-smi")
	// A kill also waits out the orphaned sleep's hold on the output pipe
	// (WaitDelay, 1s) per query; without the limit they would take 10s.
	if took := time.Since(start); took > 8*time.Second {
		t.Fatalf("queries took %s; the limit must kill them", took)
	}
	if starts() != 2 {
		t.Fatalf("starts = %d, want a then b", starts())
	}
	vendorQueries.Lock()
	err := vendorQueries.byKey[vendorCLI{name: "gw-limit-smi"}.cacheKey(false, "a")].err
	vendorQueries.Unlock()
	if !IsCLIUnresponsive(err) || !strings.Contains(err.Error(), "within 500ms") {
		t.Fatalf("killed query recorded err = %v", err)
	}
}

func TestQueryVendorCLICallerCancellation(t *testing.T) {
	queryTimings(t, time.Second, 10*time.Second, time.Minute)
	dir, _ := countingCLI(t, "gw-cancel-smi")
	setDelay(t, dir, "0.5")
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := QueryVendorCLI(ctx, "gw-cancel-smi", "q"); err != context.Canceled {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	waitIdle(t, "gw-cancel-smi")
	vendorQueries.Lock()
	q := vendorQueries.byKey[vendorCLI{name: "gw-cancel-smi"}.cacheKey(false, "q")]
	out, okAt := q.okOut, q.okAt
	vendorQueries.Unlock()
	if out != "answer 1\n" || okAt.IsZero() {
		t.Fatalf("the cancelled caller's query must still finish for the next caller: out=%q at=%s", out, okAt)
	}
}

// Once a CLI is known to be slow, a caller with an earlier answer is served
// it at once instead of waiting out its time for a query that will not end
// in it; a quick CLI's caller still waits for the fresh answer.
func TestQueryVendorCLIServesASlowCLIsAnswerWithoutWaiting(t *testing.T) {
	// The wait is what separates a quick query from a slow one, so it must
	// leave a loaded runner room to start the quick fake CLI inside it.
	queryTimings(t, time.Second, 10*time.Second, time.Minute)
	dir, _ := countingCLI(t, "gw-known-slow-smi")
	if _, err := QueryVendorCLI(t.Context(), "gw-known-slow-smi", "q"); err != nil {
		t.Fatal(err)
	}
	if VendorCLISlow("gw-known-slow-smi") {
		t.Fatal("a quick CLI counts as slow")
	}
	setDelay(t, dir, "1.5")
	if out, err := QueryVendorCLI(t.Context(), "gw-known-slow-smi", "q"); err != nil || out != "answer 1\n" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if !VendorCLISlow("gw-known-slow-smi") {
		t.Fatal("a query running past the wait must mark the CLI slow")
	}
	start := time.Now()
	if out, err := QueryVendorCLI(t.Context(), "gw-known-slow-smi", "q"); err != nil || out != "answer 1\n" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("caller of a known-slow CLI waited %s", took)
	}
	waitIdle(t, "gw-known-slow-smi")
	if !VendorCLISlow("gw-known-slow-smi") {
		t.Fatal("a finished slow query must keep the CLI slow")
	}
	setDelay(t, dir, "0")
	// The next query is quick; once it has finished the CLI is no longer slow.
	QueryVendorCLI(t.Context(), "gw-known-slow-smi", "q")
	waitIdle(t, "gw-known-slow-smi")
	if VendorCLISlow("gw-known-slow-smi") {
		t.Fatal("a quick query must clear the slow mark")
	}
}

// A caller whose wait ran out leaves the CLI marked slow when it returns,
// whatever the query's own clock says: the query takes its start time only
// once it holds the binary's slot, which on a loaded machine is later than
// the caller began to wait, so "running past the wait" by that clock can
// still be false at the moment the caller gives up (GWKS-852). The query
// here has been asked for and has not taken its start time at all.
func TestQueryVendorCLIMarksTheCLISlowWhenACallersWaitRunsOut(t *testing.T) {
	queryTimings(t, 200*time.Millisecond, 10*time.Second, time.Minute)
	const name = "gw-outwaited-smi"
	countingCLI(t, name)
	key := vendorCLI{name: name}.cacheKey(false, "q")
	notStarted := make(chan struct{})
	vendorQueries.Lock()
	vendorQueries.byKey[key] = &vendorQuery{running: notStarted}
	vendorQueries.binaries[name] = &vendorBinary{slot: make(chan struct{}, 1)}
	vendorQueries.Unlock()
	// forget drops the run that never started, so the next caller starts one.
	forget := func() {
		vendorQueries.Lock()
		vendorQueries.byKey[key].running = nil
		vendorQueries.Unlock()
	}
	t.Cleanup(forget)

	// A caller that stops waiting for its own reason says nothing about the CLI.
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := QueryVendorCLI(cancelled, name, "q"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled caller: err = %v", err)
	}
	if VendorCLISlow(name) {
		t.Fatal("a caller that was cancelled marked the CLI slow")
	}

	if _, err := QueryVendorCLI(t.Context(), name, "q"); !errors.Is(err, ErrCLIUnresponsive) {
		t.Fatalf("a caller with no earlier answer whose wait ran out: err = %v, want ErrCLIUnresponsive", err)
	}
	if !VendorCLISlow(name) {
		t.Fatal("the caller's wait ran out and the CLI is not slow when it returns")
	}

	// The next query of the binary to finish decides again, by how long it
	// ran. Callers now wait a minute, so the fake CLI, which answers at
	// once, is quick however loaded the machine is: the mark is cleared.
	vendorQueries.Lock()
	vendorCLITimeout = time.Minute
	stillSlow := vendorCLISlowLocked(name)
	vendorQueries.Unlock()
	if !stillSlow {
		t.Fatal("the mark of an outwaited caller went before any query finished")
	}
	forget()
	if out, err := QueryVendorCLI(t.Context(), name, "q"); err != nil || out != "answer 1\n" {
		t.Fatalf("the quick query: out=%q err=%v", out, err)
	}
	if VendorCLISlow(name) {
		t.Fatal("a query that finished within the wait must clear the slow mark")
	}
}

// A CLI run by its full path (hy-smi under /opt/dtk/bin when it is not on
// PATH) is tracked as the same binary the runtime check asks about by name.
func TestVendorCLISlowNamesABinaryByItsBaseName(t *testing.T) {
	vendorQueries.Lock()
	vendorQueries.binaries[binaryKey("/opt/dtk/bin/gw-path-smi")] = &vendorBinary{lastTook: vendorCLITimeout + time.Second}
	vendorQueries.Unlock()
	t.Cleanup(func() {
		vendorQueries.Lock()
		delete(vendorQueries.binaries, "gw-path-smi")
		vendorQueries.Unlock()
	})
	if !VendorCLISlow("gw-path-smi") {
		t.Fatal("a slow CLI run by its full path is not slow by its name")
	}
}

// A local query must run directly even with an empty PATH. Check the
// actual executable as well as its output: an absolute env wrapper could
// otherwise pass the test even when the host only has /bin/env.
func TestQueryVendorCLIEnvAppliesToTheCommandOnly(t *testing.T) {
	queryTimings(t, 2*time.Second, 10*time.Second, time.Minute)
	const name = "gw-env-query-tool"
	dir := fakeCLI(t, name, `printf '%s|%s|%s\n' "$GW_SPACES" "$GW_OVERRIDE" "$GW_KEEP"`)
	t.Setenv("PATH", "")
	t.Setenv("GW_SPACES", "")
	t.Setenv("GW_OVERRIDE", "from agent")
	t.Setenv("GW_KEEP", "kept")
	cli := vendorCLI{name: filepath.Join(dir, name), env: []string{"GW_SPACES=hello world", "GW_OVERRIDE=from command"}}
	if cmd := cliCommandEnv(t.Context(), cli.env, cli.name); cmd.Path != cli.name {
		t.Fatalf("local query uses wrapper %q", cmd.Path)
	}
	out, err := cli.query(t.Context(), false)
	if err != nil || out != "hello world|from command|kept\n" {
		t.Fatalf("query out=%q err=%v", out, err)
	}
	if os.Getenv("GW_SPACES") != "" || os.Getenv("GW_OVERRIDE") != "from agent" {
		t.Fatal("query changed the agent environment")
	}
}

// A private query hands only stdout to its parser, never enters the public
// cache, and never logs its output or stderr diagnostics.
func TestPrivateQueryHandsOnlyStdoutToItsParserAndPublishesNothing(t *testing.T) {
	queryTimings(t, 2*time.Second, 10*time.Second, time.Minute)
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	tool := filepath.Join(t.TempDir(), "gw-private-tool")
	script := "#!/bin/sh\necho 'private stdout'\necho 'private diagnostic' >&2\nexit 3\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	type parsed struct {
		out       string
		began, at time.Time
		err       error
	}
	results := make(chan parsed, 1)
	pending := vendorCLI{name: tool}.startPrivateQuery([]string{"--query"}, func(out string, began, at time.Time, err error) {
		results <- parsed{out: out, began: began, at: at, err: err}
	})
	<-pending.done
	got := <-results

	if got.out != "private stdout\n" {
		t.Fatalf("parser stdout = %q, want only stdout", got.out)
	}
	var exitErr interface{ ExitCode() int }
	if !errors.As(got.err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("parser err = %v, want the exit status", got.err)
	}
	if got.began.IsZero() || got.at.Before(got.began) {
		t.Fatalf("parser times began=%s at=%s", got.began, got.at)
	}
	vendorQueries.Lock()
	cached := len(vendorQueries.byKey)
	b := vendorQueries.binaries[binaryKey(tool)]
	pendingCount := 0
	if b != nil {
		pendingCount = b.pending
	}
	vendorQueries.Unlock()
	if cached != 0 || pendingCount != 0 {
		t.Fatalf("private query published: cached=%d pending=%d", cached, pendingCount)
	}
	if logs.Len() != 0 {
		t.Fatalf("private query wrote logs: %s", logs.String())
	}
}

func waitForPath(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not appear", path)
		}
		time.Sleep(time.Millisecond)
	}
}

// A private query and a public query of one binary share its slot: while the
// private query holds it, the public caller waits, and the private answer
// never shows up in the public cache.
func TestPrivateQuerySerializesWithPublicQueriesOfTheSameBinary(t *testing.T) {
	queryTimings(t, time.Second, 10*time.Second, time.Minute)
	dir := t.TempDir()
	tool := filepath.Join(dir, "gw-serial-tool")
	script := `#!/bin/sh
d="$(dirname "$0")"
mkdir "$d/lock" 2>/dev/null || echo "overlap $1" >> "$d/overlap"
echo "start $1" >> "$d/log"
if [ "$1" = hold ]; then
  : > "$d/entered"
  while [ ! -e "$d/release" ]; do sleep 0.005; done
fi
echo "end $1" >> "$d/log"
rmdir "$d/lock" 2>/dev/null
echo "answer $1"
`
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	type parsed struct {
		out string
		err error
	}
	parsedCh := make(chan parsed, 1)
	pending := vendorCLI{name: tool}.startPrivateQuery([]string{"hold"}, func(out string, _ time.Time, _ time.Time, err error) {
		parsedCh <- parsed{out: out, err: err}
	})
	defer os.WriteFile(filepath.Join(dir, "release"), nil, 0o600)
	waitForPath(t, filepath.Join(dir, "entered"))

	vendorQueries.Lock()
	b := vendorQueries.binaries[binaryKey(tool)]
	pendingBefore := 0
	if b != nil {
		pendingBefore = b.pending
	}
	vendorQueries.Unlock()
	if b == nil || pending.binary != b || pendingBefore != 1 {
		t.Fatalf("private query did not take the binary slot: sameBinary=%t pending=%d", pending.binary == b, pendingBefore)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	if out, err := QueryVendorCLI(ctx, tool, "public"); !errors.Is(err, context.DeadlineExceeded) || out != "" {
		t.Fatalf("public query while private holds the slot: out=%q err=%v, want context.DeadlineExceeded", out, err)
	}
	vendorQueries.Lock()
	pendingAfter := b.pending
	byKey := len(vendorQueries.byKey)
	vendorQueries.Unlock()
	if pendingAfter != 2 || byKey != 1 {
		t.Fatalf("public query queued pending=%d cache=%d, want 2 and 1", pendingAfter, byKey)
	}

	if err := os.WriteFile(filepath.Join(dir, "release"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	<-pending.done
	got := <-parsedCh
	if got.err != nil || got.out != "answer hold\n" {
		t.Fatalf("private query result out=%q err=%v", got.out, got.err)
	}
	waitIdle(t, tool)

	rawLog, err := os.ReadFile(filepath.Join(dir, "log"))
	if err != nil {
		t.Fatal(err)
	}
	wantLog := "start hold\nend hold\nstart public\nend public\n"
	if string(rawLog) != wantLog {
		t.Fatalf("commands were not serialized:\n%s\nwant:\n%s", rawLog, wantLog)
	}
	if _, err := os.Stat(filepath.Join(dir, "overlap")); err == nil {
		t.Fatal("private and public queries ran at the same time")
	}
	vendorQueries.Lock()
	defer vendorQueries.Unlock()
	for key, q := range vendorQueries.byKey {
		if strings.Contains(q.out, "answer hold") || strings.Contains(q.okOut, "answer hold") {
			t.Fatalf("private output entered public cache for %q", key.name)
		}
	}
}

func TestInvalidateVendorCLIDropsCachedAndDetachesInFlight(t *testing.T) {
	queryTimings(t, time.Second, 10*time.Second, time.Minute)
	dir, starts := countingCLI(t, "gw-inv-smi")
	otherDir, _ := countingCLI(t, "gw-other-smi")
	fullExe := filepath.Join(dir, "gw-inv-smi")
	otherExe := filepath.Join(otherDir, "gw-other-smi")

	if out, err := QueryVendorCLIStdout(t.Context(), fullExe, "-q"); err != nil || out != "answer 1\n" {
		t.Fatalf("initial stdout query = %q err=%v", out, err)
	}
	if out, err := QueryVendorCLI(t.Context(), otherExe, "-q"); err != nil || out != "answer 1\n" {
		t.Fatalf("other query = %q err=%v", out, err)
	}

	// Mark both binaries slow so cached answers would be returned immediately.
	vendorQueries.Lock()
	vendorBinaryLocked(fullExe).outwaited = true
	vendorBinaryLocked(otherExe).outwaited = true
	vendorQueries.Unlock()

	// Invalidate by base name; only gw-inv-smi entries are dropped.
	InvalidateVendorCLI("gw-inv-smi")

	if out, err := QueryVendorCLI(t.Context(), otherExe, "-q"); err != nil || out != "answer 1\n" {
		t.Fatalf("unrelated binary was invalidated: out=%q err=%v", out, err)
	}
	if out, err := QueryVendorCLIStdout(t.Context(), fullExe, "-q"); err != nil || out != "answer 2\n" {
		t.Fatalf("invalidated binary served stale cache: out=%q err=%v", out, err)
	}

	// Start a slow in-flight query, invalidate while it is running, and verify
	// a subsequent query runs fresh after the detached run releases the slot
	// rather than reusing the pre-invalidation run's result.
	setDelay(t, dir, "0.4")
	inflightDone := make(chan string, 1)
	go func() {
		out, _ := QueryVendorCLIStdout(t.Context(), fullExe, "-q")
		inflightDone <- out
	}()
	deadline := time.Now().Add(2 * time.Second)
	for starts() < 3 {
		if time.Now().After(deadline) {
			t.Fatalf("in-flight query never entered fake CLI (starts=%d)", starts())
		}
		time.Sleep(5 * time.Millisecond)
	}
	InvalidateVendorCLI(fullExe)
	setDelay(t, dir, "0")
	after, err := QueryVendorCLIStdout(t.Context(), fullExe, "-q")
	before := <-inflightDone
	if err != nil || before != "answer 3\n" || after != "answer 4\n" {
		t.Fatalf("in-flight detachment failed: before=%q after=%q err=%v", before, after, err)
	}
	waitIdle(t, "")
}
