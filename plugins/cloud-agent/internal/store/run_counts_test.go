package store

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

func TestRunCountsIncludeQueuedWithoutRuntimeLease(t *testing.T) {
	s, _ := runTestStore(t)
	ctx := context.Background()
	if counts, err := s.RunCounts(ctx); err != nil || counts != (RunCounts{}) {
		t.Fatal("empty counts", counts, err)
	}
	submitTestRun(t, s, "queued", "a", "key-a", "a")
	submitTestRun(t, s, "running", "b", "key-b", "b")
	if _, err := s.ClaimRun(ctx, "running"); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateWorkspace(ctx, Workspace{ID: "c", UserID: "owner", DeploymentID: "d"}); err != nil {
		t.Fatal(err)
	}
	submitTestRun(t, s, "failed", "c", "key-c", "c")
	if _, err := s.FinishRun(ctx, "failed", "failed", "preparation failed", ""); err != nil {
		t.Fatal(err)
	}
	counts, err := s.RunCounts(ctx)
	if err != nil || counts != (RunCounts{Queued: 1, Running: 1, Failed: 1}) {
		t.Fatal("typed counts", counts, err)
	}
	wire, err := json.Marshal(counts)
	if err != nil || string(wire) != `{"queued":1,"running":1,"unknown":0,"completed":0,"failed":1}` {
		t.Fatal("counts wire contract", string(wire), err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 8 {
				c, err := s.RunCounts(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				if c.Queued+c.Running+c.Unknown+c.Completed+c.Failed != 3 {
					t.Error("counts crossed inconsistent snapshots")
				}
			}
		}()
	}
	if _, err = s.FinishRun(ctx, "running", "completed", "", ""); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}
