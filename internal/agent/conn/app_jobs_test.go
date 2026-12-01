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

const jobTestRun = "jobrun-0123456789ab"

// fakeJobApps is fakeApps that runs job runs too, recording what reaches
// them and whether the node's own state had been applied before.
type fakeJobApps struct {
	fakeApps
	handlers *inboundHandlers
	jobSyncs []jobSync
	jobUpds  [][]string
}

type jobSync struct {
	ids          []string
	cleanup      bool
	engineBefore int // the node's syncs applied before this one
}

func (a *fakeJobApps) ApplyJobRunsSync(_ context.Context, runs []proto.AppJobRun, orphanCleanup bool) {
	a.handlers.mu.Lock()
	before := a.handlers.states
	a.handlers.mu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	s := jobSync{cleanup: orphanCleanup, engineBefore: before}
	for _, r := range runs {
		s.ids = append(s.ids, r.ID)
	}
	a.jobSyncs = append(a.jobSyncs, s)
}

func (a *fakeJobApps) ApplyJobRunsUpdate(runs []proto.AppJobRun, removed []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	for _, id := range removed {
		ids = append(ids, "-"+id)
	}
	a.jobUpds = append(a.jobUpds, ids)
}

// The job run part of every desired state reaches the apps: a full one
// before the node's own state (so the runs' cards are the agent's when the
// engine's instances are), an update only when it carries runs.
func TestDesiredStateReachesTheJobRuns(t *testing.T) {
	handlers := &inboundHandlers{}
	apps := &fakeJobApps{handlers: handlers}
	c := (&Conn{handlers: handlers, log: slog.Default(), ctrl: &nopRWC{}}).WithApps(apps)
	envelope := func(typ string, d any) proto.Envelope {
		raw, _ := json.Marshal(d)
		return proto.Envelope{T: typ, D: raw}
	}
	c.handleInbound(envelope(proto.TStateSync, proto.DesiredState{AppJobRuns: []proto.AppJobRun{{ID: jobTestRun}}, OrphanCleanup: true}))
	c.handleInbound(envelope(proto.TStateSync, proto.DesiredState{}))
	c.handleInbound(envelope(proto.TStateUpdate, proto.StateUpdate{AppJobRuns: []proto.AppJobRun{{ID: jobTestRun, Cancel: true}}, RemovedAppJobRuns: []string{"jobrun-ba9876543210"}}))
	c.handleInbound(envelope(proto.TStateUpdate, proto.StateUpdate{Apps: []proto.AppDesiredState{{ID: gatewayTestApp}}}))

	apps.mu.Lock()
	defer apps.mu.Unlock()
	if len(apps.jobSyncs) != 2 || !slices.Equal(apps.jobSyncs[0].ids, []string{jobTestRun}) || !apps.jobSyncs[0].cleanup ||
		apps.jobSyncs[0].engineBefore != 0 || apps.jobSyncs[1].engineBefore != 1 || len(apps.jobSyncs[1].ids) != 0 {
		t.Fatalf("job syncs = %+v", apps.jobSyncs)
	}
	if len(apps.jobUpds) != 1 || !slices.Equal(apps.jobUpds[0], []string{jobTestRun, "-jobrun-ba9876543210"}) {
		t.Fatalf("job updates = %v (an update without runs must not reach them)", apps.jobUpds)
	}
	if len(apps.syncs) != 2 || len(apps.updates) != 1 {
		t.Fatalf("app syncs %v, updates %v", apps.syncs, apps.updates)
	}
}

// A logtail of a job run reads the run's container through the apps.
func TestLogtailOfAJobRunReadsTheApps(t *testing.T) {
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
	hdr, _ := json.Marshal(proto.StreamHeader{Kind: proto.StreamLogtail, Ref: jobTestRun})
	if _, err := stream.Write(append(hdr, '\n')); err != nil {
		t.Fatal(err)
	}
	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	body, _ := io.ReadAll(stream)
	if string(body) != "app-log:"+jobTestRun {
		t.Fatalf("job run logs = %q", body)
	}
}

// Job runs are offered wherever app instances are: a runtime that creates
// containers.
func TestValidatedAppCapsKeepJobRuns(t *testing.T) {
	caps := []string{proto.CapApps, proto.CapAppJobs, proto.CapAppJobRanks, proto.CapAppJobLogsAnswer}
	if got := validatedAppCaps("nerdctl", caps); !slices.Equal(got, caps) {
		t.Fatalf("nerdctl = %v", got)
	}
	if got := validatedAppCaps(proto.RuntimeDriverHost, caps); got != nil {
		t.Fatalf("host runtime = %v", got)
	}
}
