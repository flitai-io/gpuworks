package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/commandlog"
	"gpuworks.ai/gpuworks/internal/proto"
)

// delayedStartupLogDriver delays the first startup-stage log read so a test
// can hold it across a health probe while the engine becomes ready.
type delayedStartupLogDriver struct {
	*livenessDriver
	output        string
	holdFirst     bool
	ignoreCancel  bool
	stageCalls    atomic.Int32
	stageActive   atomic.Int32
	stageMax      atomic.Int32
	stops         atomic.Int32
	removes       atomic.Int32
	stageStarted  chan struct{}
	stageReturned chan struct{}
	release       chan struct{}
	releaseOnce   sync.Once
}

func newDelayedStartupLogDriver(output string, holdFirst, ignoreCancel bool) *delayedStartupLogDriver {
	return &delayedStartupLogDriver{
		livenessDriver: newLivenessDriver(),
		output:         output,
		holdFirst:      holdFirst,
		ignoreCancel:   ignoreCancel,
		stageStarted:   make(chan struct{}),
		stageReturned:  make(chan struct{}),
		release:        make(chan struct{}),
	}
}

func (d *delayedStartupLogDriver) unblock() {
	d.releaseOnce.Do(func() { close(d.release) })
}

func (d *delayedStartupLogDriver) Logs(ctx context.Context, id string, follow bool, tail int) (io.ReadCloser, error) {
	// The startup stage reads the exit-sized tail; other diagnostics use
	// smaller tails and must not consume the held stage sample.
	if tail != exitTailLines {
		return io.NopCloser(strings.NewReader(d.output)), nil
	}
	active := d.stageActive.Add(1)
	defer d.stageActive.Add(-1)
	for {
		max := d.stageMax.Load()
		if active <= max || d.stageMax.CompareAndSwap(max, active) {
			break
		}
	}
	first := d.stageCalls.Add(1) == 1
	if first {
		close(d.stageStarted)
		if d.holdFirst {
			if d.ignoreCancel {
				<-d.release
			} else {
				select {
				case <-ctx.Done():
					close(d.stageReturned)
					return nil, ctx.Err()
				case <-d.release:
				}
			}
		}
		close(d.stageReturned)
	}
	return io.NopCloser(strings.NewReader(d.output)), nil
}

func (d *delayedStartupLogDriver) Stop(ctx context.Context, id string) error {
	d.stops.Add(1)
	return d.livenessDriver.Stop(ctx, id)
}

func (d *delayedStartupLogDriver) Remove(ctx context.Context, id string) error {
	d.removes.Add(1)
	return d.livenessDriver.Remove(ctx, id)
}

func closedPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

// go test ./internal/agent/engine -run '^TestStartupHealth(Diagnostic|Waiting)' -count=1
func TestStartupHealthDiagnosticKeepsLastHTTPObservation(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := http.StatusServiceUnavailable
		if calls.Add(1) > 1 {
			code = http.StatusBadGateway
		}
		w.WriteHeader(code)
		fmt.Fprint(w, "secret-engine-response")
	}))
	defer server.Close()
	driver := newLivenessDriver()
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-evidence-http", serverPort(t, server))
	spec.StartTimeout, spec.HealthPath = 3, "/health?api_key=secret-health-query"
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if e.probeAndReport(t.Context(), spec, name) {
		t.Fatal("HTTP failure declared the engine ready")
	}
	failed := log.states(proto.InstFailed)
	if len(failed) != 1 || calls.Load() != 2 {
		t.Fatalf("calls=%d reports=%+v", calls.Load(), log.snapshot())
	}
	message := failed[0].Message
	if f := failed[0].RuntimeFailure; f == nil || f.Code != proto.ErrorEngineHealthTimeout || f.Phase != proto.PhaseHealthCheck ||
		!strings.Contains(f.Detail, "HTTP 502") || strings.Contains(f.Detail, "observed_at") || strings.Contains(f.Detail, "secret-") {
		t.Fatalf("runtime failure = %+v", f)
	}
	for _, want := range []string{"health check timed out", "from=node", fmt.Sprintf("http://127.0.0.1:%d/health", spec.APIPort), "HTTP 502", "observed_at="} {
		if !strings.Contains(message, want) {
			t.Errorf("message %q lacks %q", message, want)
		}
	}
	if strings.Contains(message, "secret-") || strings.Contains(message, "HTTP 503") {
		t.Fatalf("body/query secret or old result leaked: %s", message)
	}
	_, stamp, ok := strings.Cut(message, "observed_at=")
	if !ok {
		t.Fatal("missing sampled time")
	}
	stamp = strings.Fields(stamp)[0]
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil || at.Before(started) || at.After(time.Now()) {
		t.Fatalf("last observation time %q: %v", stamp, err)
	}
}

func TestStartupHealthDiagnosticIdentifiesRefusedLocalConnection(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	driver := newLivenessDriver()
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-evidence-refused", port)
	spec.StartTimeout = 1
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	if e.probeAndReport(t.Context(), spec, name) {
		t.Fatal("closed port declared the engine ready")
	}
	failed := log.states(proto.InstFailed)
	if len(failed) != 1 || !strings.Contains(failed[0].Message, "connection_refused") || !strings.Contains(failed[0].Message, "from=node") {
		t.Fatalf("lost local transport failure: %+v", log.snapshot())
	}
}

func TestStartupHealthDiagnosticKeepsRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	driver := newLivenessDriver()
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-evidence-timeout", serverPort(t, server))
	spec.StartTimeout = 1
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	if e.probeAndReport(t.Context(), spec, name) {
		t.Fatal("non-answering endpoint declared the engine ready")
	}
	failed := log.states(proto.InstFailed)
	if len(failed) != 1 || !strings.Contains(failed[0].Message, "result=timeout") || !strings.Contains(failed[0].Message, "observed_at=") {
		t.Fatalf("request timeout lost: %+v", log.snapshot())
	}
}

func TestStartupHealthWaitingUsesStableLastResultAndCancellationDoesNotFail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer server.Close()
	driver := newLivenessDriver()
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-evidence-waiting", serverPort(t, server))
	spec.StartTimeout = 60
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- e.probeAndReport(ctx, spec, name) }()
	deadline := time.NewTimer(26 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waits []string
		for _, s := range log.snapshot() {
			if s.Phase == proto.PhaseHealthCheck {
				waits = append(waits, s.Message)
			}
		}
		if len(waits) >= 2 {
			cancel()
			if <-done {
				t.Fatal("cancelled startup declared ready")
			}
			if waits[0] != waits[1] || !strings.Contains(waits[0], "HTTP 503") || !strings.Contains(waits[0], "from=node") || strings.Contains(waits[0], "observed_at=") {
				t.Fatalf("waiting messages lose context or change for clock ticks: %q", waits)
			}
			if len(log.states(proto.InstFailed)) != 0 {
				t.Fatalf("cancellation reported engine failure: %+v", log.snapshot())
			}
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("did not receive two bounded-cadence health reports")
		case <-ticker.C:
		}
	}
}

// A start that waits minutes for its engine has nothing but the transport
// result to show until the engine binds its API port: connection_refused says
// neither what it is doing nor whether it is progressing. The wait message
// also carries what the engine last printed, redacted, so a slow start (a
// model whose native context is far larger than the card fitting or
// compiling) reads as its real stage rather than only a refused connection.
//
// go test ./internal/agent/engine -run '^TestStartupHealthWaitingNamesTheEngineStage(ForFreshStart|NotForAdoption)$' -count=1
func TestStartupHealthWaitingNamesTheEngineStageForFreshStart(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	driver := newLivenessDriver()
	driver.logs = "Loading model weights\nUsing max model len 262144 (token hf_abcdefghijklmnopqrstuvwxyz0123)\n"
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-engine-stage", port)
	spec.StartTimeout = 60
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- e.probeAndReportStartup(ctx, spec, name, true, true) }()
	deadline := time.NewTimer(26 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waits []string
		for _, s := range log.snapshot() {
			if s.State == proto.InstStarting && s.Phase == proto.PhaseHealthCheck {
				waits = append(waits, s.Message)
			}
		}
		if len(waits) >= 2 {
			cancel()
			if <-done {
				t.Fatal("cancelled startup declared ready")
			}
			if waits[0] != "waiting for engine health" {
				t.Fatalf("initial report = %q, want the generic startup report", waits[0])
			}
			if waits[1] != waits[len(waits)-1] {
				t.Fatalf("the stage changed for clock ticks: %q", waits)
			}
			if !strings.Contains(waits[1], "result=connection_refused") || !strings.Contains(waits[1], "engine log: Using max model len 262144") {
				t.Fatalf("waiting message hides the engine stage: %q", waits[1])
			}
			if strings.Contains(waits[1], "hf_") {
				t.Fatalf("engine log line kept a token: %q", waits[1])
			}
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("did not receive two health reports naming the engine stage")
		case <-ticker.C:
		}
	}
}

// An adopted container may already have served. Its runtime tail has no
// startup boundary, so old serving output must not be shown as current stage;
// the transport diagnostic remains intact.
//
// go test ./internal/agent/engine -run '^TestStartupHealthWaitingNamesTheEngineStageNotForAdoption$' -count=1
func TestStartupHealthWaitingNamesTheEngineStageNotForAdoption(t *testing.T) {
	driver := newDelayedStartupLogDriver("old completed request: GET /v1/chat/completions 200\n", false, false)
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-stage-adopted", closedPort(t))
	spec.StartTimeout = 60
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- e.probeAndReportStartup(ctx, spec, name, false, false) }()
	deadline := time.NewTimer(13 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var waits []string
		for _, s := range log.snapshot() {
			if s.State == proto.InstStarting && s.Phase == proto.PhaseHealthCheck {
				waits = append(waits, s.Message)
			}
		}
		if len(waits) >= 1 {
			cancel()
			if <-done {
				t.Fatal("cancelled adoption declared ready")
			}
			if !strings.Contains(waits[0], "result=connection_refused") {
				t.Fatalf("adopted wait lost transport diagnostic: %q", waits[0])
			}
			if strings.Contains(waits[0], "engine log:") || strings.Contains(waits[0], "completed request") {
				t.Fatalf("adopted wait showed old serving output as startup stage: %q", waits[0])
			}
			if driver.stageCalls.Load() != 0 {
				t.Fatalf("adoption read the runtime tail %d times, want 0", driver.stageCalls.Load())
			}
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("did not receive an adopted wait report")
		case <-ticker.C:
		}
	}
}

// A slow runtime log read must not hold the readiness loop past the startup
// deadline. The engine becomes healthy while a stage sample is still pending;
// the probe must report running without failing or reclaiming the container.
//
// go test ./internal/agent/engine -run '^TestStartupHealthStageReadDoesNotDelayReadiness$' -count=1
func TestStartupHealthStageReadDoesNotDelayReadiness(t *testing.T) {
	driver := newDelayedStartupLogDriver("Loading weights\n", true, true)
	e, log := newLivenessEngine(t, driver)
	port := closedPort(t)
	spec := runningSpec("health-stage-delayed", port)
	spec.StartTimeout = 6
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() { done <- e.probeAndReport(t.Context(), spec, name) }()
	select {
	case <-driver.stageStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("startup stage read was not started")
	}
	// The sample is held longer than the whole startup budget. The readiness
	// loop must observe the healthy endpoint before that budget expires.
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = server.Serve(listener) }()
	defer server.Close()
	select {
	case running := <-done:
		if !running {
			t.Fatal("healthy engine was not reported running")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("blocked stage read delayed readiness")
	}
	if failed := log.states(proto.InstFailed); len(failed) != 0 {
		t.Fatalf("healthy engine reported failed: %+v", failed)
	}
	if stops, removes := driver.stops.Load(), driver.removes.Load(); stops != 0 || removes != 0 {
		t.Fatalf("healthy engine was reclaimed: stops=%d removes=%d", stops, removes)
	}
	driver.unblock()
	select {
	case <-driver.stageReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("stage reader did not exit after the start ended")
	}
}

// A pending stage read is cancelled on exit and must not publish a starting
// report after the caller has cancelled startup.
//
// go test ./internal/agent/engine -run '^TestStartupHealthStageReadIsCancelledWithoutLateReport$' -count=1
func TestStartupHealthStageReadIsCancelledWithoutLateReport(t *testing.T) {
	driver := newDelayedStartupLogDriver("Loading weights\n", true, false)
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-stage-cancelled", closedPort(t))
	spec.StartTimeout = 60
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan bool, 1)
	go func() { done <- e.probeAndReport(ctx, spec, name) }()
	select {
	case <-driver.stageStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("startup stage read was not started")
	}
	before := len(log.states(proto.InstStarting))
	cancel()
	if <-done {
		t.Fatal("cancelled startup declared ready")
	}
	select {
	case <-driver.stageReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("stage reader was not cancelled")
	}
	time.Sleep(100 * time.Millisecond)
	if got := len(log.states(proto.InstStarting)); got != before {
		t.Fatalf("cancelled stage read published a late starting report: before=%d after=%d", before, got)
	}
	if failed := log.states(proto.InstFailed); len(failed) != 0 {
		t.Fatalf("cancellation reported failure: %+v", failed)
	}
	if calls := driver.stageCalls.Load(); calls > 1 {
		t.Fatalf("stage reader started %d times concurrently, want at most one outstanding sample", calls)
	}
}

// A genuinely unready engine still reaches its startup timeout with the last
// transport observation even while a stage read is pending.
//
// go test ./internal/agent/engine -run '^TestStartupHealthStageReadStillTimesOutUnreadyEngine$' -count=1
func TestStartupHealthStageReadStillTimesOutUnreadyEngine(t *testing.T) {
	driver := newDelayedStartupLogDriver("Loading weights\n", true, false)
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-stage-unready", closedPort(t))
	spec.StartTimeout = 1
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	if e.probeAndReport(t.Context(), spec, name) {
		t.Fatal("unready engine declared ready")
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Fatalf("pending stage read delayed timeout by %s", took)
	}
	failed := log.states(proto.InstFailed)
	if len(failed) != 1 || failed[0].RuntimeFailure == nil || failed[0].RuntimeFailure.Code != proto.ErrorEngineHealthTimeout || !strings.Contains(failed[0].Message, "result=connection_refused") {
		t.Fatalf("reports = %+v", log.snapshot())
	}
	select {
	case <-driver.stageReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("pending stage reader was not cancelled on timeout")
	}
	driver.unblock()
}

// The engine's line is displayed in the status message, so terminal control
// strings, raw controls, bidi controls and line separators must not pass
// through, and the line stays bounded after redaction can expand it.
//
// go test ./internal/agent/engine -run '^TestStartupStageTextIsDisplaySafe$' -count=1
func TestStartupStageTextIsDisplaySafe(t *testing.T) {
	line := "\x1b]0;title\x07\x1b[31mLoading\x1b[0m\u202E \u2028 " + strings.Repeat("x", 400)
	got := stageText(line)
	if !strings.HasPrefix(got, "Loading ") || strings.ContainsAny(got, "\x1b\x07\u202E\u2028") {
		t.Fatalf("stage text is not display-safe: %q", got)
	}
	if len([]rune(got)) > 301 || !strings.HasSuffix(got, "…") {
		t.Fatalf("stage text is not bounded: %d runes, %q", len([]rune(got)), got)
	}
	redacted := commandlog.Redact(strings.Repeat("x", 292) + " --token=secret-value")
	if !strings.Contains(redacted, "<redacted>") || len([]rune(redacted)) <= 300 {
		t.Fatalf("test input was not expanded by redaction: %q", redacted)
	}
	if got := stageText(redacted); len([]rune(got)) != 301 || !strings.HasSuffix(got, "…") {
		t.Fatalf("redaction-expanded line is not bounded: %q", got)
	}
}

// A manual command that states no API port may start an engine on its own
// default port: the start that then never answers on the assigned port names
// the missing port, in its failure code and its message. Without the server's word that
// the command states no port, a refused port stays a plain timeout.
//
// go test ./internal/agent/engine -run '^TestStartupHealth(NamesAnUnstatedPort|KeepsTheTimeoutWhenThePortAnswers)|^TestAStalledStartOnAnUnstatedPort|^TestHealthWaitMessage|^TestUnstatedPortFailure' -count=1
func TestStartupHealthNamesAnUnstatedPortWhenNothingListens(t *testing.T) {
	for _, unstated := range []bool{true, false} {
		t.Run(fmt.Sprintf("unstated=%t", unstated), func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := listener.Addr().(*net.TCPAddr).Port
			listener.Close()
			driver := newLivenessDriver()
			e, log := newLivenessEngine(t, driver)
			spec := runningSpec("health-unstated-port", port)
			spec.StartTimeout, spec.APIPortUnstated = 1, unstated
			name := containerName(spec.UUID)
			if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
				t.Fatal(err)
			}
			if e.probeAndReport(t.Context(), spec, name) {
				t.Fatal("closed port declared the engine ready")
			}
			failed := log.states(proto.InstFailed)
			if len(failed) != 1 || failed[0].RuntimeFailure == nil {
				t.Fatalf("reports = %+v", log.snapshot())
			}
			f, message := failed[0].RuntimeFailure, failed[0].Message
			note := unstatedPortNote(port)
			if !unstated {
				if f.Code != proto.ErrorEngineHealthTimeout || f.Port != 0 || strings.Contains(message, note) {
					t.Fatalf("failure = %+v, message %q", f, message)
				}
				return
			}
			if f.Code != proto.ErrorEnginePortUnstated || f.Port != port || f.Phase != proto.PhaseHealthCheck || !strings.Contains(f.Detail, "result=connection_refused") {
				t.Fatalf("failure = %+v", f)
			}
			if !strings.HasPrefix(message, "health check timed out: ") || !strings.Contains(message, note) {
				t.Fatalf("message = %q", message)
			}
		})
	}
}

// Something answers on the assigned port (the engine's default port may be
// the one assigned): the command's missing port is not why the start failed.
func TestStartupHealthKeepsTheTimeoutWhenThePortAnswers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer server.Close()
	driver := newLivenessDriver()
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("health-unstated-port-answers", serverPort(t, server))
	spec.StartTimeout, spec.APIPortUnstated = 1, true
	name := containerName(spec.UUID)
	if _, err := driver.Run(t.Context(), runtime.WorkloadSpec{Name: name}); err != nil {
		t.Fatal(err)
	}
	if e.probeAndReport(t.Context(), spec, name) {
		t.Fatal("HTTP 503 declared the engine ready")
	}
	failed := log.states(proto.InstFailed)
	if len(failed) != 1 || failed[0].RuntimeFailure == nil || failed[0].RuntimeFailure.Code != proto.ErrorEngineHealthTimeout ||
		strings.Contains(failed[0].Message, "states no API port") {
		t.Fatalf("reports = %+v", log.snapshot())
	}
}

// An engine idle on its own default port looks stalled to the start watch;
// the stall it is failed for names the missing port and keeps what the watch
// saw and what the engine printed.
func TestAStalledStartOnAnUnstatedPortNamesThePort(t *testing.T) {
	driver := &stallDriver{livenessDriver: newLivenessDriver(), root: 100}
	driver.logs = hungStartOutput
	e, log, spec, name := stalledEngine(t, driver, stallProber{metrics: idleCards(0, 1, 2, 3)})
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	spec.APIPort = listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	spec.APIPortUnstated = true
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if e.probeAndReportStartup(ctx, spec, name, true, true) {
		t.Fatal("a stalled engine was declared ready")
	}
	failed := log.states(proto.InstFailed)
	if len(failed) != 1 || failed[0].RuntimeFailure == nil {
		t.Fatalf("reports = %+v", log.snapshot())
	}
	f := failed[0].RuntimeFailure
	if f.Code != proto.ErrorEnginePortUnstated || f.Port != spec.APIPort || !strings.Contains(f.Detail, "no progress: output flat ") || !slices.Equal(f.Evidence, hungStartEvidence) {
		t.Fatalf("failure = %+v", f)
	}
	if message := failed[0].Message; !strings.HasPrefix(message, "engine start stalled: ") || !strings.Contains(message, "states no API port") {
		t.Fatalf("message = %q", message)
	}
}

// The progress names the missing port only while nothing listens on the API
// port of a launch the server marked, and stays the same text every time.
func TestHealthWaitMessage(t *testing.T) {
	marked := proto.InstanceDesiredState{APIPort: 30001}
	marked.APIPortUnstated = true
	target := "http://127.0.0.1:30001/health"
	note := unstatedPortNote(30001)
	for _, tc := range []struct {
		name   string
		spec   proto.InstanceDesiredState
		result string
		named  bool
	}{
		{"refused on a marked launch", marked, healthResultRefused, true},
		{"an answer on a marked launch", marked, "HTTP 503", false},
		{"timeout on a marked launch", marked, "timeout", false},
		{"refused on an unmarked launch", proto.InstanceDesiredState{APIPort: 30001}, healthResultRefused, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := healthWaitMessage(tc.spec, target, tc.result)
			if !strings.HasPrefix(message, "waiting for engine health: from=node requested_target="+target+" result="+tc.result) {
				t.Fatalf("message = %q", message)
			}
			if strings.HasSuffix(message, "; "+note) != tc.named || message != healthWaitMessage(tc.spec, target, tc.result) {
				t.Fatalf("message = %q, want the port named %t", message, tc.named)
			}
		})
	}
}

// Only a start that ended for not answering is put down to the missing port;
// an engine that exited or said it gave up failed for its own reason.
func TestUnstatedPortFailure(t *testing.T) {
	spec := proto.InstanceDesiredState{APIPort: 30001}
	spec.APIPortUnstated = true
	for _, tc := range []struct {
		code     string
		replaced bool
	}{
		{proto.ErrorEngineHealthTimeout, true},
		{proto.ErrorEngineStartStalled, true},
		{proto.ErrorEngineStartAborted, false},
		{proto.ErrorContainerExited, false},
	} {
		t.Run(tc.code, func(t *testing.T) {
			in := proto.RuntimeFailure{Code: tc.code, Phase: proto.PhaseHealthCheck, Detail: "d", Evidence: []string{"e"}}
			got, message := unstatedPortFailure(spec, healthResultRefused, in, "m")
			want, wantMessage := in, "m"
			if tc.replaced {
				want.Code, want.Port = proto.ErrorEnginePortUnstated, 30001
				wantMessage = "m; nothing listens on the assigned port 30001 and the manual command states no API port: the engine may listen on its own default port, or may not have started listening yet"
			}
			if !reflect.DeepEqual(got, want) || message != wantMessage {
				t.Fatalf("failure = %+v, message %q", got, message)
			}
		})
	}
}
