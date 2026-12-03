package apps

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// wsDriver is the fake runtime with what workspaces need, behaving like the
// docker CLI driver: each container has a writable layer (files by path)
// that Stop keeps and Remove drops, StartContainer refuses a missing or
// running container, Commit copies the layer onto an image (the mounts are
// never in it), Run starts a container with its image's files, and every
// call can be made to fail.
type wsDriver struct {
	*fakeDriver

	wmu         sync.Mutex
	layers      map[string]map[string]string // container -> files
	imageFiles  map[string]map[string]string // image -> files
	imageSize   map[string]int64
	layerSize   map[string]int64
	layerDir    map[string]string
	commits     []string
	starts      []string
	removedImgs []string
	startErr    error
	commitErr   error
	sizeErr     error
	onCommit    func(name, ref string)
	noDir       bool
	noImageSize bool // InspectImage reports no size, as nerdctl's does
}

func newWSDriver(f *fakeDriver) *wsDriver {
	return &wsDriver{fakeDriver: f, layers: map[string]map[string]string{}, imageFiles: map[string]map[string]string{},
		imageSize: map[string]int64{}, layerSize: map[string]int64{}, layerDir: map[string]string{}}
}

func (d *wsDriver) PublishesPorts() bool { return true }

func (d *wsDriver) Run(ctx context.Context, spec runtime.WorkloadSpec) (string, error) {
	id, err := d.fakeDriver.Run(ctx, spec)
	if err != nil {
		return id, err
	}
	d.wmu.Lock()
	d.layers[spec.Name] = maps.Clone(d.imageFiles[spec.Image])
	if d.layers[spec.Name] == nil {
		d.layers[spec.Name] = map[string]string{}
	}
	d.wmu.Unlock()
	return id, nil
}

func (d *wsDriver) Remove(ctx context.Context, name string) error {
	if err := d.fakeDriver.Remove(ctx, name); err != nil {
		return err
	}
	d.wmu.Lock()
	delete(d.layers, name)
	d.wmu.Unlock()
	return nil
}

func (d *wsDriver) StartContainer(_ context.Context, name string) error {
	d.wmu.Lock()
	err := d.startErr
	d.starts = append(d.starts, name)
	d.wmu.Unlock()
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.containers[name]
	if c == nil {
		return fmt.Errorf("Error response from daemon: No such container: %s", name)
	}
	c.running, c.exitCode = true, 0
	return nil
}

func (d *wsDriver) Commit(_ context.Context, name, ref string, _ bool) error {
	d.wmu.Lock()
	err, hook := d.commitErr, d.onCommit
	d.commits = append(d.commits, name+">"+ref)
	d.wmu.Unlock()
	if hook != nil {
		hook(name, ref)
	}
	if err != nil {
		return err
	}
	d.wmu.Lock()
	defer d.wmu.Unlock()
	layer, ok := d.layers[name]
	if !ok {
		return fmt.Errorf("Error response from daemon: No such container: %s", name)
	}
	d.imageFiles[ref] = maps.Clone(layer)
	if _, set := d.imageSize[ref]; !set {
		d.imageSize[ref] = d.layerSize[name]
	}
	d.mu.Lock()
	d.images[ref] = true
	d.mu.Unlock()
	return nil
}

func (d *wsDriver) WritableLayerSize(_ context.Context, name string) (int64, error) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if d.sizeErr != nil {
		return 0, d.sizeErr
	}
	return d.layerSize[name], nil
}

func (d *wsDriver) WritableLayerDir(_ context.Context, name string) (string, error) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	if d.noDir || d.layerDir[name] == "" {
		return "", errors.New("container has no overlay2 upper directory (storage driver \"btrfs\")")
	}
	return d.layerDir[name], nil
}

func (d *wsDriver) InspectImage(_ context.Context, ref string) (runtime.ImageInspection, error) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.mu.Lock()
	present := d.images[ref]
	d.mu.Unlock()
	if !present {
		return runtime.ImageInspection{}, runtime.ErrImageNotFound
	}
	size := d.imageSize[ref]
	if d.noImageSize {
		return runtime.ImageInspection{ID: "sha256:" + strings.ReplaceAll(ref, ":", "-")}, nil
	}
	return runtime.ImageInspection{ID: "sha256:" + strings.ReplaceAll(ref, ":", "-"), RuntimeSizeBytes: &size}, nil
}

func (d *wsDriver) RemoveImage(_ context.Context, ref string) error {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.removedImgs = append(d.removedImgs, ref)
	delete(d.imageFiles, ref)
	d.mu.Lock()
	delete(d.images, ref)
	d.mu.Unlock()
	return nil
}

// write puts a file into a container's writable layer, as a user would.
func (d *wsDriver) write(name, path, content string) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	d.layers[name][path] = content
}

func (d *wsDriver) file(name, path string) (string, bool) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	v, ok := d.layers[name][path]
	return v, ok
}

func (d *wsDriver) with(f func(d *wsDriver)) {
	d.wmu.Lock()
	defer d.wmu.Unlock()
	f(d)
}

// wsRecorder collects workspace statuses.
type wsRecorder struct {
	mu  sync.Mutex
	all []proto.AppWorkspaceStatus
}

func (r *wsRecorder) report(st proto.AppWorkspaceStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = append(r.all, st)
}

func (r *wsRecorder) snapshot() []proto.AppWorkspaceStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]proto.AppWorkspaceStatus(nil), r.all...)
}

func (r *wsRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = nil
}

func (r *wsRecorder) wait(t *testing.T, what string, match func(proto.AppWorkspaceStatus) bool) proto.AppWorkspaceStatus {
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
	t.Fatalf("no workspace status %s; got %+v", what, r.snapshot())
	return proto.AppWorkspaceStatus{}
}

func (r *wsRecorder) waitState(t *testing.T, state, code string) proto.AppWorkspaceStatus {
	t.Helper()
	return r.wait(t, state+"/"+code, func(st proto.AppWorkspaceStatus) bool { return st.State == state && st.Code == code })
}

const wsID = "ws-0123456789ab"

// wsHarness is a manager over the workspace-capable fake runtime that
// grants cards through a recording fake of the engine's device injection.
type wsHarness struct {
	*harness
	ws       *wsDriver
	rec      *wsRecorder
	gmu      sync.Mutex
	grants   [][]int
	grantErr error
}

func newWSHarness(t *testing.T, tweak ...func(*Config)) *wsHarness {
	t.Helper()
	w := &wsHarness{rec: &wsRecorder{}}
	h := newHarness(t, append([]func(*Config){func(c *Config) {
		c.ReportWorkspace = w.rec.report
		c.JobPoll = 10 * time.Millisecond
		c.GrantDevices = func(ws *runtime.WorkloadSpec, indexes []int) error {
			w.gmu.Lock()
			defer w.gmu.Unlock()
			if w.grantErr != nil {
				return w.grantErr
			}
			w.grants = append(w.grants, append([]int(nil), indexes...))
			ws.GPUIndexes = append([]int(nil), indexes...)
			ws.Env["NVIDIA_VISIBLE_DEVICES"] = strings.Trim(strings.Join(strings.Fields(fmt.Sprint(indexes)), ","), "[]")
			return nil
		}
		c.Driver = func() runtime.Driver { return w.ws }
	}}, tweak...)...)
	w.harness = h
	w.ws = newWSDriver(h.driver)
	h.driver.images["example/dev:1"] = true
	w.ws.imageFiles["example/dev:1"] = map[string]string{"/etc/os-release": "busybox"}
	return w
}

func (w *wsHarness) spec() proto.AppWorkspace {
	return proto.AppWorkspace{
		ID: wsID, Instance: testID, App: "devbox", Name: "alice-dev",
		Desired: proto.WorkspaceDesiredRunning, Generation: 1, Binding: 1,
		Image:      "example/dev:1",
		Entrypoint: []string{"/bin/sh"}, Command: []string{"-c", "sleep infinity"},
		Env:        map[string]string{"JUPYTER_TOKEN": "t"},
		Mounts:     []proto.AppMount{{StorageID: 2, Rel: ".gpuworks/apps/devbox/" + testID, Target: "/data"}},
		GPUIndexes: []int{1, 3}, GPUIdents: []string{"GPU-b", "GPU-d"},
		Ports:    []proto.AppWorkspacePort{{Name: "ssh", Port: 22, HostPort: 28301}, {Name: "jupyter-lab", Port: 8888, HostPort: 28302}},
		ShmBytes: 1 << 30, User: "1000:1000", WorkingDir: "/data",
	}
}

func (w *wsHarness) apply(spec proto.AppWorkspace) {
	w.m.ApplyWorkspacesUpdate([]proto.AppWorkspace{spec})
}

func (w *wsHarness) grantCount() int {
	w.gmu.Lock()
	defer w.gmu.Unlock()
	return len(w.grants)
}
