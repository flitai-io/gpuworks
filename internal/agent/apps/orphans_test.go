package apps

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

const orphanID = "app-ffffffffffff"

// Only app containers of instances this agent does not hold go; inference
// instance containers ("gpuworks-") and everything else stay.
func TestCleanupOrphansRemovesOnlyUnheldAppContainers(t *testing.T) {
	sb := &fakeSandbox{}
	h := newHarness(t, func(c *Config) { c.Sandbox = sb })
	h.m.SetDesiredFull([]proto.AppDesiredState{h.spec()})
	h.rec.waitState(t, proto.AppRunning, "")
	h.driver.set(func(d *fakeDriver) {
		d.containers[ContainerName(orphanID)] = &fakeContainer{running: true}
		d.containers["gpuworks-0123456789ab"] = &fakeContainer{running: true}
		d.containers["somebody-else"] = &fakeContainer{running: true}
		d.containers["gwapp-not-an-id"] = &fakeContainer{}
	})
	if err := h.m.CleanupOrphans(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{ContainerName(testID), "gpuworks-0123456789ab", "somebody-else"} {
		if !h.driver.has(kept) {
			t.Errorf("%s was removed", kept)
		}
	}
	for _, gone := range []string{ContainerName(orphanID), "gwapp-not-an-id"} {
		if h.driver.has(gone) {
			t.Errorf("orphan %s survived", gone)
		}
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if !slices.Equal(sb.stopped, []string{orphanID}) {
		t.Fatalf("sandbox stopped for %v", sb.stopped)
	}
}

func TestCleanupOrphansReportsListAndRemoveFailures(t *testing.T) {
	h := newHarness(t)
	h.driver.listErr = errors.New("Cannot connect to the Docker daemon")
	if err := h.m.CleanupOrphans(context.Background()); err == nil || !strings.Contains(err.Error(), "Docker daemon") {
		t.Fatalf("list failure = %v", err)
	}
	h.driver.set(func(d *fakeDriver) {
		d.listErr = nil
		d.containers[ContainerName(orphanID)] = &fakeContainer{running: true}
		d.stopErr = errors.New("stop timed out")
		d.removeErr = 1
	})
	err := h.m.CleanupOrphans(context.Background())
	if err == nil || !strings.Contains(err.Error(), ContainerName(orphanID)) {
		t.Fatalf("remove failure = %v", err)
	}
	// The stop failure alone does not keep a forced removal from working.
	if err := h.m.CleanupOrphans(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.driver.has(ContainerName(orphanID)) {
		t.Fatal("orphan survived")
	}
}

// A partial listing (names the runtime reports without a container behind
// them any more) is harmless: removing a missing container succeeds.
func TestCleanupOrphansToleratesStaleNames(t *testing.T) {
	h := newHarness(t)
	h.driver.extraList = []string{ContainerName(orphanID)}
	if err := h.m.CleanupOrphans(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// An empty listing removes nothing and is not an error.
func TestCleanupOrphansEmptyRuntime(t *testing.T) {
	h := newHarness(t)
	if err := h.m.CleanupOrphans(context.Background()); err != nil {
		t.Fatal(err)
	}
}
