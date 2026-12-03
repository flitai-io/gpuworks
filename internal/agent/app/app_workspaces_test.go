package app

import (
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// A workspace's state changes go out at once as status.app_workspace; its
// pull progress is gated like an instance's.
func TestWorkspaceStatusReporterGatesPullProgressOnly(t *testing.T) {
	var mu sync.Mutex
	var sent []proto.AppWorkspaceStatus
	emit := func(typ string, d any) {
		if typ != proto.TStatusAppWorkspace {
			t.Errorf("type = %s", typ)
		}
		mu.Lock()
		sent = append(sent, d.(proto.AppWorkspaceStatus))
		mu.Unlock()
	}
	gate := newProgressGate()
	gate.interval = time.Hour
	report := appWorkspaceStatusReporter(gate, emit)
	report(proto.AppWorkspaceStatus{ID: "ws-0123456789ab", State: proto.WorkspacePulling, Progress: 0.1})
	for _, p := range []float64{0.2, 0.3, 0.4} {
		report(proto.AppWorkspaceStatus{ID: "ws-0123456789ab", State: proto.WorkspacePulling, Progress: p})
	}
	report(proto.AppWorkspaceStatus{ID: "ws-0123456789ab", State: proto.WorkspaceRunning})
	report(proto.AppWorkspaceStatus{ID: "ws-0123456789ab", State: proto.WorkspaceStopped})
	mu.Lock()
	defer mu.Unlock()
	pulls := 0
	for _, st := range sent {
		if st.State == proto.WorkspacePulling {
			pulls++
		}
	}
	n := len(sent)
	if pulls >= 4 || n < 2 || sent[n-2].State != proto.WorkspaceRunning || sent[n-1].State != proto.WorkspaceStopped {
		t.Fatalf("sent = %+v", sent)
	}
}
