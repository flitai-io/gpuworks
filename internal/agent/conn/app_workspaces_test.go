package conn

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

const wsTestID = "ws-0123456789ab"

// fakeWorkspaceApps is fakeApps that runs workspaces too, recording what
// reaches them and whether the node's own state had been applied before.
type fakeWorkspaceApps struct {
	fakeApps
	handlers *inboundHandlers
	syncs    [][]string
	before   []int
	upds     [][]string
}

func (a *fakeWorkspaceApps) ApplyWorkspacesSync(_ context.Context, specs []proto.AppWorkspace) {
	a.handlers.mu.Lock()
	before := a.handlers.states
	a.handlers.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	for _, s := range specs {
		ids = append(ids, s.ID)
	}
	a.syncs = append(a.syncs, ids)
	a.before = append(a.before, before)
}

func (a *fakeWorkspaceApps) ApplyWorkspacesUpdate(specs []proto.AppWorkspace) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	for _, s := range specs {
		ids = append(ids, s.ID+":"+s.Desired)
	}
	a.upds = append(a.upds, ids)
}

// The workspace part of every desired state reaches the apps: a full one
// before the node's own state, an update only when it carries workspaces.
func TestDesiredStateReachesTheWorkspaces(t *testing.T) {
	handlers := &inboundHandlers{}
	apps := &fakeWorkspaceApps{handlers: handlers}
	c := (&Conn{handlers: handlers, log: slog.Default(), ctrl: &nopRWC{}}).WithApps(apps)
	envelope := func(typ string, d any) proto.Envelope {
		raw, _ := json.Marshal(d)
		return proto.Envelope{T: typ, D: raw}
	}
	c.handleInbound(envelope(proto.TStateSync, proto.DesiredState{AppWorkspaces: []proto.AppWorkspace{{ID: wsTestID}}}))
	c.handleInbound(envelope(proto.TStateSync, proto.DesiredState{}))
	c.handleInbound(envelope(proto.TStateUpdate, proto.StateUpdate{AppWorkspaces: []proto.AppWorkspace{{ID: wsTestID, Desired: proto.WorkspaceDesiredStopped}}}))
	c.handleInbound(envelope(proto.TStateUpdate, proto.StateUpdate{Apps: []proto.AppDesiredState{{ID: gatewayTestApp}}}))

	apps.mu.Lock()
	defer apps.mu.Unlock()
	if len(apps.syncs) != 2 || !slices.Equal(apps.syncs[0], []string{wsTestID}) || len(apps.syncs[1]) != 0 ||
		!slices.Equal(apps.before, []int{0, 1}) {
		t.Fatalf("workspace syncs = %v (engine before %v)", apps.syncs, apps.before)
	}
	if len(apps.upds) != 1 || !slices.Equal(apps.upds[0], []string{wsTestID + ":stopped"}) {
		t.Fatalf("workspace updates = %v", apps.upds)
	}
}

// A logtail of a workspace reads its container through the apps.
func TestLogtailOfAWorkspaceReadsTheApps(t *testing.T) {
	client, server := yamuxPair(t, proto.LaneData)
	apps := &fakeApps{}
	c := (&Conn{handlers: &streamTestHandlers{}, log: slog.Default()}).WithApps(apps)
	go func() {
		for {
			stream, err := client.AcceptStream()
			if err != nil {
				return
			}
			go c.handleStream(context.Background(), stream)
		}
	}()
	stream, err := server.OpenStream(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	hdr, _ := json.Marshal(proto.StreamHeader{Kind: proto.StreamLogtail, Ref: wsTestID})
	if _, err := stream.Write(append(hdr, '\n')); err != nil {
		t.Fatal(err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	body, _ := io.ReadAll(stream)
	if string(body) != "app-log:"+wsTestID {
		t.Fatalf("workspace logs = %q", body)
	}
}

// Workspaces are offered on the runtimes that start a stopped container
// again and publish ports: docker and nerdctl.
func TestValidatedAppCapsKeepWorkspacesOnDockerAndNerdctl(t *testing.T) {
	caps := []string{proto.CapApps, proto.CapAppWorkspaces, proto.CapAppWorkspaceSnapshots}
	for _, rt := range []string{"docker", "nerdctl"} {
		if got := validatedAppCaps(rt, caps); !slices.Equal(got, caps) {
			t.Fatalf("%s = %v", rt, got)
		}
	}
	if got := validatedAppCaps("udocker", caps); slices.Contains(got, proto.CapAppWorkspaces) {
		t.Fatalf("udocker = %v", got)
	}
}
