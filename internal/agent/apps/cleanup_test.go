package apps

import (
	"bytes"
	"context"
	"io"
	"net"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// heldUnder lists the Manager's map fields that hold a key id. The check is
// by reflection, so a per-instance map added later is covered without
// anyone remembering to list it.
func heldUnder(m *Manager, id string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	v := reflect.ValueOf(m).Elem()
	for i := 0; i < v.NumField(); i++ {
		f := v.Field(i)
		if f.Kind() != reflect.Map || f.Type().Key().Kind() != reflect.String {
			continue
		}
		if f.MapIndex(reflect.ValueOf(id)).IsValid() {
			out = append(out, v.Type().Field(i).Name)
		}
	}
	return out
}

// Removing an instance leaves nothing of it: no worker or other per-instance
// memory, no container, no generation marker, no gateway listener, no
// sandbox endpoint. Its data directories stay (the server keeps them).
func TestRemovingAnAppLeavesNothingUnderItsID(t *testing.T) {
	sb := &fakeSandbox{dir: t.TempDir()}
	h := newHarness(t, func(c *Config) { c.Sandbox = sb })
	spec := sandboxSpec(h)
	h.m.SetDesiredFull([]proto.AppDesiredState{spec})
	h.rec.waitState(t, proto.AppRunning, "")
	if held := heldUnder(h.m, testID); !slices.Contains(held, "workers") {
		t.Fatalf("fixture: the running instance is held by %v", held)
	}
	if _, ok := h.m.readMarker(testID); !ok {
		t.Fatal("fixture: no generation marker for the running instance")
	}
	gateway := "127.0.0.1:" + strconv.Itoa(spec.GatewayPort)
	live, err := net.Dial("tcp", gateway)
	if err != nil {
		t.Fatalf("fixture: gateway endpoint not listening: %v", err)
	}
	defer live.Close()

	h.m.ApplyUpdate(nil, []string{testID})
	h.rec.waitState(t, proto.AppStopped, "")
	eventually(t, "the instance to be forgotten", func() bool { return len(heldUnder(h.m, testID)) == 0 })

	if h.driver.has(ContainerName(testID)) {
		t.Fatal("the container survived the removal")
	}
	if _, ok := h.m.readMarker(testID); ok {
		t.Fatal("the generation marker survived the removal")
	}
	if c, err := net.DialTimeout("tcp", gateway, time.Second); err == nil {
		_ = c.Close()
		t.Fatal("the gateway endpoint still listens")
	}
	// The connection the app held ends with the endpoint.
	_ = live.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := live.Read(make([]byte, 1)); err == nil {
		t.Fatal("a live gateway connection outlived its instance")
	}
	sb.mu.Lock()
	stopped := slices.Contains(sb.stopped, testID)
	sb.mu.Unlock()
	if !stopped {
		t.Fatal("the sandbox endpoint was not stopped")
	}
}

// A new instance goes pulling, then starting, then running, in that order.
func TestStatesFollowPullingStartingRunning(t *testing.T) {
	h := newHarness(t)
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppRunning, "")
	first := map[string]int{}
	for i, st := range h.rec.snapshot() {
		if _, ok := first[st.State]; !ok {
			first[st.State] = i
		}
	}
	pulling, okP := first[proto.AppPulling]
	starting, okS := first[proto.AppStarting]
	running := first[proto.AppRunning]
	if !okP || !okS || !(pulling < starting && starting < running) {
		t.Fatalf("state order = %v in %+v", first, h.rec.snapshot())
	}
	for _, st := range h.rec.snapshot() {
		if st.State == proto.AppFailed {
			t.Fatalf("a failure on the way up: %+v", st)
		}
	}
}

// The health probe is an HTTP GET of HealthPath: a port that accepts
// connections but answers the path with an error is not healthy.
func TestHealthPathAnswerDecides(t *testing.T) {
	h := newHarness(t)
	h.web.setStatus(500)
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppFailed, proto.ErrorAppUnhealthy)
	h.web.setStatus(200)
	h.rec.waitState(t, proto.AppRunning, "")
}

type logDriver struct {
	*fakeDriver
	names []string
}

func (d *logDriver) Logs(_ context.Context, name string, _ bool, _ int) (io.ReadCloser, error) {
	d.names = append(d.names, name)
	return io.NopCloser(strings.NewReader("app log line\n")), nil
}

func TestStreamLogsReadsTheAppContainer(t *testing.T) {
	driver := &logDriver{fakeDriver: newFakeDriver()}
	driver.containers[ContainerName(testID)] = &fakeContainer{labels: map[string]string{}, running: true}
	m := New(Config{Driver: func() runtime.Driver { return driver }})
	defer m.Close()
	var out bytes.Buffer
	if err := m.StreamLogs(t.Context(), testID, false, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "app log line\n" || !slices.Equal(driver.names, []string{ContainerName(testID)}) {
		t.Fatalf("logs %q from %v", out.String(), driver.names)
	}
	if err := m.StreamLogs(t.Context(), "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", false, &out); err == nil {
		t.Fatal("an instance UUID was read as an app")
	}
	noRuntime := New(Config{})
	defer noRuntime.Close()
	if err := noRuntime.StreamLogs(t.Context(), testID, false, &out); err == nil {
		t.Fatal("logs without a runtime")
	}
}

func TestCapabilitiesFollowTheSandbox(t *testing.T) {
	without := New(Config{})
	defer without.Close()
	if got := without.Capabilities(); !slices.Equal(got, []string{proto.CapApps}) {
		t.Fatalf("without a sandbox provider = %v", got)
	}
	unsupported := New(Config{Sandbox: &fakeSandbox{}, SandboxSupported: func() (bool, string) { return false, "runtime nerdctl has no Docker API" }})
	defer unsupported.Close()
	if got := unsupported.Capabilities(); !slices.Equal(got, []string{proto.CapApps}) {
		t.Fatalf("unsupported sandbox = %v", got)
	}
	with := New(Config{Sandbox: &fakeSandbox{}, SandboxSupported: func() (bool, string) { return true, "" }})
	defer with.Close()
	if got := with.Capabilities(); !slices.Equal(got, []string{proto.CapApps, proto.CapAppsSandbox}) {
		t.Fatalf("with a sandbox = %v", got)
	}
}

// ApplySync sweeps orphans and reclaims sandboxes only with orphan cleanup
// on: name and label ownership is not cluster-scoped.
func TestApplySyncCleansUpOnlyWhenAsked(t *testing.T) {
	sb := &fakeSandbox{}
	h := newHarness(t, func(c *Config) { c.Sandbox = sb })
	orphan := ContainerName("app-ffffffffffff")
	h.driver.containers[orphan] = &fakeContainer{running: true}

	h.m.ApplySync(t.Context(), nil, false)
	if !h.driver.has(orphan) {
		t.Fatal("an orphan was removed with orphan cleanup off")
	}
	sb.mu.Lock()
	reclaimed := sb.kept != nil
	sb.mu.Unlock()
	if reclaimed {
		t.Fatal("sandboxes were reclaimed with orphan cleanup off")
	}

	h.m.ApplySync(t.Context(), nil, true)
	if h.driver.has(orphan) {
		t.Fatal("the orphan app container survived orphan cleanup")
	}
	eventually(t, "the sandbox reclaim", func() bool {
		sb.mu.Lock()
		defer sb.mu.Unlock()
		return sb.kept != nil
	})
}
