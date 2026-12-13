package apps

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// start brings up the container of spec: it adopts one already running for
// the same generation, else replaces whatever is there. It returns a failure
// code and message, or "" once the instance passed its probe.
func (w *worker) start(ctx context.Context, spec proto.AppDesiredState) (code, message string) {
	driver := w.m.driver()
	if !runsContainers(driver) {
		return proto.ErrorAppRuntimeUnsupported, "this node's runtime cannot run app containers"
	}
	if spec.Privileged && !runtime.SupportsPrivileged(driver) {
		return proto.ErrorAppPrivilegedUnsupported, "this node's runtime cannot run a privileged container"
	}
	name := ContainerName(w.id)
	st, err := driver.Status(ctx, name)
	if err != nil {
		return proto.ErrorAppStart, "inspect container: " + err.Error()
	}
	if st.Exists && st.Running {
		if gen, ok := w.observedGeneration(ctx, driver); ok && gen == spec.Generation {
			return w.adopt(ctx, driver, spec)
		}
	}
	if st.Exists {
		w.m.log.Info("replacing app container", "app_instance", w.id, "container", name, "generation", spec.Generation)
		if err := w.removeContainer(ctx, driver); err != nil {
			return proto.ErrorAppStart, "remove previous container: " + err.Error()
		}
	}

	launch, err := prepareImage(ctx, w.m.cfg.Puller, driver, imageRequest(spec), w.m.log.With("app_instance", w.id), func(ev pullEvent) {
		w.reportProgress(spec, ev.message, ev.fraction, ev.done, ev.total)
	})
	if err != nil {
		return proto.ErrorAppImagePull, err.Error()
	}
	mounts, err := w.m.resolveMounts(spec.App, spec.Mounts, driver)
	if err != nil {
		return proto.ErrorAppMount, err.Error()
	}
	if err := w.m.portFree(driver, spec.WebPort); err != nil {
		return proto.ErrorAppPortInUse, err.Error()
	}
	if code, message := w.ensureEndpoint(spec); code != "" {
		return code, message
	}
	sandboxDir := w.startSandbox(spec)
	ws := buildWorkload(spec, launch, mounts, w.m.cfg.Network(), sandboxDir, w.m.cfg.Timezone())
	w.m.ownerLabel(ws.Labels)
	w.emit(proto.AppStatus{ID: w.id, State: proto.AppStarting, Generation: spec.Generation, Step: proto.AppStepCreating, Message: "creating container"})
	if _, err := driver.Run(ctx, ws); err != nil {
		return startFailure(err, proto.ErrorAppStart)
	}
	w.writeMarker(spec.Generation)
	return w.awaitHealthy(ctx, driver, spec)
}

// adopt takes over a container that already runs this generation (an agent
// restart): its endpoint and sandbox come back, then the probe decides.
func (w *worker) adopt(ctx context.Context, driver runtime.Driver, spec proto.AppDesiredState) (string, string) {
	w.m.log.Info("adopting running app container", "app_instance", w.id, "generation", spec.Generation)
	if code, message := w.ensureEndpoint(spec); code != "" {
		return code, message
	}
	w.startSandbox(spec)
	return w.awaitHealthy(ctx, driver, spec)
}

// imageRequest is spec's image with the server's pull plan; an instance the
// server planned no sources for is pulled from its own reference.
func imageRequest(spec proto.AppDesiredState) pullRequest {
	req := pullRequest{ref: spec.Image, candidates: spec.ImagePullCandidates, opts: imagepull.Options{LaunchIntent: true, NodeProxy: true}}
	if len(req.candidates) == 0 {
		req.candidates = []proto.ImagePullCandidate{{Ref: spec.Image}}
	}
	return req
}

// runsContainers reports whether driver creates containers at all: the host
// runtime runs engines as host processes and has no container to give an app.
func runsContainers(driver runtime.Driver) bool {
	return driver != nil && runtime.TargetOf(driver).View != runtime.ViewNone
}

// observedGeneration is the generation a running container was created for:
// its label where the runtime reports labels, else the marker this agent
// wrote when it created it.
func (w *worker) observedGeneration(ctx context.Context, driver runtime.Driver) (int64, bool) {
	if inspector, ok := driver.(runtime.WorkloadInspector); ok {
		inspected, err := inspector.InspectWorkload(ctx, ContainerName(w.id))
		if err == nil {
			if raw, ok := inspected.Labels[LabelGeneration]; ok {
				gen, err := strconv.ParseInt(raw, 10, 64)
				return gen, err == nil
			}
		}
	}
	return w.m.readMarker(w.id)
}

// awaitHealthy probes the new container until it answers, exits or runs out
// of time, and reports running when it answers. While it waits it reports
// the step awaiting_health, again whenever what the probe sees changes (an
// HTTP status, a connection error class), so the console shows why the app
// is not up yet; on APP_UNHEALTHY w.lastProbe is what it saw last.
func (w *worker) awaitHealthy(ctx context.Context, driver runtime.Driver, spec proto.AppDesiredState) (string, string) {
	name := ContainerName(w.id)
	deadline := time.Now().Add(w.m.cfg.HealthTimeout)
	ticker := time.NewTicker(w.m.cfg.HealthInterval)
	defer ticker.Stop()
	w.lastProbe = nil
	w.reportWaiting(spec, nil)
	for {
		st, err := driver.Status(ctx, name)
		switch {
		case ctx.Err() != nil:
			return proto.ErrorAppStart, ctx.Err().Error()
		case err != nil:
			w.m.log.Warn("app container check failed", "app_instance", w.id, "err", err)
		case !st.Exists || !st.Running:
			return proto.ErrorAppStart, exitMessage(st)
		default:
			ok, seen := probe(ctx, spec)
			if ok {
				w.report(spec, proto.AppRunning, "", "")
				return "", ""
			}
			if ctx.Err() != nil {
				return proto.ErrorAppStart, ctx.Err().Error()
			}
			if w.lastProbe == nil || *w.lastProbe != seen {
				w.lastProbe = &seen
				w.reportWaiting(spec, w.lastProbe)
			}
		}
		if time.Now().After(deadline) {
			last := "not probed"
			if w.lastProbe != nil {
				last = probeText(*w.lastProbe)
			}
			return proto.ErrorAppUnhealthy, fmt.Sprintf("the app did not answer %s within %s (last: %s)", probeTarget(spec), w.m.cfg.HealthTimeout, last)
		}
		select {
		case <-ctx.Done():
			return proto.ErrorAppStart, ctx.Err().Error()
		case <-ticker.C:
		}
	}
}

// teardown stops the instance: its endpoint, its container (removed: a
// restart creates it anew from the same data), its sandbox.
func (w *worker) teardown(ctx context.Context) error {
	w.closeEndpoint()
	driver := w.m.driver()
	if driver == nil {
		return errors.New("no container runtime is configured")
	}
	if err := w.removeContainer(ctx, driver); err != nil {
		return err
	}
	w.m.dropMarker(w.id)
	return nil
}

// remove tears the instance down for good; false means it has to be retried.
func (w *worker) remove(ctx context.Context) bool {
	w.up = false
	w.emit(proto.AppStatus{ID: w.id, State: proto.AppRemoving})
	if err := w.teardown(ctx); err != nil {
		w.m.log.Warn("app instance removal pending", "app_instance", w.id, "err", err)
		w.emit(proto.AppStatus{ID: w.id, State: proto.AppRemoving, Message: "removal pending: " + err.Error()})
		return false
	}
	w.emit(proto.AppStatus{ID: w.id, State: proto.AppStopped})
	return true
}

// removeContainer stops and deletes the container, if there is one, and the
// sandbox containers it may have left.
func (w *worker) removeContainer(ctx context.Context, driver runtime.Driver) error {
	name := ContainerName(w.id)
	st, err := driver.Status(ctx, name)
	if err != nil {
		return fmt.Errorf("inspect container %s: %w", name, err)
	}
	if st.Exists {
		if err := driver.Stop(ctx, name); err != nil {
			// Remove is forced; a failed stop only loses the graceful exit.
			w.m.log.Warn("app container stop failed; removing it forcibly", "app_instance", w.id, "err", err)
		}
		if err := driver.Remove(ctx, name); err != nil {
			return fmt.Errorf("remove container %s: %w", name, err)
		}
	}
	w.m.stopSandbox(w.id)
	w.sandboxOn = false
	return nil
}

// startSandbox starts the instance's sandbox endpoint when it asks for one
// and the node can give it, returning the host directory to bind ("" for
// none). Not getting one does not stop the app: its status says why.
func (w *worker) startSandbox(spec proto.AppDesiredState) string {
	w.sandboxNo = ""
	if !spec.Sandbox {
		return ""
	}
	if ok, reason := w.m.sandboxSupport(); !ok {
		w.sandboxNo = reason
		return ""
	}
	dir, err := w.m.cfg.Sandbox.Start(w.id, spec.SandboxLimits)
	if err != nil {
		w.m.log.Warn("app sandbox endpoint unavailable", "app_instance", w.id, "err", err)
		w.sandboxNo = "sandbox endpoint failed to start: " + err.Error()
		w.sandboxOn = false
		return ""
	}
	w.sandboxOn = true
	return dir
}

// sandboxStatus is the sandbox part of a status (nil when not asked for).
func (w *worker) sandboxStatus(spec proto.AppDesiredState) *proto.AppSandboxStatus {
	if !spec.Sandbox {
		return nil
	}
	if !w.sandboxOn {
		reason := w.sandboxNo
		if reason == "" {
			_, reason = w.m.sandboxSupport()
		}
		if reason == "" {
			reason = "sandbox endpoint is not running"
		}
		return &proto.AppSandboxStatus{Available: false, Reason: reason}
	}
	st := w.m.cfg.Sandbox.Status(w.id)
	return &st
}

func (m *Manager) markerPath(id string) string {
	if m.cfg.StateDir == "" {
		return ""
	}
	return filepath.Join(m.cfg.StateDir, "apps", id+".generation")
}

func (w *worker) writeMarker(gen int64) {
	path := w.m.markerPath(w.id)
	if path == "" {
		return
	}
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = os.WriteFile(path, []byte(strconv.FormatInt(gen, 10)), 0o600)
	}
	if err != nil {
		w.m.log.Warn("app generation marker not written; a restarted agent recreates the container", "app_instance", w.id, "err", err)
	}
}

func (m *Manager) readMarker(id string) (int64, bool) {
	path := m.markerPath(id)
	if path == "" {
		return 0, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	gen, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	return gen, err == nil
}

func (m *Manager) dropMarker(id string) {
	if path := m.markerPath(id); path != "" {
		_ = os.Remove(path)
	}
}
