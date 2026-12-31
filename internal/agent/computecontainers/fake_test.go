package computecontainers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/lxcfs"
	"gpuworks.ai/gpuworks/internal/agent/netnsdial"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/agent/volumedisk"
	"gpuworks.ai/gpuworks/internal/proto"
)

type fakeContainer struct {
	running   bool
	exitCode  int
	oom       bool
	pid       int
	labels    map[string]string
	image     string
	files     map[string]string // the writable layer
	volumes   map[string]string // name by path
	layerSize int64
}

// fakeDriver behaves like the docker CLI driver where compute containers depend on
// it: Run refuses a taken name, Stop and Start refuse a missing container,
// Remove keeps quiet about one, Commit copies the writable layer to an image
// (mounts are never in it), and every call can be made to fail.
type fakeDriver struct {
	noEntrypoint   bool // images have only a command
	runtime.Driver      // calls nothing here implements panic

	mu         sync.Mutex
	containers map[string]*fakeContainer
	images     map[string]map[string]string
	imageSize  map[string]int64
	fail       map[string]error // by operation
	calls      map[string]int
	runs       []runtime.WorkloadSpec
	removed    []string // containers
	removedImg []string
	commits    []string
	layers     int  // of a container's image
	imageUID   int  // the numeric user the images run as
	noSize     bool // InspectImage reports no size, as nerdctl's does
	nextPID    int
	declared   []string                     // paths every image declares as a volume
	volumes    map[string]map[string]string // files by volume name
	block      map[string]chan struct{}     // an operation waits here or for ctx
	onCommit   func()
	logText    string
}

func newFakeDriver() *fakeDriver {
	return &fakeDriver{containers: map[string]*fakeContainer{}, images: map[string]map[string]string{},
		imageSize: map[string]int64{}, fail: map[string]error{}, calls: map[string]int{}, block: map[string]chan struct{}{},
		volumes: map[string]map[string]string{}, layers: 5, nextPID: 100}
}

// enter records a call and returns the failure injected for it.
func (d *fakeDriver) enter(ctx context.Context, op string) error {
	d.mu.Lock()
	d.calls[op]++
	err, wait := d.fail[op], d.block[op]
	d.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return err
}

func (d *fakeDriver) with(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	f()
}

func (d *fakeDriver) count(op string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.calls[op]
}

var errNoContainer = errors.New("Error response from daemon: No such container")

func (d *fakeDriver) Name() string { return "docker" }

func (d *fakeDriver) ImageExists(ctx context.Context, ref string) (bool, error) {
	if err := d.enter(ctx, "exists"); err != nil {
		return false, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.images[ref]
	return ok, nil
}

func (d *fakeDriver) PullImage(ctx context.Context, ref string, _ func(string)) error {
	if err := d.enter(ctx, "pull"); err != nil {
		return err
	}
	d.with(func() { d.images[ref] = map[string]string{} })
	return nil
}

func (d *fakeDriver) Run(ctx context.Context, spec runtime.WorkloadSpec) (string, error) {
	if err := d.enter(ctx, "run"); err != nil {
		return "", err // the docker driver removes what a failed run left
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.containers[spec.Name] != nil {
		return "", errors.New("Conflict. The container name is already in use")
	}
	files, ok := d.images[spec.Image]
	if !ok {
		return "", errors.New("No such image")
	}
	d.nextPID++
	c := &fakeContainer{running: true, pid: d.nextPID, labels: spec.Labels, image: spec.Image, files: maps.Clone(files)}
	if c.files == nil {
		c.files = map[string]string{}
	}
	// Every declared path without a mount gets a new, empty volume.
	c.volumes = map[string]string{}
	for _, m := range spec.Mounts {
		if m.Volume != "" {
			c.volumes[m.Target] = m.Volume
		}
	}
	for _, target := range d.declared {
		if c.volumes[target] == "" {
			c.volumes[target] = fmt.Sprintf("anonymous-%d", d.nextPID)
			d.volumes[c.volumes[target]] = map[string]string{}
		}
	}
	d.containers[spec.Name] = c
	d.runs = append(d.runs, spec)
	return spec.Name, nil
}

func (d *fakeDriver) StartContainer(ctx context.Context, name string) error {
	if err := d.enter(ctx, "start"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return errNoContainer
	}
	d.nextPID++
	c.running, c.exitCode, c.oom, c.pid = true, 0, false, d.nextPID
	return nil
}

func (d *fakeDriver) Stop(ctx context.Context, name string) error {
	if err := d.enter(ctx, "stop"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return errNoContainer
	}
	c.running = false
	return nil
}

func (d *fakeDriver) Remove(ctx context.Context, name string) error {
	if err := d.enter(ctx, "remove"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.containers[name] != nil {
		delete(d.containers, name)
		d.removed = append(d.removed, name)
	}
	return nil
}

func (d *fakeDriver) Status(ctx context.Context, name string) (runtime.Status, error) {
	if err := d.enter(ctx, "status"); err != nil {
		return runtime.Status{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return runtime.Status{}, nil
	}
	return runtime.Status{Exists: true, Running: c.running, ExitCode: c.exitCode, OOMKilled: c.oom}, nil
}

func (d *fakeDriver) InspectWorkload(ctx context.Context, name string) (runtime.WorkloadInspection, error) {
	if err := d.enter(ctx, "inspect"); err != nil {
		return runtime.WorkloadInspection{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return runtime.WorkloadInspection{}, runtime.ErrContainerNotFound
	}
	in := runtime.WorkloadInspection{Labels: c.labels}
	for target, name := range c.volumes {
		in.Mounts = append(in.Mounts, runtime.InspectedMount{Type: "volume", Name: name, Destination: target})
	}
	return in, nil
}

func (d *fakeDriver) NamedVolumes() bool { return true }

func (d *fakeDriver) RemoveVolume(ctx context.Context, name string) error {
	if err := d.enter(ctx, "volume rm"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.containers {
		for _, used := range c.volumes {
			if used == name {
				return errors.New("volume is in use")
			}
		}
	}
	delete(d.volumes, name)
	return nil
}

func (d *fakeDriver) Commit(ctx context.Context, name, ref string, _ bool) error {
	d.mu.Lock()
	hook := d.onCommit
	d.mu.Unlock()
	if hook != nil {
		hook()
	}
	if err := d.enter(ctx, "commit"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return errNoContainer
	}
	d.commits = append(d.commits, ref)
	d.images[ref] = maps.Clone(c.files)
	if _, set := d.imageSize[ref]; !set {
		d.imageSize[ref] = c.layerSize
	}
	return nil
}

func (d *fakeDriver) InitPID(ctx context.Context, name string) (int, error) {
	if err := d.enter(ctx, "pid"); err != nil {
		return 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil || !c.running {
		return 0, errors.New("container has no running init process")
	}
	return c.pid, nil
}

// ImageUserID answers like the CLI: the image must be there.
func (d *fakeDriver) ImageUserID(ctx context.Context, ref string) (int, error) {
	if err := d.enter(ctx, "imageuser"); err != nil {
		return 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.images[ref]; !ok {
		return 0, errors.New("No such image")
	}
	return d.imageUID, nil
}

func (d *fakeDriver) NetworkCommand() []string { return []string{"docker"} }

func (d *fakeDriver) ContainerImageLayers(ctx context.Context, _ string) (int, error) {
	if err := d.enter(ctx, "layers"); err != nil {
		return 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.layers, nil
}

func (d *fakeDriver) WritableLayerSize(ctx context.Context, name string) (int64, error) {
	if err := d.enter(ctx, "size"); err != nil {
		return 0, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return 0, errNoContainer
	}
	return c.layerSize, nil
}

func (d *fakeDriver) InspectImage(_ context.Context, ref string) (runtime.ImageInspection, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.images[ref]; !ok {
		return runtime.ImageInspection{}, runtime.ErrImageNotFound
	}
	size := d.imageSize[ref]
	in := runtime.ImageInspection{ID: "sha256:" + ref, RuntimeSizeBytes: &size, Entrypoint: []string{"/entry"}, Cmd: []string{"serve", "--all"}}
	if d.noEntrypoint {
		in.Entrypoint = nil
	}
	if d.noSize {
		in.RuntimeSizeBytes = nil
	}
	return in, nil
}

func (d *fakeDriver) RemoveImage(ctx context.Context, ref string) error {
	if err := d.enter(ctx, "rmi"); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.images[ref]; !ok {
		return errors.New("No such image")
	}
	delete(d.images, ref)
	d.removedImg = append(d.removedImg, ref)
	return nil
}

func (d *fakeDriver) Logs(context.Context, string, bool, int) (io.ReadCloser, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return io.NopCloser(strings.NewReader(d.logText)), nil
}

func (d *fakeDriver) ExecPTY(_ context.Context, id string, cmd []string) ([]string, error) {
	return append([]string{"docker", "exec", id}, cmd...), nil
}

// fakeHost answers the network and filter commands: a network exists once
// created, the chains once restored.
type fakeHost struct {
	mu        sync.Mutex
	resolv    string // the node's resolv.conf
	network   bool
	rules     map[string][]string // parent chain -> rules
	restores  []string
	rules6    string   // the last IPv6 load
	addresses string   // what inspecting containers says
	links     []string // bridges, each with an address of Docker in a container
	netErr    error
	filterErr error
}

func (h *fakeHost) run(_ context.Context, stdin, name string, args ...string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := name + " " + strings.Join(args, " ")
	switch {
	case name == "sh" && strings.Contains(line, "/etc/resolv.conf"):
		return h.resolv, nil
	case strings.HasPrefix(line, "ip link show"), strings.HasPrefix(line, "ip link delete"):
		device := args[len(args)-1]
		if !slices.Contains(h.links, device) {
			return "does not exist", errors.New("exit status 1")
		}
		if args[1] == "delete" {
			h.links = slices.DeleteFunc(h.links, func(s string) bool { return s == device })
		}
		return "", nil
	case strings.HasPrefix(line, "ip -o link show master"):
		return "", nil
	case strings.HasPrefix(line, "ip link add"):
		h.links = append(h.links, args[2])
		return "", nil
	case line == "ip -o -4 address show type bridge":
		var out strings.Builder
		for i, link := range h.links {
			fmt.Fprintf(&out, "%d: %s    inet 100.127.%d.1/24 scope global %s\n", i, link, i, link)
		}
		return out.String(), nil
	case name == "ip":
		return "default via 10.0.0.1 dev eth0\n", nil
	case strings.HasPrefix(line, "docker info"):
		return "cgroupfs\n", nil
	case strings.HasPrefix(line, "docker inspect"):
		if h.addresses == "" {
			return "Error: No such object", errors.New("exit status 1")
		}
		return h.addresses, nil
	case strings.HasPrefix(line, "docker network inspect"):
		if h.netErr != nil {
			return h.netErr.Error(), h.netErr
		}
		if !h.network {
			return "Error: No such network", errors.New("exit status 1")
		}
		return "gwcc0|false\n", nil
	case strings.HasPrefix(line, "docker network create"):
		if h.netErr != nil {
			return h.netErr.Error(), h.netErr
		}
		h.network = true
		return "", nil
	case name == "ip6tables-restore":
		h.rules6 = stdin
		return "", nil
	case name == "ip6tables" && args[2] == "-S":
		return h.rules6, nil
	case name == "ip6tables":
		return "", nil
	case name == "iptables-restore":
		if h.filterErr != nil {
			return h.filterErr.Error(), h.filterErr
		}
		h.restores = append(h.restores, stdin)
		return "", nil
	case name == "iptables" && args[2] == "-S":
		if rules, ok := h.rules[args[3]]; ok || len(h.restores) == 0 {
			return strings.Join(rules, "\n"), nil
		}
		return h.restores[len(h.restores)-1], nil
	case name == "iptables" && args[2] == "-I":
		h.rules[args[3]] = append([]string{"-A " + args[3] + " " + strings.Join(args[5:], " ")}, h.rules[args[3]]...)
		return "", nil
	}
	if name == "iptables" && args[2] == "-D" {
		rule := "-A " + args[3] + " " + strings.Join(args[4:], " ")
		at := slices.Index(h.rules[args[3]], rule)
		if at < 0 {
			return "iptables: Bad rule (does a matching rule exist in that chain?).", errors.New("exit status 1")
		}
		h.rules[args[3]] = slices.Delete(slices.Clone(h.rules[args[3]]), at, at+1)
	}
	return "", nil // the DOCKER-USER listing
}

func (h *fakeHost) restoreCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.restores)
}

type recorder struct {
	mu  sync.Mutex
	all []proto.ComputeContainerStatus
}

func (r *recorder) report(st proto.ComputeContainerStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, st)
}

func (r *recorder) list() []proto.ComputeContainerStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.all)
}

func (r *recorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = nil
}

func (r *recorder) wait(t *testing.T, what string, match func(proto.ComputeContainerStatus) bool) proto.ComputeContainerStatus {
	t.Helper()
	var found proto.ComputeContainerStatus
	eventually(t, "a status "+what, func() bool {
		for _, st := range r.list() {
			if match(st) {
				found = st
				return true
			}
		}
		return false
	}, func() string { return fmt.Sprintf("%+v", r.list()) })
	return found
}

func (r *recorder) state(t *testing.T, state, code string) proto.ComputeContainerStatus {
	t.Helper()
	return r.wait(t, state+"/"+code, func(st proto.ComputeContainerStatus) bool { return st.State == state && st.Code == code })
}

func eventually(t *testing.T, what string, ok func() bool, detail ...func() string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			more := ""
			for _, d := range detail {
				more += d()
			}
			t.Fatalf("never %s %s", what, more)
		}
		time.Sleep(3 * time.Millisecond)
	}
}

type fakeQuota struct {
	mu    sync.Mutex
	err   error
	calls []string
}

func (q *fakeQuota) Apply(dir string, project uint32, limit int64) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.calls = append(q.calls, fmt.Sprintf("%s %d %d", filepath.Base(dir), project, limit))
	return q.err
}

// fakeDisks keeps a disk's files beside its image while it is detached, so
// that they move with it, and refuses what volumedisk.Tool refuses.
type fakeDisks struct {
	mu       sync.Mutex
	attached map[string]string // image by mount
	sizes    map[string]int64
	held     map[string]bool
	fail     map[string]error // by operation
	calls    []string
}

func (d *fakeDisks) enter(op string) error {
	d.calls = append(d.calls, op)
	return d.fail[op]
}

func (d *fakeDisks) Attach(_ context.Context, image, mount string, size int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.enter("attach"); err != nil {
		return err
	}
	if size < d.sizes[image] || size < volumedisk.MinBytes {
		return volumedisk.ErrShrink
	}
	d.sizes[image], d.held[image] = size, true
	if d.attached[mount] != "" {
		return nil
	}
	if _, err := os.Stat(image + ".files"); err != nil {
		if err := errors.Join(os.WriteFile(image, nil, 0o600), os.MkdirAll(filepath.Join(image+".files", "lost+found"), 0o700)); err != nil {
			return err
		}
	}
	d.attached[mount] = image
	return errors.Join(os.MkdirAll(filepath.Dir(mount), 0o700), os.Rename(image+".files", mount))
}

func (d *fakeDisks) Attached(mount string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.attached[mount] != "", d.fail["attached"]
}

func (d *fakeDisks) Used(string) (int64, error) { return 4096, nil }

func (d *fakeDisks) Detach(_ context.Context, mount string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.enter("detach"); err != nil || d.attached[mount] == "" {
		return err
	}
	image := d.attached[mount]
	delete(d.attached, mount)
	return errors.Join(os.Rename(mount, image+".files"), os.Mkdir(mount, 0o711))
}

func (d *fakeDisks) Release(image string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.held, image)
	return d.enter("release")
}

func (d *fakeDisks) with(f func()) { d.mu.Lock(); defer d.mu.Unlock(); f() }

const (
	ccID   = "cc-0123456789ab"
	ccName = "gwcc-" + ccID
)

func driverOf(d runtime.Driver) func() runtime.Driver { return func() runtime.Driver { return d } }

type harness struct {
	m       *Manager
	cfg     Config
	d       *fakeDriver
	host    *fakeHost
	rec     *recorder
	quota   *fakeQuota
	disks   *fakeDisks
	storage string
	proc    string // the host's /proc

	mu       sync.Mutex
	grants   [][]int
	grantErr error
	dialed   []int
	dialErr  error
	onDial   func() // between opening the namespace and verifying it
}

func newHarness(t *testing.T, tweak ...func(*Config)) *harness {
	t.Helper()
	h := &harness{d: newFakeDriver(), host: &fakeHost{rules: map[string][]string{}}, rec: &recorder{}, quota: &fakeQuota{},
		disks:   &fakeDisks{attached: map[string]string{}, sizes: map[string]int64{}, held: map[string]bool{}, fail: map[string]error{}},
		storage: t.TempDir()}
	h.d.images["example/dev:1"] = map[string]string{"/etc/os-release": "busybox"}
	h.proc = t.TempDir()
	executable := filepath.Join(t.TempDir(), "gpuworks-agent")
	if err := os.WriteFile(executable, []byte("the agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.cfg = Config{
		Executable: executable, ProcRoot: h.proc, HostRoot: t.TempDir(),
		Driver: func() runtime.Driver { return h.d }, Report: h.rec.report, StateDir: t.TempDir(),
		StorageRoot: func(id uint) (storagefiles.Root, error) {
			if id != 2 {
				return storagefiles.Root{}, errors.New("storage is not configured on this node")
			}
			return storagefiles.Root{Dir: h.storage, Ready: true, Writable: true}, nil
		},
		Timezone: func() string { return "Asia/Shanghai" },
		GrantDevices: func(cc *runtime.WorkloadSpec, indexes []int) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.grantErr != nil {
				return h.grantErr
			}
			h.grants = append(h.grants, slices.Clone(indexes))
			cc.GPUIndexes = slices.Clone(indexes)
			if len(indexes) > 0 {
				cc.Env["NVIDIA_VISIBLE_DEVICES"] = strings.Trim(strings.Join(strings.Fields(fmt.Sprint(indexes)), ","), "[]")
			}
			return nil
		},
		Privileged: func() bool { return true },
		Command:    h.host.run,
		Dial: func(_ context.Context, pid, port int, verify netnsdial.Verify) (net.Conn, error) {
			h.mu.Lock()
			hook, err := h.onDial, h.dialErr
			h.dialed = append(h.dialed, pid)
			h.mu.Unlock()
			if hook != nil {
				hook()
			}
			if verr := verify(); verr != nil {
				return nil, fmt.Errorf("%w: %w", netnsdial.ErrTargetGone, verr)
			}
			if err != nil {
				return nil, err
			}
			a, b := net.Pipe()
			_ = b.Close()
			return a, nil
		},
		ShowLimits: func(int, func() error) (lxcfs.Shown, error) { return lxcfs.Shown{Memory: true, CPU: true}, nil },
		Quota:      h.quota, Disks: h.disks,
		Poll: 5 * time.Millisecond, Backoff: 5 * time.Millisecond, ModelWait: 20 * time.Millisecond, FilterEvery: time.Hour,
		MeasureEvery: time.Hour, MeasureTick: time.Hour, StatsEvery: time.Hour,
	}
	for _, f := range tweak {
		f(&h.cfg)
	}
	h.start()
	t.Cleanup(func() { h.m.Close() })
	return h
}

// start is the agent starting and hearing from the server.
func (h *harness) start() {
	h.m = New(h.cfg)
	h.m.ApplyUpdate(context.Background(), nil, &proto.ComputeContainerNetwork{Pool: "100.96.0.0/16"})
}

// restart is the agent restarting: a new Manager over the same node.
func (h *harness) restart() {
	h.m.Close()
	h.rec.reset()
	h.start()
}

func (h *harness) spec() proto.ComputeContainer {
	return proto.ComputeContainer{
		ID: ccID, Name: "alice-dev", Desired: proto.ComputeContainerDesiredRunning, Generation: 1, Binding: 1,
		Image:      "example/dev:1",
		RunProgram: true, Entrypoint: []string{"/bin/sh"}, Command: []string{"-c", "sleep infinity"},
		Env:        map[string]string{"JUPYTER_TOKEN": "t"},
		Mounts:     []proto.ComputeContainerMount{{StorageID: 2, Rel: "volumes/alice", Target: "/workspace", Volume: true, Format: proto.ComputeContainerVolumeDirectory, LimitBytes: 1 << 30}},
		GPUIndexes: []int{1, 3}, GPUIdents: []string{"GPU-b", "GPU-d"},
		CPUMillis: 4000, MemoryBytes: 8 << 30, PidsLimit: 4096, ShmBytes: 1 << 30,
		Access: proto.ComputeContainerAccess{AuthorizedKeys: []string{"ssh-ed25519 AAA alice"}},
	}
}

func (h *harness) apply(spec proto.ComputeContainer) {
	h.m.ApplyUpdate(context.Background(), []proto.ComputeContainer{spec}, nil)
}

func (h *harness) sync(specs ...proto.ComputeContainer) {
	h.m.ApplySync(context.Background(), specs, &proto.ComputeContainerNetwork{Pool: "100.96.0.0/16"})
}

func (h *harness) run(t *testing.T) proto.ComputeContainer {
	t.Helper()
	spec := h.spec()
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerRunning, "")
	return spec
}

func (h *harness) stopped(t *testing.T) proto.ComputeContainer {
	t.Helper()
	spec := h.run(t)
	h.write("/root/notes.txt", "hello")
	spec.Desired = proto.ComputeContainerDesiredStopped
	h.apply(spec)
	h.rec.state(t, proto.ComputeContainerStopped, "")
	h.rec.reset()
	return spec
}

func (h *harness) write(path, content string) {
	h.d.with(func() { h.d.containers[ccName].files[path] = content })
}

func (h *harness) file(path string) (v string) {
	h.d.with(func() {
		if c := h.d.containers[ccName]; c != nil {
			v = c.files[path]
		}
	})
	return v
}

func (h *harness) has() (ok bool) {
	h.d.with(func() { ok = h.d.containers[ccName] != nil })
	return ok
}

func (h *harness) runCount() (n int) {
	h.d.with(func() { n = len(h.d.runs) })
	return n
}

func (h *harness) lastRun() (cc runtime.WorkloadSpec) {
	h.d.with(func() { cc = h.d.runs[len(h.d.runs)-1] })
	return cc
}

func (h *harness) setFail(op string, err error) { h.d.with(func() { h.d.fail[op] = err }) }

func (h *harness) accessFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.cfg.StateDir, "compute_containers", "access", ccID, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
