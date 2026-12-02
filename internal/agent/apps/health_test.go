package apps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"syscall"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A starting instance says what it is doing: creating the container, then
// waiting for its health path, with what the probe saw each time that
// changes. When it gives up, APP_UNHEALTHY carries what the probe saw last;
// the container stays for its logs until a restart replaces it, and the
// instance's removal takes it.
func TestStartingReportsItsStepsAndTheLastProbe(t *testing.T) {
	h := newHarness(t)
	h.web.setStatus(401)
	spec := h.spec()
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppUnhealthy)
	if failed.Probe == nil || *failed.Probe != (proto.AppProbe{Status: 401}) {
		t.Fatalf("unhealthy probe = %+v", failed.Probe)
	}
	want := fmt.Sprintf("the app did not answer /health on port %d within 400ms (last: HTTP 401)", spec.WebPort)
	if failed.Message != want {
		t.Fatalf("message = %q, want %q", failed.Message, want)
	}
	var steps []string
	var seen []proto.AppProbe
	for _, st := range h.rec.snapshot() {
		if st.State != proto.AppStarting {
			continue
		}
		steps = append(steps, st.Step)
		if st.Probe != nil {
			seen = append(seen, *st.Probe)
		}
		if st.Step == "" {
			t.Fatalf("starting without a step: %+v", st)
		}
	}
	if len(steps) < 3 || steps[0] != proto.AppStepCreating || steps[1] != proto.AppStepAwaitingHealth {
		t.Fatalf("steps = %v", steps)
	}
	// One report per change of what the probe sees, not one per probe.
	if len(seen) == 0 || seen[0] != (proto.AppProbe{Status: 401}) {
		t.Fatalf("probes reported while waiting = %+v", seen)
	}
	for i := 1; i < len(seen); i++ {
		if seen[i] == seen[i-1] {
			t.Fatalf("the same probe result reported twice in one attempt: %+v", seen)
		}
	}
	name := ContainerName(testID)
	if !h.driver.has(name) {
		t.Fatal("the unhealthy container was removed; its logs are gone")
	}

	// A restart is a new generation: the kept container is replaced.
	h.web.stop() // the fake app's listener does not go with its container
	h.web.setStatus(200)
	spec.Generation = 2
	h.m.ApplyUpdate([]proto.AppDesiredState{spec}, nil)
	h.rec.waitFor(t, "running generation 2", func(st proto.AppStatus) bool {
		return st.State == proto.AppRunning && st.Generation == 2
	})
	if got := h.driver.containers[name].labels[LabelGeneration]; got != "2" {
		t.Fatalf("container generation after the restart = %q", got)
	}
	running := h.rec.snapshot()
	if last := running[len(running)-1]; last.Probe != nil || last.Step != "" || last.Code != "" {
		t.Fatalf("running status carries %+v", last)
	}

	// Deleting the instance removes the container.
	h.m.ApplyUpdate(nil, []string{testID})
	eventually(t, "container removed", func() bool { return !h.driver.has(name) })
}

// Nothing listening on the web port is a refused connection, which the
// unhealthy failure carries.
func TestProbeSeesARefusedConnection(t *testing.T) {
	h := newHarness(t)
	h.driver.onRun = func(runtime.WorkloadSpec) {} // the app listens elsewhere
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppUnhealthy)
	if failed.Probe == nil || *failed.Probe != (proto.AppProbe{Error: proto.AppProbeRefused}) {
		t.Fatalf("probe = %+v", failed.Probe)
	}
}

// A health path served only below the base path answers 404 at the root of
// the port, which is where the probe asks.
func TestProbeAsksAtTheRootOfThePort(t *testing.T) {
	h := newHarness(t)
	h.web.setStatus(404)
	spec := h.spec()
	spec.HealthPath = "healthz" // relative: asked as /healthz
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	failed := h.rec.waitState(t, proto.AppFailed, proto.ErrorAppUnhealthy)
	if failed.Probe == nil || failed.Probe.Status != 404 {
		t.Fatalf("probe = %+v", failed.Probe)
	}
	if healthPath(spec) != "/healthz" {
		t.Fatalf("health path = %q", healthPath(spec))
	}
}

func TestProbeErrorClasses(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, proto.AppProbeRefused},
		{&net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}, proto.AppProbeReset},
		{fmt.Errorf("Get: %w", io.EOF), proto.AppProbeReset},
		{fmt.Errorf("Get: %w", context.DeadlineExceeded), proto.AppProbeTimeout},
		{timeoutErr{}, proto.AppProbeTimeout},
		{errors.New("no route"), proto.AppProbeOther},
	} {
		if got := probeErrorClass(tc.err); got != tc.want {
			t.Errorf("%v: class %q, want %q", tc.err, got, tc.want)
		}
	}
	if probeText(proto.AppProbe{Error: proto.AppProbeRefused}) != "connection refused" || probeText(proto.AppProbe{Status: 401}) != "HTTP 401" {
		t.Fatal("probe text")
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }
