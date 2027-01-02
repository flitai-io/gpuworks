package computecontainer

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestAPullReachesTheStoreOnce(t *testing.T) {
	const id = "cc-0123456789ab"
	l, writes := newLiveReports(), 0
	tell := func(st proto.ComputeContainerStatus) {
		st.ID = id
		report := reportOf(1, st)
		if store, _ := l.see(st, report); store {
			writes++
			l.applied(id, report)
		}
	}
	for _, line := range []string{"Pulling fs layer", "Waiting", "Verifying Checksum"} {
		tell(proto.ComputeContainerStatus{State: proto.ComputeContainerPulling, Message: "pulling ubuntu: " + line})
	}
	tell(proto.ComputeContainerStatus{State: proto.ComputeContainerPulling, Message: "pulling ubuntu", BytesDone: 3, BytesTotal: 12})
	if writes != 1 {
		t.Errorf("one pull is written %d times", writes)
	}
	if st, _ := l.get(id); st.BytesDone != 3 || st.Message != "pulling ubuntu" {
		t.Errorf("shown is %+v", st)
	}
	tell(proto.ComputeContainerStatus{State: proto.ComputeContainerFailed, Code: proto.ErrorComputeContainerImagePull, Message: "no such image"})
	if got := reportOf(1, proto.ComputeContainerStatus{State: proto.ComputeContainerFailed, Message: "no such image"}); writes != 2 || got.Message != "no such image" {
		t.Errorf("the failure: %d writes, %+v", writes, got)
	}
}

func TestAVolumeIsRecordedWhenItsSizeSaysSomethingNew(t *testing.T) {
	const mib, gib = int64(1) << 20, int64(1) << 30
	for _, c := range []struct {
		name     string
		from, to int64
		want     bool
	}{
		{"the first files", 0, 20 * mib, true},
		{"a few blocks", 0, 4096, false},
		{"emptied", 20 * mib, 0, true},
		{"unchanged", gib, gib, false},
		{"under a hundredth", 100 * gib, 100*gib + 500*mib, false},
		{"a hundredth", 100 * gib, 101 * gib, true},
	} {
		if got := grew(c.from, c.to); got != c.want {
			t.Errorf("%s: %d to %d recorded = %v", c.name, c.from, c.to, got)
		}
	}
}
