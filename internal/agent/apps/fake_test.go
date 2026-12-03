package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// fakeContainer is a container as the fake runtime holds it.
type fakeContainer struct {
	spec     runtime.WorkloadSpec
	labels   map[string]string
	running  bool
	exitCode int
	oom      bool
}

// fakeDriver behaves like the docker CLI driver where the apps package can
// tell: Run refuses a name in use, Status says Exists=false for an unknown
// name, Remove of an unknown name succeeds, Stop leaves an exit code. Every
// call can be made to fail.
type fakeDriver struct {
	name string

	mu         sync.Mutex
	images     map[string]bool
	containers map[string]*fakeContainer
	pulls      []string
	runs       []runtime.WorkloadSpec
	removed    []string
	stopped    []string

	pullErr   map[string]error
	pullBlock chan struct{} // a pull waits for it (or its context)
	runErr    error
	statusErr error
	stopErr   error
	removeErr int // the next removeErr removals fail
	listErr   error
	extraList []string // names ListContainers reports beside the containers
	onRun     func(runtime.WorkloadSpec)
	// logText is each container's log; logErr fails every Logs.
	logText map[string]string
	logErr  error
}

func newFakeDriver() *fakeDriver {
	return &fakeDriver{name: "docker", images: map[string]bool{}, containers: map[string]*fakeContainer{}, pullErr: map[string]error{}}
}

func (d *fakeDriver) Name() string                         { return d.name }
func (d *fakeDriver) Detect(context.Context) (bool, error) { return true, nil }
func (d *fakeDriver) ImageExists(_ context.Context, image string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.images[image], nil
}

func (d *fakeDriver) PullImage(ctx context.Context, image string, onLine func(string)) error {
	d.mu.Lock()
	d.pulls = append(d.pulls, image)
	err := d.pullErr[image]
	block := d.pullBlock
	d.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err != nil {
		return err
	}
	onLine("Status: Downloaded newer image for " + image)
	d.mu.Lock()
	d.images[image] = true
	d.mu.Unlock()
	return nil
}

func (d *fakeDriver) TagImage(_ context.Context, source, target string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.images[source] {
		return fmt.Errorf("No such image: %s", source)
	}
	d.images[target] = true
	return nil
}

func (d *fakeDriver) Prepare(context.Context, runtime.WorkloadSpec) error { return nil }

func (d *fakeDriver) ListContainers(context.Context) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.listErr != nil {
		return nil, d.listErr
	}
	out := append([]string(nil), d.extraList...)
	for name := range d.containers {
		out = append(out, name)
	}
	return out, nil
}

func (d *fakeDriver) RunningContainers(context.Context) ([]string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for name, c := range d.containers {
		if c.running {
			out = append(out, name)
		}
	}
	return out, nil
}

func (d *fakeDriver) Run(_ context.Context, spec runtime.WorkloadSpec) (string, error) {
	d.mu.Lock()
	if d.runErr != nil {
		err := d.runErr
		d.mu.Unlock()
		return "", err
	}
	if _, exists := d.containers[spec.Name]; exists {
		d.mu.Unlock()
		return "", fmt.Errorf(`docker: Error response from daemon: Conflict. The container name "/%s" is already in use`, spec.Name)
	}
	// Labels as the docker CLI driver renders them (runtime.LabelArgs):
	// an empty value is left off.
	labels := map[string]string{}
	for k, v := range spec.Labels {
		if k != "" && v != "" {
			labels[k] = v
		}
	}
	d.containers[spec.Name] = &fakeContainer{spec: spec, labels: labels, running: true}
	d.runs = append(d.runs, spec)
	onRun := d.onRun
	d.mu.Unlock()
	if onRun != nil {
		onRun(spec)
	}
	return "id-" + spec.Name, nil
}

func (d *fakeDriver) Stop(_ context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopped = append(d.stopped, name)
	if d.stopErr != nil {
		return d.stopErr
	}
	if c := d.containers[name]; c != nil && c.running {
		c.running, c.exitCode = false, 137
	}
	return nil
}

func (d *fakeDriver) Remove(_ context.Context, name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.removeErr > 0 {
		d.removeErr--
		return errors.New("Error response from daemon: removal of container " + name + " is already in progress")
	}
	delete(d.containers, name)
	d.removed = append(d.removed, name)
	return nil
}

func (d *fakeDriver) Status(_ context.Context, name string) (runtime.Status, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.statusErr != nil {
		return runtime.Status{}, d.statusErr
	}
	c := d.containers[name]
	if c == nil {
		return runtime.Status{}, nil
	}
	return runtime.Status{Exists: true, Running: c.running, ExitCode: c.exitCode, OOMKilled: c.oom}, nil
}

func (d *fakeDriver) Logs(_ context.Context, name string, _ bool, _ int) (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.logErr != nil {
		return nil, d.logErr
	}
	return io.NopCloser(strings.NewReader(d.logText[name])), nil
}

func (d *fakeDriver) Exec(context.Context, string, []string) ([]byte, error) {
	return nil, errors.New("exec is not part of app lifecycles")
}

// InspectWorkload reports the labels, as docker and nerdctl do.
func (d *fakeDriver) InspectWorkload(_ context.Context, name string) (runtime.WorkloadInspection, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return runtime.WorkloadInspection{}, fmt.Errorf("Error: No such container: %s", name)
	}
	return runtime.WorkloadInspection{ContainerID: "id-" + name, ImageID: "sha256:x", Labels: c.labels}, nil
}

// exit makes a running container exit with code.
func (d *fakeDriver) exit(name string, code int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if c := d.containers[name]; c != nil {
		c.running, c.exitCode = false, code
	}
}

func (d *fakeDriver) runCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.runs)
}

func (d *fakeDriver) lastRun() runtime.WorkloadSpec {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.runs[len(d.runs)-1]
}

func (d *fakeDriver) has(name string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.containers[name] != nil
}

func (d *fakeDriver) set(f func(d *fakeDriver)) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f(d)
}

// noLabelDriver is a runtime whose containers carry no labels (udocker): it
// has no workload inspection at all.
type noLabelDriver struct{ *fakeDriver }

func (d noLabelDriver) Name() string { return "udocker" }

func (d noLabelDriver) InspectWorkload() {} // shadows the inspector method

// recorder collects the statuses a manager reports.
type recorder struct {
	mu  sync.Mutex
	all []proto.AppStatus
}

func (r *recorder) report(st proto.AppStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, st)
}

func (r *recorder) snapshot() []proto.AppStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]proto.AppStatus(nil), r.all...)
}

// waitFor waits until a reported status matches.
func (r *recorder) waitFor(t *testing.T, what string, match func(proto.AppStatus) bool) proto.AppStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, st := range r.snapshot() {
			if match(st) {
				return st
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no status %s; got %+v", what, r.snapshot())
	return proto.AppStatus{}
}

func (r *recorder) waitState(t *testing.T, state, code string) proto.AppStatus {
	t.Helper()
	return r.waitFor(t, state+"/"+code, func(st proto.AppStatus) bool { return st.State == state && st.Code == code })
}

// reset forgets what was reported so far.
func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = nil
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// freePort is a loopback port nobody listens on right now, picked below the
// kernel's ephemeral range (32768 and up on Linux): a port the kernel hands
// out itself is soon reused as the source port of some other test's outgoing
// connection, and the fake app then cannot bind it (seen in a loaded full
// run). The port cannot be held open for the test, since the agent probes it
// before it starts the container. No port is handed out twice in one test
// binary: a spec's web and gateway ports drawn alike would otherwise be the
// same port now and then, the gateway endpoint would take it after the web
// port's probe, and the fake app could not bind it.
func freePort(t *testing.T) int {
	t.Helper()
	handedOut.mu.Lock()
	defer handedOut.mu.Unlock()
	for range 200 {
		port := 20000 + rand.IntN(12000)
		if handedOut.ports[port] {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
		if err != nil {
			continue
		}
		_ = ln.Close()
		handedOut.ports[port] = true
		return port
	}
	t.Fatal("no free port below the ephemeral range")
	return 0
}

// handedOut are the ports freePort has given in this test binary.
var handedOut = struct {
	mu    sync.Mutex
	ports map[int]bool
}{ports: map[int]bool{}}

// appServer stands in for the app's web UI: it starts listening on the web
// port when the container "runs", as a real app does.
type appServer struct {
	mu     sync.Mutex
	status int
	srv    []*http.Server
}

func (a *appServer) setStatus(code int) {
	a.mu.Lock()
	a.status = code
	a.mu.Unlock()
}

func (a *appServer) start(t *testing.T, port int) {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		t.Errorf("app web port %d: %v", port, err)
		return
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		code := a.status
		a.mu.Unlock()
		if code == 0 {
			code = http.StatusOK
		}
		w.WriteHeader(code)
	})}
	a.mu.Lock()
	a.srv = append(a.srv, srv)
	a.mu.Unlock()
	go func() { _ = srv.Serve(ln) }()
}

func (a *appServer) stop() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, srv := range a.srv {
		_ = srv.Close()
	}
	a.srv = nil
}

// harness is a manager over a fake runtime, one ready storage and an app web
// server that follows the container.
type harness struct {
	t       *testing.T
	driver  *fakeDriver
	rec     *recorder
	m       *Manager
	storage string
	web     *appServer
	cfg     Config
}

const testID = "app-0123456789ab"

func newHarness(t *testing.T, tweak ...func(*Config)) *harness {
	t.Helper()
	h := &harness{t: t, driver: newFakeDriver(), rec: &recorder{}, storage: t.TempDir(), web: &appServer{}}
	h.driver.onRun = func(spec runtime.WorkloadSpec) {
		for _, port := range spec.Ports {
			h.web.start(t, port)
		}
	}
	h.cfg = Config{
		Log:              slog.Default(),
		Driver:           func() runtime.Driver { return h.driver },
		Report:           h.rec.report,
		StateDir:         t.TempDir(),
		StorageRoot:      h.storageRoot,
		LivenessInterval: 20 * time.Millisecond,
		HealthTimeout:    400 * time.Millisecond,
		HealthInterval:   10 * time.Millisecond,
		BackoffBase:      30 * time.Millisecond,
		BackoffMax:       120 * time.Millisecond,
		StableAfter:      time.Hour,
		GatewayWait:      200 * time.Millisecond,
		// Not the host's: the containers' environment stays the same on
		// every machine the tests run on.
		Timezone: func() string { return "Asia/Shanghai" },
		// Not the host's either: every device a run names is there.
		DevicePathExists: func(string) bool { return true },
	}
	for _, f := range tweak {
		f(&h.cfg)
	}
	h.m = New(h.cfg)
	t.Cleanup(func() {
		h.m.Close()
		h.web.stop()
	})
	return h
}

func (h *harness) storageRoot(id uint) (storagefiles.Root, error) {
	if id != 2 {
		return storagefiles.Root{}, fmt.Errorf("storage %d is not configured on this node", id)
	}
	return storagefiles.Root{Dir: h.storage, Ready: true, Writable: true}, nil
}

// spec is a running instance with a web UI, a gateway endpoint and its two
// data directories, as the server sends one.
func (h *harness) spec() proto.AppDesiredState {
	return proto.AppDesiredState{
		ID: testID, App: "evalscope", Running: true, Generation: 1,
		Image:   "gpuworks/evalscope:1.14.0-r6",
		Command: []string{"evalscope", "service", "--port", "28000"},
		Env: map[string]string{
			"EVALSCOPE_DEFAULT_API_KEY": "gw-secret",
			"OPENAI_BASE_URL":           "http://127.0.0.1:1/v1",
		},
		Mounts: []proto.AppMount{
			{StorageID: 2, Rel: ".gpuworks/apps/evalscope", Target: "/data/app"},
			{StorageID: 2, Rel: ".gpuworks/apps/evalscope/" + testID, Target: "/data/instance"},
		},
		WebPort: freePort(h.t), HealthPath: "/health",
		GatewayPort: freePort(h.t),
	}
}

func (h *harness) dataDir(rel string) string {
	return filepath.Join(h.storage, filepath.FromSlash(rel))
}

func mustMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}
