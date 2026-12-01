package apps

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// What a node reports is surfaced with its code, and the pull progress
// while pulling.
func TestReportsAreSurfacedWithTheirCode(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps)
	r.installWeb(t)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "web"})
	report := func(state, code string) dto.AppInstanceDetail {
		t.Helper()
		err := r.st.ApplyAppStatuses([]approw.StatusReport{{NodeID: r.a.ID, Status: proto.AppStatus{ID: inst.ID, State: state, Generation: 1, Code: code, Message: "detail"}}})
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.svc.Get(t.Context(), inst.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	r.nodes.mu.Lock()
	r.nodes.progress[inst.ID] = 0.25
	r.nodes.mu.Unlock()
	if got := report(proto.AppPulling, ""); got.State != proto.AppPulling || got.Progress != 0.25 {
		t.Fatalf("pulling = %+v", got.AppInstance)
	}
	for _, code := range []string{proto.ErrorAppImagePull, proto.ErrorAppMount, proto.ErrorAppPortInUse, proto.ErrorAppStart, proto.ErrorAppUnhealthy, proto.ErrorAppRuntimeUnsupported} {
		if got := report(proto.AppFailed, code); got.State != proto.AppFailed || got.Code != code || got.Message != "detail" || got.Progress != 0 {
			t.Fatalf("failed %s = %+v", code, got.AppInstance)
		}
	}
	if got := report(proto.AppRunning, ""); got.State != proto.AppRunning || got.Code != "" {
		t.Fatalf("running = %+v", got.AppInstance)
	}
}
