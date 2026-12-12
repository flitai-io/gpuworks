package apps

import (
	"context"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/imagepull"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// blockingPuller is a pull from a slow registry: it reports one progress
// line, then holds until its context ends (a cancel, as the runtime CLI
// killed by it does) or the test lets it finish.
type blockingPuller struct {
	mu      sync.Mutex
	started chan struct{}
	finish  chan struct{}
	ended   chan error
	done    bool // finish was closed: the image arrives
}

func newBlockingPuller() *blockingPuller {
	return &blockingPuller{started: make(chan struct{}), finish: make(chan struct{}), ended: make(chan error, 1)}
}

func (p *blockingPuller) Walk(ctx context.Context, _ runtime.Driver, cands []proto.ImagePullCandidate, _ imagepull.Options, h imagepull.Hooks) (imagepull.Result, error) {
	ref := cands[0].Ref
	if h.Attempt != nil {
		h.Attempt(ref)
	}
	if h.Line != nil {
		h.Line(ref, "Downloading", imagepull.Snapshot{Done: 1 << 20, Total: 10 << 30, Fraction: 0.0001}, true)
	}
	close(p.started)
	select {
	case <-ctx.Done():
		p.ended <- ctx.Err()
		return imagepull.Result{}, ctx.Err()
	case <-p.finish:
	}
	p.ended <- nil
	if h.Pulled != nil {
		if err := h.Pulled(ctx, ref); err != nil {
			return imagepull.Result{}, err
		}
	}
	return imagepull.Result{Ref: ref}, nil
}

// A run canceled while its image is still being pulled ends canceled at
// once: the pull is abandoned (its context ends), no container is ever
// created, and the run's cards are the agent's no longer. The cancel does
// not wait for the pull, nor for the run's cancel grace.
func TestJobRunCanceledWhileItsImageIsPulled(t *testing.T) {
	puller := newBlockingPuller()
	j := newJobHarness(t, func(c *Config) { c.Puller = puller })
	delete(j.driver.images, "example/burn:1")
	run := j.run()
	run.ImagePullCandidates = []proto.ImagePullCandidate{{Ref: "example/burn:1"}}
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	select {
	case <-puller.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the image pull never started")
	}
	j.jobs.wait(t, proto.AppJobPulling)
	progressed := func() bool {
		for _, st := range j.jobs.snapshot() {
			if st.State == proto.AppJobPulling && st.BytesTotal == 10<<30 {
				return true
			}
		}
		return false
	}
	for deadline := time.Now().Add(5 * time.Second); !progressed(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no pull progress: %+v", j.jobs.snapshot())
		}
	}
	if idents, _ := j.cards(); len(idents) != 2 {
		t.Fatalf("a pulling run holds %v, want its two cards", idents)
	}

	start := time.Now()
	run.Cancel = true
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{run}, nil)
	canceled := j.jobs.wait(t, proto.AppJobCanceled)
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("canceled after %s", took)
	}
	if canceled.ExitCode != nil || canceled.Code != "" {
		t.Fatalf("canceled = %+v", canceled)
	}
	select {
	case err := <-puller.ended:
		if err == nil {
			t.Fatal("the pull finished instead of being abandoned")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pull still runs after the cancel")
	}
	if j.driver.runCount() != 0 || len(j.sig.sent()) != 0 {
		t.Fatalf("a run canceled during its pull created %d containers, signals %v", j.driver.runCount(), j.sig.sent())
	}
	if idents, _ := j.cards(); len(idents) != 0 {
		t.Fatalf("a canceled run holds %v", idents)
	}
	for _, st := range j.jobs.snapshot() {
		if st.State == proto.AppJobRunning || st.State == proto.AppJobFailed {
			t.Fatalf("reported %+v", st)
		}
	}
}

// A cancel that arrives as the pull completes still starts nothing: the
// worker sees the cancel before it creates the container.
func TestJobRunCanceledAsItsPullCompletes(t *testing.T) {
	puller := newBlockingPuller()
	j := newJobHarness(t, func(c *Config) { c.Puller = puller })
	delete(j.driver.images, "example/burn:1")
	run := j.run()
	j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
	<-puller.started
	run.Cancel = true
	close(puller.finish)
	j.m.ApplyJobRunsUpdate([]proto.AppJobRun{run}, nil)
	j.jobs.wait(t, proto.AppJobCanceled)
	// The container may have been created in the instant between: then it
	// was stopped and the run still ended canceled; it never runs on.
	if j.driver.runCount() > 0 {
		if st, _ := j.driver.Status(context.Background(), JobContainerName(run.ID, 0, 0)); st.Running {
			t.Fatalf("the container runs after the cancel: %+v", st)
		}
	}
	if idents, _ := j.cards(); len(idents) != 0 {
		t.Fatalf("a canceled run holds %v", idents)
	}
}
