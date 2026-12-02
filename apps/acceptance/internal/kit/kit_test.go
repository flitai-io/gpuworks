package kit

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

const testSecret = "kit-test-secret"

// signForTest signs id as the platform does (the format runkit verifies).
func signForTest(id runkit.Identity, secret string) string {
	raw, _ := json.Marshal(id)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func lookupMap(m map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := m[name]
		return v, ok
	}
}

var testParams = []Param{
	{Name: "N", Type: ParamInt, Default: "10", Min: Bound(1), Max: Bound(100)},
	{Name: "X", Type: ParamNumber, Default: "0.5", Min: Bound(0), Max: Bound(1)},
	{Name: "FLAG", Type: ParamBool, Default: "true"},
	{Name: "MODE", Type: ParamEnum, Default: "a", Options: []string{"a", "b"}},
	{Name: "SIZE", Type: ParamString, Default: "8", Check: func(v string) error {
		if strings.ContainsAny(v, " /") {
			return errors.New("no spaces or slashes")
		}
		return nil
	}},
}

func TestReadParamsDefaultsAndValues(t *testing.T) {
	v, err := ReadParams(testParams, lookupMap(map[string]string{"N": " 42 ", "FLAG": "", "MODE": "b"}))
	if err != nil {
		t.Fatal(err)
	}
	if v.Int("N") != 42 || v.String("X") != "0.5" || !v.Bool("FLAG") || v.String("MODE") != "b" || v.String("SIZE") != "8" {
		t.Fatalf("values %v", v)
	}
}

func TestReadParamsRefusesEveryBadValue(t *testing.T) {
	_, err := ReadParams(testParams, lookupMap(map[string]string{
		"N": "0", "X": "NaN", "FLAG": "yes", "MODE": "c", "SIZE": "a b",
	}))
	var pe *ParamError
	if !errors.As(err, &pe) {
		t.Fatalf("error %v is not a ParamError", err)
	}
	text := ErrorText(err)
	for _, want := range []string{"N=\"0\": below the minimum 1", "X=\"NaN\": not a number", "FLAG=\"yes\": must be true or false",
		"MODE=\"c\": must be one of a, b", "SIZE=\"a b\": no spaces or slashes"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q lacks %q", text, want)
		}
	}
	if strings.Contains(text, "\n") {
		t.Errorf("ErrorText is not one line: %q", text)
	}
	for _, bad := range []map[string]string{{"N": "1.5"}, {"N": "101"}, {"N": "9999999999999999999999"}, {"X": "2"}, {"X": "inf"}} {
		if _, err := ReadParams(testParams, lookupMap(bad)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
	if _, err := ReadParams([]Param{{Name: "R", Type: ParamString}}, lookupMap(nil)); err == nil {
		t.Error("a parameter without value or default was accepted")
	}
	if _, err := ReadParams([]Param{{Name: "R", Type: "float", Default: "1"}}, lookupMap(nil)); err == nil {
		t.Error("an unknown type was accepted")
	}
}

func TestRunIDs(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 15, 30, 0, time.FixedZone("CST", 8*3600))
	id, err := NewRunID(start, bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef}))
	if err != nil || id != "20261201T021530Z-deadbeef" || !ValidRunID(id) {
		t.Fatalf("id %q %v", id, err)
	}
	if _, err := NewRunID(start, bytes.NewReader(nil)); err == nil {
		t.Fatal("NewRunID without randomness")
	}
	for _, bad := range []string{"", "..", "../x", "20261201T021530Z-deadbeef/..", "20261201T021530Z-DEADBEEF", "20261201T021530Z-deadbee", "x20261201T021530Z-deadbeef", "20261201T021530Z-deadbeef\n"} {
		if ValidRunID(bad) {
			t.Errorf("ValidRunID(%q)", bad)
		}
	}
}

func TestWriteJSONAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ResultFile)
	if err := WriteJSONAtomic(path, map[string]int{"a": 1}); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSONAtomic(path, map[string]int{"a": 2}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "{\n  \"a\": 2\n}\n" {
		t.Fatalf("content %q", data)
	}
	// A value that cannot be encoded leaves the previous file and no temp.
	if err := WriteJSONAtomic(path, map[string]any{"f": func() {}}); err == nil {
		t.Fatal("encoded a func")
	}
	// A directory that cannot be written leaves nothing behind either.
	ro := filepath.Join(dir, "ro")
	if err := os.Mkdir(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() != 0 {
		if err := WriteJSONAtomic(filepath.Join(ro, ResultFile), 1); err == nil {
			t.Fatal("wrote into a read-only directory")
		}
	}
	// The rename target is a directory: the temp file is removed.
	if err := os.Mkdir(filepath.Join(dir, "busy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSONAtomic(filepath.Join(dir, "busy"), 1); err == nil {
		t.Fatal("renamed over a directory")
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("temporary file left: %s", e.Name())
		}
	}
	data, _ = os.ReadFile(path)
	if string(data) != "{\n  \"a\": 2\n}\n" {
		t.Fatalf("content changed by a failed write: %q", data)
	}
}

func TestSessionWritesOneRecord(t *testing.T) {
	data := t.TempDir()
	var out bytes.Buffer
	rec := &testRecord{}
	clock := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	now := func() time.Time { clock = clock.Add(1500 * time.Millisecond); return clock }
	s, err := Begin(data, "app", "job", rec, &rec.Header, &out, now, noEnv)
	if err != nil {
		t.Fatal(err)
	}
	s.Logf("hello %d", 1)
	w, flush := s.ToolOutput(func(string) {})
	_, _ = w.Write([]byte("tool line\n"))
	flush()
	if code := s.End(StatusFailed, "SOMETHING", "it broke"); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	if s.Run.Dir != filepath.Join(data, RunsDir, "job", s.Run.ID) {
		t.Fatalf("run directory %s", s.Run.Dir)
	}
	got, err := Store{DataDir: data, Kinds: testKinds()}.Get(s.Run.ID)
	if err != nil || got.Kind.Job != "job" {
		t.Fatalf("entry %+v %v", got, err)
	}
	if r := got.Result.(*testRecord); r.Status != StatusFailed || r.Reason != "SOMETHING" || r.DurationSeconds != 1.5 || r.Job != "job" {
		t.Fatalf("record %+v", r)
	}
	if _, err := Begin(data, "app", "Not/A-Kind", rec, &rec.Header, &out, now, noEnv); err == nil {
		t.Fatal("Begin accepted a job name that cannot name a directory")
	}
	log, _ := os.ReadFile(filepath.Join(s.Run.Dir, LogFile))
	if string(log) != "[app] hello 1\ntool line\n[app] failed: it broke\n" || !strings.Contains(out.String(), "tool line") {
		t.Fatalf("log %q stdout %q", log, out.String())
	}
	for status, code := range map[Status]int{StatusPassed: 0, StatusFailed: 1, StatusError: 2, StatusCancelled: 143} {
		if status.ExitCode() != code {
			t.Errorf("%s exits %d", status, status.ExitCode())
		}
	}
}

func TestLineWriter(t *testing.T) {
	var lines []string
	w := NewLineWriter(func(l string) { lines = append(lines, l) })
	_, _ = w.Write([]byte("a\r\nb\rc"))
	_, _ = w.Write([]byte("d\n\n"))
	_, _ = w.Write([]byte(strings.Repeat("x", maxLine+10)))
	_ = w.Close()
	if len(lines) != 4 || lines[0] != "a" || lines[1] != "b" || lines[2] != "cd" || len(lines[3]) != maxLine {
		t.Fatalf("lines %q", lines)
	}
}

func TestLogTail(t *testing.T) {
	data := testData(t)
	s := Store{DataDir: data, Kinds: testKinds()}
	lines, err := s.LogTail("job", runPassed, 1<<20, 2)
	if err != nil || len(lines) != 2 || lines[0] != "20.0% second" || lines[1] != "last line" {
		t.Fatalf("tail %q %v", lines, err)
	}
	// A window that cuts a line drops the cut part.
	lines, _ = s.LogTail("job", runPassed, 12, 10)
	if len(lines) != 1 || lines[0] != "last line" {
		t.Fatalf("cut tail %q", lines)
	}
	mustWrite(t, filepath.Join(data, RunsDir, "job", runUnfinished, LogFile), "bad \xff byte\n")
	if lines, _ := s.LogTail("job", runUnfinished, 100, 10); len(lines) != 1 || lines[0] != "bad � byte" {
		t.Fatalf("invalid UTF-8 %q", lines)
	}
	if lines, err := s.LogTail("job", runCorrupt, 100, 10); lines != nil || err != nil {
		t.Fatalf("no log: %q %v", lines, err)
	}
	if _, err := s.LogTail("job", "../x", 100, 10); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("bad id: %v", err)
	}
	if _, err := s.LogTail("..", runPassed, 100, 10); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestRunnerReportsExitCodes(t *testing.T) {
	var out bytes.Buffer
	o := DefaultRunner.Run(context.Background(), Command{Path: "/bin/sh", Args: []string{"-c", "echo out; echo err >&2; exit 7"}}, &out)
	if !o.Started || o.ExitCode != 7 || o.Cancelled || o.Err != nil || *o.ExitCodePtr() != 7 {
		t.Fatalf("outcome %+v", o)
	}
	if out.String() != "out\nerr\n" {
		t.Fatalf("output %q", out.String())
	}
	o = DefaultRunner.Run(context.Background(), Command{Path: "/nonexistent/tool"}, &out)
	if o.Started || o.Err == nil || o.ExitCodePtr() != nil {
		t.Fatalf("outcome %+v", o)
	}
}

func TestRunnerStopsTheWholeGroupOnCancel(t *testing.T) {
	dir := t.TempDir()
	pids := filepath.Join(dir, "pids")
	// The tool forks a child that ignores SIGTERM, then waits.
	script := `trap '' TERM; sleep 60 & echo $! > ` + pids + `; trap - TERM; echo started; wait`
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Outcome, 1)
	var out bytes.Buffer
	r := Runner{Grace: 200 * time.Millisecond, Drain: time.Second}
	go func() { done <- r.Run(ctx, Command{Path: "/bin/sh", Args: []string{"-c", script}}, &out) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if data, _ := os.ReadFile(pids); len(data) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the tool did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	var o Outcome
	select {
	case o = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
	if !o.Cancelled || !o.Started || o.ExitCodePtr() != nil {
		t.Fatalf("outcome %+v", o)
	}
	data, _ := os.ReadFile(pids)
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	deadline = time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if stat, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat"); strings.Contains(string(stat), ") Z ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child %d survived", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestToolEnv(t *testing.T) {
	got := ToolEnv([]string{"A=1", "B=2", "C=3", "NOEQ"}, []string{"B=20", "D=4"}, "C")
	if strings.Join(got, " ") != "A=1 NOEQ B=20 D=4" {
		t.Fatalf("env %v", got)
	}
}

func TestSignalContextCancelsOnSIGTERM(t *testing.T) {
	ctx, stop := SignalContext(context.Background())
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("SIGTERM did not cancel the context")
	}
}

func TestReadWebConfig(t *testing.T) {
	c, err := ReadWebConfig(lookupMap(nil), 8080)
	if err != nil || c.Addr() != "0.0.0.0:8080" || c.BasePath != "/" {
		t.Fatalf("defaults %+v %v", c, err)
	}
	c, err = ReadWebConfig(lookupMap(map[string]string{EnvWebHost: "127.0.0.1", EnvWebPort: "18080", EnvBasePath: "/apps/x"}), 8080)
	if err != nil || c.Addr() != "127.0.0.1:18080" || c.BasePath != "/apps/x" {
		t.Fatalf("platform %+v %v", c, err)
	}
	for _, bad := range []map[string]string{{EnvWebPort: "http"}, {EnvWebPort: "70000"}, {EnvBasePath: "/../"}} {
		if _, err := ReadWebConfig(lookupMap(bad), 8080); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestServeStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- Serve(ctx, "127.0.0.1:0", SecurityHeaders(nil)) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not stop")
	}
	if err := Serve(context.Background(), "256.0.0.1:1", nil); err == nil {
		t.Fatal("Serve on a bad address")
	}
}

func TestFormatting(t *testing.T) {
	for s, want := range map[float64]string{4.21: "4.2s", 125: "2m05s", 3723: "1h02m03s"} {
		if got := FormatSeconds(s); got != want {
			t.Errorf("FormatSeconds(%v) = %s", s, got)
		}
	}
	for n, want := range map[int64]string{8: "8 B", 1536: "1.5 KiB", 128 << 20: "128 MiB", 2 << 30: "2 GiB"} {
		if got := FormatBytes(n); got != want {
			t.Errorf("FormatBytes(%d) = %s", n, got)
		}
	}
	if (Text{EN: "e", ZH: "z"}).In("en") != "e" || (Text{EN: "e", ZH: "z"}).In("zh") != "z" {
		t.Error("Text.In")
	}
}

func TestStoreKeepsOnlyItsApp(t *testing.T) {
	data := testData(t)
	if runs, _ := (Store{DataDir: data, App: "test", Kinds: testKinds()}).List(""); len(runs) != 3 {
		t.Fatalf("own app: %d runs", len(runs))
	}
	other := Store{DataDir: data, App: "other", Kinds: testKinds()}
	if runs, _ := other.List(""); len(runs) != 1 || runs[0].Finished() {
		t.Fatalf("another app sees %+v, want only the unfinished run", runs)
	}
	if _, err := other.Get(runPassed); !errors.Is(err, ErrRunNotFound) {
		t.Fatalf("another app's record: %v", err)
	}
	if _, err := other.List("nope"); !errors.Is(err, ErrUnknownKind) {
		t.Fatalf("unknown kind: %v", err)
	}
}

func TestAppMain(t *testing.T) {
	var gotData, gotJob string
	job := func(name string, code int) Job {
		return Job{Name: name, Run: func(_ context.Context, dataDir string, _ io.Writer) int { gotData, gotJob = dataDir, name; return code }}
	}
	app := App{
		Binary: "x-app", Jobs: []Job{job("go", 7), job("stop", 3)}, DefaultWebPort: 1,
		Viewer: func(context.Context, Dirs, string, func(string, ...any)) (http.Handler, error) {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("viewer")) }), nil
		},
	}
	var stderr bytes.Buffer
	if code := app.Main([]string{"go", "--data", "/somewhere"}, io.Discard, &stderr); code != 7 || gotData != "/somewhere" || gotJob != "go" {
		t.Fatalf("job: %d %q %q", code, gotData, gotJob)
	}
	if code := app.Main([]string{"stop"}, io.Discard, &stderr); code != 3 || gotData != "/data" || gotJob != "stop" {
		t.Fatalf("second job: %d %q %q", code, gotData, gotJob)
	}
	for _, args := range [][]string{nil, {"other"}, {"go", "--bogus"}} {
		if code := app.Main(args, io.Discard, &stderr); code != ExitError {
			t.Errorf("%v: %d", args, code)
		}
	}
	if !strings.Contains(stderr.String(), "usage: x-app serve|go|stop [--data DIR]") {
		t.Fatalf("usage: %q", stderr.String())
	}
	app.Lookup = lookupMap(map[string]string{EnvWebPort: "not-a-port"})
	if code := app.Main([]string{"serve"}, io.Discard, &stderr); code != ExitError {
		t.Fatalf("bad port: %d", code)
	}

	// serve answers on the configured address until SIGTERM.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()
	app.Lookup = lookupMap(map[string]string{EnvWebHost: "127.0.0.1", EnvWebPort: port, runkit.EnvIdentitySecret: testSecret})
	done := make(chan int, 1)
	go func() { done <- app.Main([]string{"serve"}, io.Discard, io.Discard) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		// The health probe comes without an identity.
		resp, err := http.Get("http://127.0.0.1:" + port + "/healthz")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if string(body) != "viewer" {
				t.Fatalf("served %q", body)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("serve did not come up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// With the platform's secret every other request needs an identity.
	resp, err := http.Get("http://127.0.0.1:" + port + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("without an identity: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:"+port+"/", nil)
	req.Header.Set(runkit.IdentityHeader, signForTest(runkit.Identity{Subject: runkit.SubjectApp, App: "a", From: "b", Instance: "x", Expires: time.Now().Add(time.Minute).Unix()}, testSecret))
	if resp, err = http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "viewer" {
		t.Fatalf("with an app's identity: %d %q", resp.StatusCode, body)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("serve exited %d", code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop on SIGTERM")
	}
}

type fakeBackend struct {
	name string
	devs []Device
	err  error
}

func (f fakeBackend) Name() string                              { return f.name }
func (f fakeBackend) Devices(context.Context) ([]Device, error) { return f.devs, f.err }

func TestSelectBackend(t *testing.T) {
	ctx := context.Background()
	broken := fakeBackend{name: "a", err: errors.New("driver mismatch")}
	empty := fakeBackend{name: "b"}
	good := fakeBackend{name: "c", devs: []Device{{Index: 0}}}
	b, devs, err := SelectBackend(ctx, []fakeBackend{broken, empty, good})
	if err != nil || b.name != "c" || len(devs) != 1 {
		t.Fatalf("%v %v %v", b, devs, err)
	}
	_, _, err = SelectBackend(ctx, []fakeBackend{broken, empty})
	if !errors.Is(err, ErrNoAccelerator) || !strings.Contains(err.Error(), "a: driver mismatch; b: no device visible") {
		t.Fatalf("error %v", err)
	}
	if _, _, err = SelectBackend[fakeBackend](ctx, nil); !errors.Is(err, ErrNoAccelerator) {
		t.Fatalf("no backends: %v", err)
	}
}

// A run that stops before it has anything to say about the GPUs still
// leaves the platform a result file: a failed verdict and one check about
// the node, coded by the reason; the run's own record ends as an error.
func TestSessionFailWritesANodeCheck(t *testing.T) {
	data := t.TempDir()
	resultPath := filepath.Join(t.TempDir(), "result.json")
	lookup := func(k string) (string, bool) {
		if k == "GPUWORKS_RESULT_FILE" {
			return resultPath, true
		}
		return "", false
	}
	var out bytes.Buffer
	rec := &testRecord{}
	now := func() time.Time { return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC) }
	s, err := Begin(data, "app", "job", rec, &rec.Header, &out, now, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if code := s.Fail(ReasonNoAccelerator, "no supported accelerator is visible"); code != ExitError {
		t.Fatalf("exit %d", code)
	}
	raw, err := os.ReadFile(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Schema  int    `json:"schema"`
		Verdict string `json:"verdict"`
		Checks  []struct {
			ID, Status, Code string
			Entity           struct{ Kind string }
			Params           map[string]string
		} `json:"checks"`
	}
	if err := json.Unmarshal(raw, &got); err != nil || got.Verdict != "fail" || len(got.Checks) != 1 {
		t.Fatalf("result file %s: %v", raw, err)
	}
	c := got.Checks[0]
	if c.ID != "job" || c.Status != "fail" || c.Code != ReasonNoAccelerator || c.Entity.Kind != "node" || c.Params["message"] == "" {
		t.Fatalf("check %+v", c)
	}
	if rec.Status != StatusError || rec.Reason != ReasonNoAccelerator {
		t.Fatalf("record %+v", rec.Header)
	}
}
