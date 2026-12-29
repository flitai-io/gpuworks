package computecontainers

import (
	"context"
	"errors"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func asking(spec proto.ComputeContainer, seq, maxBytes int64) proto.ComputeContainer {
	spec.Snapshot = &proto.ComputeContainerSnapshot{Seq: seq, Ref: proto.ComputeContainerSnapshotRef(ccID, seq), MaxBytes: maxBytes}
	return spec
}

func (h *harness) outcome(t *testing.T, seq int64) proto.ComputeContainerSnapshotStatus {
	t.Helper()
	st := h.rec.wait(t, "snapshot outcome", func(st proto.ComputeContainerStatus) bool {
		return st.Snapshot != nil && st.Snapshot.Seq == seq && st.Snapshot.State != proto.ComputeContainerSnapshotRunning
	})
	return *st.Snapshot
}

func TestASnapshotIsTakenOnceAndResentAfterARestart(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	spec = asking(spec, 1, 1<<20)
	h.apply(spec)
	got := h.outcome(t, 1)
	if got.State != proto.ComputeContainerSnapshotSucceeded || got.ImageID == "" || got.Ref != spec.Snapshot.Ref {
		t.Fatalf("outcome = %+v", got)
	}
	h.apply(spec)
	h.restart()
	h.sync(spec)
	if h.outcome(t, 1).State != proto.ComputeContainerSnapshotSucceeded || h.d.count("commit") != 1 {
		t.Fatalf("commits = %d", h.d.count("commit"))
	}
}

func TestSnapshotFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		code    string
		max     int64
		broken  func(*harness)
		removed bool
	}{
		"commit fails":     {code: proto.ErrorComputeContainerSnapshotFailed, broken: func(h *harness) { h.d.fail["commit"] = errors.New("disk full") }},
		"too large before": {code: proto.ErrorComputeContainerSnapshotTooLarge, max: 10, broken: func(h *harness) { h.d.containers[ccName].layerSize = 100 }},
		"too large after": {code: proto.ErrorComputeContainerSnapshotTooLarge, max: 10, removed: true, broken: func(h *harness) {
			h.d.imageSize[proto.ComputeContainerSnapshotRef(ccID, 1)] = 100
		}},
		"no size at all": {code: proto.ErrorComputeContainerSnapshotFailed, max: 10, removed: true, broken: func(h *harness) {
			h.d.noSize, h.d.fail["size"] = true, errors.New("unknown flag: --size")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			spec := h.run(t)
			h.d.with(func() { tc.broken(h) })
			h.apply(asking(spec, 1, tc.max))
			got := h.outcome(t, 1)
			if got.State != proto.ComputeContainerSnapshotFailed || got.Code != tc.code {
				t.Fatalf("outcome = %+v", got)
			}
			ref := proto.ComputeContainerSnapshotRef(ccID, 1)
			h.d.with(func() {
				if _, kept := h.d.images[ref]; kept || (len(h.d.removedImg) > 0) != tc.removed {
					t.Fatalf("kept %t, removed %v", kept, h.d.removedImg)
				}
			})
		})
	}
}

func TestASnapshotOfAFailedComputeContainerLeavesItFailed(t *testing.T) {
	h := newHarness(t)
	spec := h.run(t)
	h.d.with(func() { h.d.containers[ccName].running = false })
	h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerExited)
	starts := h.d.count("start")
	h.apply(asking(spec, 1, 0))
	st := h.rec.wait(t, "failed with the snapshot", func(st proto.ComputeContainerStatus) bool {
		return st.State == proto.ComputeContainerFailed && st.Snapshot != nil && st.Snapshot.State == proto.ComputeContainerSnapshotSucceeded
	})
	time.Sleep(20 * time.Millisecond)
	if st.Code != proto.ErrorComputeContainerExited || h.d.count("start") != starts {
		t.Fatalf("status %+v", st)
	}
}

func TestASnapshotWithoutAContainerFails(t *testing.T) {
	h := newHarness(t)
	spec := h.spec()
	spec.Desired = proto.ComputeContainerDesiredStopped
	h.apply(asking(spec, 3, 0))
	if got := h.outcome(t, 3); got.Code != proto.ErrorComputeContainerSnapshotFailed {
		t.Fatalf("outcome = %+v", got)
	}
}

// nerdctl's inspect has no size; the driver reports it apart.
type sizedDriver struct{ *fakeDriver }

func (d sizedDriver) ImageSize(_ context.Context, ref string) (int64, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.images[ref]; !ok {
		return 0, errors.New("no such image")
	}
	return 5000, nil
}

func TestASnapshotsSizeCountsTheImageWhereInspectHasNone(t *testing.T) {
	h := newHarness(t)
	h.d.noSize = true
	h.m.Close()
	h.cfg.Driver = driverOf(sizedDriver{h.d})
	h.restart()
	spec := h.run(t)
	h.apply(asking(spec, 1, 1<<20))
	if got := h.outcome(t, 1); got.State != proto.ComputeContainerSnapshotSucceeded || got.SizeBytes != 5000 {
		t.Fatalf("outcome = %+v", got)
	}
	h.apply(asking(spec, 2, 4000))
	if got := h.outcome(t, 2); got.Code != proto.ErrorComputeContainerSnapshotTooLarge {
		t.Fatalf("over the cap = %+v", got)
	}
}
