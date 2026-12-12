package apps_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// A real server and an in-process agent: a run of the burn job canceled
// while its node is still pulling the image ends canceled within moments
// (the pull is abandoned, no container is ever created) and its card is
// free again, though the registry would have taken much longer.
//
//	go test ./internal/integrationtest/apps/ -run TestJobRunCanceledWhilePulling -v
func TestJobRunCanceledWhilePulling(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("jobs-1", testenv.WithGPUs(1, testenv.GPUSpec{}))
	env.WaitNodeOnline(t, "jobs-1")
	env.WaitNodeGPUs(t, "jobs-1", 1)
	api := env.API(t)
	ctx := context.Background()
	env.Eventually(t, 10*time.Second, func() bool {
		return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapAppJobs)
	})
	storageBody, _ := json.Marshal(map[string]any{
		"name": "burn-data", "type": proto.StorageLocal, "path": t.TempDir(), "all_nodes": false,
		"targets": []map[string]any{{"node_uuid": node.UUID}}, "probe_node": node.UUID,
	})
	resp, err := api.PostJSON("/api/v1/storages", storageBody)
	if err != nil {
		t.Fatal(err)
	}
	storage := decode[struct {
		ID uint `json:"id"`
	}](t, resp, http.StatusCreated)
	nodeRow, err := env.Store().NodeByUUID(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	env.Eventually(t, 20*time.Second, func() bool {
		state, err := env.Store().StorageNodeStateFor(storage.ID, nodeRow.ID)
		return err == nil && state.State == proto.StorageStateReady && state.Writable
	})
	instBody, _ := json.Marshal(dto.AppInstanceCreateRequest{App: "acceptance", NodeUUID: node.UUID, StorageID: storage.ID})
	resp, err = api.PostJSON("/api/v1/app-instances", instBody)
	if err != nil {
		t.Fatal(err)
	}
	inst := decode[dto.AppInstance](t, resp, http.StatusCreated)
	// The instance's own container is created (its image pulled) first.
	env.Eventually(t, 30*time.Second, func() bool {
		names, _ := node.Driver.ListContainers(ctx)
		return len(names) > 0
	})

	// From here the registry is slow: the image is not on the node, and a
	// pull holds until the test lets it go (or the agent abandons it).
	var arrived atomic.Bool
	release := make(chan struct{})
	defer close(release)
	pulling := make(chan string, 4)
	node.Driver.OnImageExists(func(string) (bool, error, bool) { return false, nil, !arrived.Load() })
	node.Driver.OnPullImage(func(image string, onLine func(string)) (error, bool) {
		pulling <- image
		onLine("a1b2c3d4e5f6: Downloading  1.049MB/10.74GB")
		<-release
		return nil, true
	})

	get := func(id string) dto.AppJobRun {
		t.Helper()
		resp, err := api.Get("/api/v1/app-job-runs/" + id)
		if err != nil {
			t.Fatal(err)
		}
		return decode[dto.AppJobRun](t, resp, http.StatusOK)
	}
	raw, _ := json.Marshal(dto.AppJobRunCreateRequest{Job: "burn", Params: map[string]string{"DURATION": "10"}, NodeUUID: node.UUID, GPUIndexes: []int{0}})
	resp, err = api.PostJSON("/api/v1/app-instances/"+inst.ID+"/job-runs", raw)
	if err != nil {
		t.Fatal(err)
	}
	run := decode[dto.AppJobRun](t, resp, http.StatusCreated)
	select {
	case <-pulling:
	case <-time.After(30 * time.Second):
		t.Fatal("the node never pulled the job's image")
	}
	env.Eventually(t, 20*time.Second, func() bool { return get(run.ID).State == proto.AppJobPulling })

	start := time.Now()
	resp, err = api.PostJSON("/api/v1/app-job-runs/"+run.ID+"/cancel", nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := decode[dto.AppJobRun](t, resp, http.StatusOK); got.State != proto.AppJobCanceling && got.State != proto.AppJobCanceled {
		t.Fatalf("cancel answered %+v", got)
	}
	env.Eventually(t, 10*time.Second, func() bool { return get(run.ID).State == proto.AppJobCanceled })
	if took := time.Since(start); took > 10*time.Second {
		t.Fatalf("canceled after %s", took)
	}
	ended := get(run.ID)
	if ended.FinishedAt == nil || ended.ExitCode != nil || ended.Failure != nil || ended.Cancelable || !ended.Deletable {
		t.Fatalf("canceled run = %+v", ended)
	}
	if names, _ := node.Driver.ListContainers(ctx); slices.Contains(names, proto.AppJobContainerPrefix+run.ID) {
		t.Fatalf("a run canceled during its pull has a container: %v", names)
	}
	nodeWithGPUs, err := env.Store().NodeWithGPUs(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if alloc := planning.GPUAllocations(env.Store(), nodeWithGPUs)[0]; alloc.WholeGPUAllocated || alloc.JobRun != "" {
		t.Fatalf("card 0 after the cancel = %+v", alloc)
	}
	arrived.Store(true)
}
