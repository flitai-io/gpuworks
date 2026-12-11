//go:build docker

package l3

// Shared pieces of the resident-app cases (docker_apps_*_test.go): a rig that
// runs the real apps.Manager on the real docker runtime, a fake app image
// built from test/l3/cmd/fake-app, and small docker and HTTP helpers.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// appName is the catalog name the rig's instances carry; their data lives
// below proto.AppDataRel(appName) of the rig's storage.
const appName = "fakeapp"

var errNoLocalSocket = errors.New("no local docker socket")

// requireDocker skips (fails under GPUWORKS_TEST_STRICT=1) unless a docker
// daemon answers.
func requireDocker(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		skipDocker(t, err)
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		skipDocker(t, err)
	}
}

// ownedDocker is the real docker driver with its container listing narrowed to
// the containers this case owns. The orphan sweeps act on whatever the listing
// returns; on a shared daemon (a developer machine, a CI runner running other
// L3 cases) they would otherwise remove app containers that belong to someone
// else. Every other call is the real driver. It is used by pointer: the
// engine compares its driver with the one it last probed.
type ownedDocker struct {
	*dockerdrv.Driver
	owned func(name string) bool
}

func (d *ownedDocker) ListContainers(ctx context.Context) ([]string, error) {
	names, err := d.Driver.ListContainers(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, name := range names {
		if d.owned(name) {
			out = append(out, name)
		}
	}
	return out, nil
}

// appRig is the real apps.Manager on the real docker runtime, with a local
// storage directory and a recorder of the statuses it reports.
type appRig struct {
	t       *testing.T
	m       *apps.Manager
	driver  runtime.Driver
	storage string
	state   string
	image   string

	mu       sync.Mutex
	statuses []proto.AppStatus
	names    map[string]bool // containers this rig owns, by name
}

// newAppRig starts a Manager on the real docker driver. tune adjusts its
// Config (timings, sandbox, gateway wait) before it starts.
func newAppRig(t *testing.T, tune ...func(*apps.Config)) *appRig {
	t.Helper()
	requireDocker(t)
	rig := &appRig{t: t, names: map[string]bool{}}
	rig.image = buildFakeAppImage(t)
	rig.storage = scratchDir(t, "gwapps-l3-storage-", true)
	rig.state = scratchDir(t, "gwapps-l3-state-", false)
	rig.m, rig.driver = rig.manager(tune...)
	return rig
}

// manager builds a Manager over the rig's storage and state directory; a
// second one over the same directories stands for an agent that restarted.
func (r *appRig) manager(tune ...func(*apps.Config)) (*apps.Manager, runtime.Driver) {
	driver := &ownedDocker{Driver: dockerdrv.New(), owned: r.owns}
	cfg := apps.Config{
		Log:    slog.Default(),
		Driver: func() runtime.Driver { return driver },
		StorageRoot: func(uint) (storagefiles.Root, error) {
			return storagefiles.Root{Dir: r.storage, Ready: true, Writable: true}, nil
		},
		StateDir: r.state,
		Timezone: func() string { return "Asia/Shanghai" },
		Network: func() proto.NetworkConfig {
			return proto.NetworkConfig{HTTPProxy: "http://proxy.invalid:3128", NoProxy: "corp.example"}
		},
		Report:           r.record,
		LivenessInterval: 300 * time.Millisecond,
		HealthInterval:   200 * time.Millisecond,
		HealthTimeout:    60 * time.Second,
		BackoffBase:      500 * time.Millisecond,
		BackoffMax:       2 * time.Second,
		GatewayWait:      time.Second,
	}
	for _, f := range tune {
		f(&cfg)
	}
	m := apps.New(cfg)
	r.t.Cleanup(m.Close)
	return m, driver
}

func (r *appRig) record(st proto.AppStatus) {
	r.mu.Lock()
	r.statuses = append(r.statuses, st)
	r.mu.Unlock()
}

func (r *appRig) owns(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.names[name]
}

// own registers a container name this rig answers for and removes it on
// cleanup (unless GPUWORKS_KEEP_ON_FAILURE=1 and the case failed).
func (r *appRig) own(name string) {
	r.mu.Lock()
	r.names[name] = true
	r.mu.Unlock()
	r.t.Cleanup(func() {
		if keepOnFailure(r.t) {
			r.t.Logf("GPUWORKS_KEEP_ON_FAILURE=1: keeping container %s", name)
			return
		}
		_ = exec.Command("docker", "rm", "-f", name).Run()
	})
}

func keepOnFailure(t *testing.T) bool {
	return t.Failed() && os.Getenv("GPUWORKS_KEEP_ON_FAILURE") == "1"
}

// waitStatus waits for a reported status of id that satisfies ok.
func (r *appRig) waitStatus(id string, timeout time.Duration, what string, ok func(proto.AppStatus) bool) proto.AppStatus {
	r.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		for _, st := range r.statuses {
			if st.ID == id && ok(st) {
				r.mu.Unlock()
				return st
			}
		}
		last := fmt.Sprintf("%+v", r.statuses)
		r.mu.Unlock()
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out after %s waiting for %s of %s; reported: %s", timeout, what, id, last)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// mark is the number of statuses reported so far; waitAfter ignores them.
func (r *appRig) mark() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.statuses)
}

// waitAfter is waitStatus over the statuses reported after mark.
func (r *appRig) waitAfter(mark int, id string, timeout time.Duration, what string, ok func(proto.AppStatus) bool) proto.AppStatus {
	r.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		r.mu.Lock()
		for _, st := range r.statuses[mark:] {
			if st.ID == id && ok(st) {
				r.mu.Unlock()
				return st
			}
		}
		last := fmt.Sprintf("%+v", r.statuses[mark:])
		r.mu.Unlock()
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out after %s waiting for %s of %s; reported since: %s", timeout, what, id, last)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func isState(state string) func(proto.AppStatus) bool {
	return func(st proto.AppStatus) bool { return st.State == state }
}

// runningGen is a status of a running container created for generation gen.
func runningGen(gen int64) func(proto.AppStatus) bool {
	return func(st proto.AppStatus) bool { return st.State == proto.AppRunning && st.Generation == gen }
}

// newAppID is an app instance ID that no other case or agent holds.
func newAppID(t *testing.T) string {
	t.Helper()
	return "app-" + randomHex(t, 6)
}

// spec is a resident instance of the fake app: its web port and gateway port
// are free on this node, its data directories are the instance's and the
// app's below proto.AppDataRel(appName), and a read-only directory the agent
// has to create itself.
func (r *appRig) spec(t *testing.T, id string) proto.AppDesiredState {
	t.Helper()
	web := reservePort(t)
	base := proto.AppDataRel(appName)
	r.own(apps.ContainerName(id))
	return proto.AppDesiredState{
		ID: id, App: appName, Running: true, Generation: 1,
		Image:      r.image,
		Command:    []string{"--port", fmt.Sprint(web), "--data", "/data/instance"},
		Env:        map[string]string{"FAKE_APP_MARK": id},
		WebPort:    web,
		HealthPath: "/health",
		Mounts: []proto.AppMount{
			{StorageID: 1, Rel: base, Target: "/data/app"},
			{StorageID: 1, Rel: base + "/" + id, Target: "/data/instance"},
			{StorageID: 1, Rel: base + "/shared-ro", Target: "/data/ro", ReadOnly: true},
		},
	}
}

// instanceDir is the host directory of the instance's data.
func (r *appRig) instanceDir(id string) string {
	return filepath.Join(r.storage, filepath.FromSlash(proto.AppDataRel(appName)), id)
}

// scratchDir is a temporary directory removed on cleanup, also when a
// container wrote files into it as root.
func scratchDir(t *testing.T, prefix string, containerWritten bool) string {
	t.Helper()
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if keepOnFailure(t) {
			t.Logf("GPUWORKS_KEEP_ON_FAILURE=1: keeping %s", dir)
			return
		}
		if err := os.RemoveAll(dir); err == nil {
			return
		}
		if containerWritten {
			// A container wrote as root into it: remove through one.
			_ = exec.Command("docker", "run", "--rm", "--network", "none", "-v", dir+":/s", jobImage, "sh", "-c", "rm -rf /s/* /s/.[!.]*").Run()
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Errorf("remove %s: %v", dir, err)
		}
	})
	return dir
}

// buildFakeAppImage builds test/l3/cmd/fake-app statically into a scratch
// image (entrypoint /fake-app) and returns its unique local tag; the image is
// never pushed and is removed with the case.
func buildFakeAppImage(t *testing.T) string {
	t.Helper()
	_, file, _, _ := goruntime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
	dir := t.TempDir()
	build := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(dir, "fake-app"), "./test/l3/cmd/fake-app")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fake app: %v: %s", err, out)
	}
	dockerfile := "FROM scratch\nCOPY fake-app /fake-app\nENTRYPOINT [\"/fake-app\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	tag := "gpuworks-l3/fake-app:" + randomHex(t, 4)
	if out, err := exec.Command("docker", "build", "-q", "-t", tag, dir).CombinedOutput(); err != nil {
		t.Fatalf("docker build fake app: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if !keepOnFailure(t) {
			_ = exec.Command("docker", "rmi", "-f", tag).Run()
		}
	})
	return tag
}

// inspected is the part of `docker inspect` of a container the cases read.
type inspected struct {
	ID    string `json:"Id"`
	State struct {
		Running  bool
		ExitCode int
	}
	Config struct {
		Labels map[string]string
		Env    []string
	}
	HostConfig struct {
		NetworkMode string
		Memory      int64
		NanoCpus    int64
		PidsLimit   int64
		Privileged  bool
	}
	Mounts []struct {
		Source, Destination string
		RW                  bool
	}
}

func (i inspected) env(key string) string {
	for _, kv := range i.Config.Env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

func inspectContainer(t *testing.T, name string) inspected {
	t.Helper()
	out, err := exec.Command("docker", "inspect", name).Output()
	if err != nil {
		t.Fatalf("docker inspect %s: %v", name, err)
	}
	var rows []inspected
	if err := json.Unmarshal(out, &rows); err != nil || len(rows) != 1 {
		t.Fatalf("decode inspect of %s: %v (%d rows)", name, err, len(rows))
	}
	return rows[0]
}

func containerExists(name string) bool {
	return exec.Command("docker", "container", "inspect", name).Run() == nil
}

// labelled lists the short IDs of the containers carrying label (k=v).
func labelled(label string) []string {
	out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label="+label).Output()
	return strings.Fields(string(out))
}

// removeContainer force-removes the named container, if there is one.
func removeContainer(name string) { _ = exec.Command("docker", "rm", "-f", name).Run() }

func removeLabelled(label string) {
	for _, id := range labelled(label) {
		_ = exec.Command("docker", "rm", "-f", id).Run()
	}
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// eventuallyTrue polls cond until it holds or timeout passes.
func eventuallyTrue(t *testing.T, timeout time.Duration, what string, cond func() (bool, string)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	last := ""
	for time.Now().Before(deadline) {
		ok, detail := cond()
		if ok {
			return
		}
		last = detail
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s; last: %s", timeout, what, last)
}

// appHTTP is a GET of the fake app on the node's loopback (its container runs
// in the host network).
func appHTTP(t *testing.T, port int, path string) (int, string, error) {
	t.Helper()
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d%s", port, path))
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), nil
}

// appResult is the fake app's report of an upstream's answer or of an attempt.
type appResult struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
	ID     string `json:"id"`
	OK     *bool  `json:"ok"`
	Error  string `json:"error"`
}

// appCall asks the fake app to act and returns its report.
func appCall(t *testing.T, port int, path string) appResult {
	t.Helper()
	status, body, err := appHTTP(t, port, path)
	if err != nil || status != http.StatusOK {
		t.Fatalf("app %s: status %d err %v body %s", path, status, err, body)
	}
	var out appResult
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("app %s: decode %q: %v", path, body, err)
	}
	return out
}

func appEnv(t *testing.T, port int) map[string]string { return appEnvAt(t, port, "") }

// appEnvAt is the environment of the fake app serving below base.
func appEnvAt(t *testing.T, port int, base string) map[string]string {
	t.Helper()
	status, body, err := appHTTP(t, port, base+"/env")
	if err != nil || status != http.StatusOK {
		t.Fatalf("app /env: %d %v %s", status, err, body)
	}
	env := map[string]string{}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatal(err)
	}
	return env
}

func q(s string) string { return url.QueryEscape(s) }
