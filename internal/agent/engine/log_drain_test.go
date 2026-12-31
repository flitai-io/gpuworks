package engine

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// drainCall is what one LogDrain call saw of the container it was handed.
type drainCall struct {
	uuid     string
	exited   bool
	exists   bool // the container still existed while the drain ran
	running  bool
	released bool
	// existsAtRelease: the container still existed when release ran.
	existsAtRelease bool
}

type drainRecorder struct {
	mu    sync.Mutex
	calls []*drainCall
}

func (r *drainRecorder) drain(driver *livenessDriver) LogDrain {
	return func(ctx context.Context, uuid string, exited bool) func() {
		st, _ := driver.Status(ctx, containerName(uuid))
		call := &drainCall{uuid: uuid, exited: exited, exists: st.Exists, running: st.Running}
		r.mu.Lock()
		r.calls = append(r.calls, call)
		r.mu.Unlock()
		return func() {
			r.mu.Lock()
			defer r.mu.Unlock()
			call.released = true
			call.existsAtRelease = driver.exists(containerName(uuid))
		}
	}
}

func (r *drainRecorder) snapshot() []drainCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]drainCall, len(r.calls))
	for i, call := range r.calls {
		out[i] = *call
	}
	return out
}

// A container that dies on its own is drained while its output still exists:
// after it stopped, before it is removed, and told that it exited by itself.
func TestLogDrainRunsBetweenAContainerExitAndItsRemoval(t *testing.T) {
	driver := newLivenessDriver()
	e, log := newLivenessEngine(t, driver)
	rec := &drainRecorder{}
	WithLogDrain(rec.drain(driver))(e)
	spec := runningSpec("drain-crash", healthyEngine(t))
	serve(t, e, log, spec)

	driver.exit(containerName(spec.UUID), 127, false)
	e.checkLiveness(context.Background())
	log.waitFor(t, proto.InstFailed, 1)

	calls := rec.snapshot()
	if len(calls) != 1 {
		t.Fatalf("drain calls = %+v, want one", calls)
	}
	got := calls[0]
	if got.uuid != spec.UUID || !got.exited || !got.exists || got.running {
		t.Fatalf("drain saw %+v, want the exited container of %s before its removal", got, spec.UUID)
	}
	if !got.released || got.existsAtRelease {
		t.Fatalf("drain release = %+v, want it to run once the container is gone", got)
	}
	waitIdle(t, e, spec.UUID)
}

// A removal that stops a running container drains after the stop, so the
// engine's shutdown lines are included, and says the container did not exit
// by itself.
func TestLogDrainAfterStoppingARunningContainer(t *testing.T) {
	driver := newLivenessDriver()
	e, _ := newLivenessEngine(t, driver)
	rec := &drainRecorder{}
	WithLogDrain(rec.drain(driver))(e)
	driver.containers[containerName("drain-stop")] = &livenessContainer{running: true}

	if err := e.removeContainer(context.Background(), "drain-stop"); err != nil {
		t.Fatal(err)
	}
	calls := rec.snapshot()
	if len(calls) != 1 {
		t.Fatalf("drain calls = %+v, want one", calls)
	}
	if got := calls[0]; got.exited || !got.exists || got.running || !got.released || got.existsAtRelease {
		t.Fatalf("drain saw %+v, want a stopped (not exited) container drained before removal", got)
	}
}

// release runs even when the removal fails, and nothing is drained for a
// container that does not exist.
func TestLogDrainReleasesAfterAFailedRemovalAndSkipsAbsentContainers(t *testing.T) {
	driver := newLivenessDriver()
	e, _ := newLivenessEngine(t, driver)
	rec := &drainRecorder{}
	WithLogDrain(rec.drain(driver))(e)
	driver.containers[containerName("drain-rm-fails")] = &livenessContainer{exitCode: 1}
	driver.removeErrs = 1

	err := e.removeContainer(context.Background(), "drain-rm-fails")
	if err == nil || !strings.Contains(err.Error(), "already in progress") {
		t.Fatalf("removeContainer err = %v, want the injected removal failure", err)
	}
	calls := rec.snapshot()
	if len(calls) != 1 || !calls[0].exited || !calls[0].released || !calls[0].existsAtRelease {
		t.Fatalf("drain calls = %+v, want one released drain with the container still there", calls)
	}

	if err := e.removeContainer(context.Background(), "drain-absent"); err != nil {
		t.Fatal(err)
	}
	if calls := rec.snapshot(); len(calls) != 1 {
		t.Fatalf("an absent container was drained: %+v", calls)
	}
}

// An engine without a drain removes containers as before.
func TestRemoveContainerWithoutLogDrain(t *testing.T) {
	driver := newLivenessDriver()
	e, _ := newLivenessEngine(t, driver)
	driver.containers[containerName("no-drain")] = &livenessContainer{exitCode: 1}
	if err := e.removeContainer(context.Background(), "no-drain"); err != nil {
		t.Fatal(err)
	}
	if driver.exists(containerName("no-drain")) {
		t.Fatal("the container was not removed")
	}
}

// Even a CLI/model inspection failure before the first health check must have
// its full diagnostic drained before runtime removal destroys the output.
func TestStartupFailureDrainsDiagnosticBeforeRemoval(t *testing.T) {
	driver := newLivenessDriver()
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("startup-pooling-failure", 1)
	name := containerName(spec.UUID)
	driver.containers[name] = &livenessContainer{exitCode: 1}
	driver.logs = "Traceback: model registry inspection\nValueError: Model architectures failed to be inspected\n"
	var drained string
	released := false
	WithLogDrain(func(ctx context.Context, uuid string, exited bool) func() {
		if uuid != spec.UUID || !exited || !driver.exists(name) {
			t.Errorf("drain did not see the exited startup container")
		}
		output, err := driver.Logs(ctx, name, false, 200)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(output)
		output.Close()
		if err != nil {
			t.Fatal(err)
		}
		drained = string(data)
		return func() { released = true }
	})(e)
	if e.probeAndReport(t.Context(), spec, name) {
		t.Fatal("failed startup marked ready")
	}
	if drained != driver.logs || !released || driver.exists(name) {
		t.Fatalf("startup diagnostic not retained before removal: %q released=%v", drained, released)
	}
	states := log.states(proto.InstFailed)
	if len(states) != 1 || !strings.Contains(states[0].Message, "failed to be inspected") {
		t.Fatalf("failed startup status: %+v", states)
	}
}

// destructiveStopDriver models Kubernetes pods, where Stop deletes the pod
// (and its logs) rather than leaving a stopped container behind for Remove.
type destructiveStopDriver struct {
	*livenessDriver
	stopCalls int
}

func (d *destructiveStopDriver) StopRemovesContainer() bool { return true }

func (d *destructiveStopDriver) Stop(ctx context.Context, id string) error {
	d.stopCalls++
	return d.livenessDriver.Remove(ctx, id)
}

// On a runtime whose Stop deletes the container (Kubernetes pods), draining
// must run before Stop deletes the pod, for both exited and running pods, and
// an already-exited pod skips the redundant graceful Stop.
func TestLogDrainRunsBeforeDestructiveStop(t *testing.T) {
	for _, tc := range []struct {
		name          string
		running       bool
		wantExited    bool
		wantStopCalls int
	}{
		{"exited pod", false, true, 0},
		{"running pod", true, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := newLivenessDriver()
			base.logs = "fatal: cuda out of memory\n"
			driver := &destructiveStopDriver{livenessDriver: base}
			e, _ := newLivenessEngine(t, driver)
			uuid := "kube-drain-" + strings.ReplaceAll(tc.name, " ", "-")
			name := containerName(uuid)
			base.containers[name] = &livenessContainer{running: tc.running, exitCode: 1}
			var gotLogs string
			var sawExists, sawExited, released, existsAtRelease bool
			WithLogDrain(func(ctx context.Context, id string, exited bool) func() {
				sawExited = exited
				sawExists = base.exists(name)
				if rc, err := driver.Logs(ctx, name, false, 100); err == nil {
					b, _ := io.ReadAll(rc)
					rc.Close()
					gotLogs = string(b)
				}
				return func() {
					released = true
					existsAtRelease = base.exists(name)
				}
			})(e)
			if err := e.removeContainer(context.Background(), uuid); err != nil {
				t.Fatalf("removeContainer: %v", err)
			}
			if !sawExists || sawExited != tc.wantExited || gotLogs != base.logs {
				t.Fatalf("drain saw exists=%v exited=%v logs=%q, want exists=true exited=%v logs=%q",
					sawExists, sawExited, gotLogs, tc.wantExited, base.logs)
			}
			if !released || existsAtRelease || base.exists(name) {
				t.Fatalf("after removal: released=%v existsAtRelease=%v exists=%v", released, existsAtRelease, base.exists(name))
			}
			if driver.stopCalls != tc.wantStopCalls {
				t.Fatalf("stopCalls = %d, want %d", driver.stopCalls, tc.wantStopCalls)
			}
		})
	}
}

// failAfterContainer reclaims and reports InstFailed when an attempt's
// deadline expires, but skips both on context.Canceled so intentional stops
// report InstStopped via finishEnsure and agent shutdowns leave workloads for
// adoption.
func TestFailAfterContainerDistinguishesDeadlineFromCancel(t *testing.T) {
	t.Run("deadline exceeded reclaims and reports failed", func(t *testing.T) {
		driver := newLivenessDriver()
		e, log := newLivenessEngine(t, driver)
		spec := runningSpec("deadline-reclaim", 1)
		name := containerName(spec.UUID)
		driver.containers[name] = &livenessContainer{running: true}

		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		e.failAfterContainer(ctx, spec, proto.RuntimeFailure{Code: proto.ErrorContainerRunFailed, Phase: proto.PhaseContainerLaunch}, "start timed out")

		if driver.exists(name) {
			t.Fatal("container was left behind after failAfterContainer under expired deadline")
		}
		if states := log.states(proto.InstFailed); len(states) != 1 {
			t.Fatalf("failed states = %+v, want 1", states)
		}
	})

	t.Run("context canceled does not reclaim or emit InstFailed", func(t *testing.T) {
		driver := newLivenessDriver()
		e, log := newLivenessEngine(t, driver)
		spec := runningSpec("cancel-no-fail", 1)
		name := containerName(spec.UUID)
		driver.containers[name] = &livenessContainer{running: true}

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		e.failAfterContainer(ctx, spec, proto.RuntimeFailure{Code: proto.ErrorContainerRunFailed, Phase: proto.PhaseContainerLaunch}, "canceled")

		if !driver.exists(name) {
			t.Fatal("container was deleted under context.Canceled")
		}
		if states := log.states(proto.InstFailed); len(states) != 0 {
			t.Fatalf("unexpected failed states under cancel: %+v", states)
		}
	})
}

type blockingRunDriver struct {
	*livenessDriver
	started chan struct{}
	cause   chan error
}

func (d *blockingRunDriver) Run(ctx context.Context, spec runtime.WorkloadSpec) (string, error) {
	d.mu.Lock()
	d.containers[spec.Name] = &livenessContainer{running: false}
	d.mu.Unlock()
	close(d.started)
	<-ctx.Done()
	d.cause <- context.Cause(ctx)
	return "", ctx.Err()
}

// Stopping or deleting a starting deployment cancels Run with
// runtime.ErrLaunchCancelled, reclaims the workload via finishEnsure, and
// emits InstStopped without a spurious InstFailed.
func TestStopDuringRunEmitsStoppedNotFailed(t *testing.T) {
	base := newLivenessDriver()
	driver := &blockingRunDriver{
		livenessDriver: base,
		started:        make(chan struct{}),
		cause:          make(chan error, 1),
	}
	e, log := newLivenessEngine(t, driver)
	spec := runningSpec("stop-while-starting", 1)
	name := containerName(spec.UUID)

	e.SetDesiredFull(context.Background(), []proto.InstanceDesiredState{spec})
	<-driver.started

	e.SetDesiredFull(context.Background(), nil)

	select {
	case cause := <-driver.cause:
		if !errors.Is(cause, runtime.ErrLaunchCancelled) {
			t.Fatalf("Run cancel cause = %v, want runtime.ErrLaunchCancelled", cause)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Run cancellation")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if len(log.states(proto.InstStopped)) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(log.states(proto.InstStopped)) == 0 {
		log.mu.Lock()
		got := append([]proto.InstanceStatus(nil), log.all...)
		log.mu.Unlock()
		t.Fatalf("expected InstStopped after stop-while-starting, got states: %+v", got)
	}
	if failed := log.states(proto.InstFailed); len(failed) != 0 {
		t.Fatalf("unexpected spurious InstFailed during intentional stop: %+v", failed)
	}
	if base.exists(name) {
		t.Fatal("container was left behind after stop-while-starting")
	}
}
