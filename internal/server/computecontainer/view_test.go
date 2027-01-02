package computecontainer

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestPullProgressIsShownWhileTheNodePulls(t *testing.T) {
	pulling := proto.ComputeContainerStatus{State: proto.ComputeContainerPulling, BytesDone: 3, BytesTotal: 12}
	got := pullOf(ccrow.ComputeContainer{State: proto.ComputeContainerPulling}, pulling)
	if got == nil || got.BytesDone != 3 || got.BytesTotal == nil || *got.BytesTotal != 12 {
		t.Fatalf("pulling: %+v", got)
	}
	got = pullOf(ccrow.ComputeContainer{State: proto.ComputeContainerPulling}, proto.ComputeContainerStatus{State: proto.ComputeContainerPulling})
	if got == nil || got.BytesDone != 0 || got.BytesTotal != nil {
		t.Fatalf("a runtime without byte counts: %+v", got)
	}
	// What the node said last stays while the container goes on, or is started again.
	if got := pullOf(ccrow.ComputeContainer{State: proto.ComputeContainerStarting}, pulling); got != nil {
		t.Fatalf("starting: %+v", got)
	}
	if got := pullOf(ccrow.ComputeContainer{State: proto.ComputeContainerPulling}, proto.ComputeContainerStatus{State: proto.ComputeContainerStopped}); got != nil {
		t.Fatalf("an older report: %+v", got)
	}
}
