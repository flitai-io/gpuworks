package apps_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// A real server and an in-process agent run the burn job of acceptance, an app the
// server ships, from the catalog to its end: the job-options list the node's idle cards, a
// run holds the card it was given (inference placement does not see it,
// a second run for it is refused), the run's container exits 0 and the run
// succeeds with its card placeable again; a non-zero exit fails with its
// code; a deleted run's container goes.
//
//	go test ./internal/integrationtest/apps/ -run TestJobRunFromImportToItsEnd -v
func TestJobRunFromImportToItsEnd(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("jobs-1", testenv.WithGPUs(2, testenv.GPUSpec{}))
	env.WaitNodeOnline(t, "jobs-1")
	env.WaitNodeGPUs(t, "jobs-1", 2)
	api := env.API(t)
	ctx := context.Background()
	env.Eventually(t, 10*time.Second, func() bool {
		return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapAppJobs)
	})

	// acceptance ships with the server: it is there without an import, and
	// cannot be replaced by one.
	resp, err := api.Get("/api/v1/app-catalog")
	if err != nil {
		t.Fatal(err)
	}
	catalog := decode[dto.List[dto.AppCatalogEntry]](t, resp, http.StatusOK)
	burn := slices.IndexFunc(catalog.Items, func(e dto.AppCatalogEntry) bool { return e.Name == "acceptance" })
	if burn < 0 || catalog.Items[burn].Source != "builtin" || catalog.Items[burn].Removable ||
		len(catalog.Items[burn].Jobs) != 2 || catalog.Items[burn].Jobs[0].Name != "burn" {
		t.Fatalf("catalog = %+v", catalog.Items)
	}
	compose, err := os.ReadFile("../../../apps/acceptance/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(dto.AppImportRequest{Compose: string(compose)})
	resp, err = api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	if refused := decode[struct {
		Code string `json:"code"`
	}](t, resp, http.StatusConflict); refused.Code != "APP_BUILTIN" {
		t.Fatalf("import over the builtin = %+v", refused)
	}
	storageBody, _ := json.Marshal(map[string]any{
		"name": "burn-data", "type": proto.StorageLocal, "path": t.TempDir(), "all_nodes": false,
		"targets": []map[string]any{{"node_uuid": node.UUID}}, "probe_node": node.UUID,
	})
	resp, err = api.PostJSON("/api/v1/storages", storageBody)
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

	options := func() dto.AppJobNodeOption {
		t.Helper()
		resp, err := api.Get("/api/v1/app-instances/" + inst.ID + "/job-options?job=burn")
		if err != nil {
			t.Fatal(err)
		}
		opts := decode[dto.AppJobOptions](t, resp, http.StatusOK)
		if len(opts.Nodes) != 1 || opts.Nodes[0].NodeUUID != node.UUID {
			t.Fatalf("options = %+v", opts)
		}
		return opts.Nodes[0]
	}
	if opt := options(); !opt.Eligible || len(opt.Cards) != 2 {
		t.Fatalf("node option = %+v", opt)
	}
	post := func(card int) *http.Response {
		t.Helper()
		raw, _ := json.Marshal(dto.AppJobRunCreateRequest{Job: "burn", Params: map[string]string{"DURATION": "10"}, NodeUUID: node.UUID, GPUIndexes: []int{card}})
		resp, err := api.PostJSON("/api/v1/app-instances/"+inst.ID+"/job-runs", raw)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	start := func(card int) dto.AppJobRun {
		t.Helper()
		return decode[dto.AppJobRun](t, post(card), http.StatusCreated)
	}
	get := func(id string) dto.AppJobRun {
		t.Helper()
		resp, err := api.Get("/api/v1/app-job-runs/" + id)
		if err != nil {
			t.Fatal(err)
		}
		return decode[dto.AppJobRun](t, resp, http.StatusOK)
	}
	run := start(0)
	container := proto.AppJobContainerPrefix + run.ID
	env.Eventually(t, 30*time.Second, func() bool { return get(run.ID).State == proto.AppJobRunning })
	if names, err := node.Driver.RunningContainers(ctx); err != nil || !slices.Contains(names, container) {
		t.Fatalf("running containers = %v %v, want %s", names, err, container)
	}
	if got := get(run.ID); got.StartedAt == nil || !slices.Equal(got.GPUIndexes, []int{0}) || got.Params["DURATION"] != "10" {
		t.Fatalf("running run = %+v", got)
	}
	// While it runs the card is the run's: inference placement sees it
	// wholly taken, the form no longer offers it, a second run is refused.
	nodeWithGPUs, err := env.Store().NodeWithGPUs(node.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if alloc := planning.GPUAllocations(env.Store(), nodeWithGPUs)[0]; !alloc.WholeGPUAllocated || alloc.JobRun != run.ID {
		t.Fatalf("card 0 in the ledger = %+v", alloc)
	}
	if opt := options(); len(opt.Cards) != 1 || opt.Cards[0].Index != 1 {
		t.Fatalf("options while running = %+v", opt)
	}
	if refused := decode[struct {
		Code string `json:"code"`
	}](t, post(0), http.StatusConflict); refused.Code != "APP_JOB_CARD_BUSY" {
		t.Fatalf("a second run on the card = %+v", refused)
	}

	node.Driver.Exit(container, 0)
	env.Eventually(t, 30*time.Second, func() bool { return get(run.ID).State == proto.AppJobSucceeded })
	done := get(run.ID)
	if done.ExitCode == nil || *done.ExitCode != 0 || done.Failure != nil || done.FinishedAt == nil || !done.Deletable {
		t.Fatalf("succeeded run = %+v", done)
	}
	if alloc := planning.GPUAllocations(env.Store(), nodeWithGPUs)[0]; alloc.WholeGPUAllocated || alloc.JobRun != "" {
		t.Fatalf("card 0 after the run = %+v", alloc)
	}
	if opt := options(); len(opt.Cards) != 2 {
		t.Fatalf("options after the run = %+v", opt)
	}

	// A run that exits 3 fails with the code.
	second := start(0)
	env.Eventually(t, 30*time.Second, func() bool { return get(second.ID).State == proto.AppJobRunning })
	node.Driver.Exit(proto.AppJobContainerPrefix+second.ID, 3)
	env.Eventually(t, 30*time.Second, func() bool { return get(second.ID).State == proto.AppJobFailed })
	if failed := get(second.ID); failed.Failure == nil || failed.Failure.Code != proto.ErrorAppJobExited || failed.Failure.Params["exit_code"] != "3" {
		t.Fatalf("failed run = %+v", failed)
	}

	// A deleted run's container goes with it.
	resp, err = api.Delete("/api/v1/app-job-runs/" + run.ID)
	if err != nil {
		t.Fatal(err)
	}
	decode[struct{}](t, resp, http.StatusNoContent)
	env.Eventually(t, 20*time.Second, func() bool {
		names, _ := node.Driver.ListContainers(ctx)
		return !slices.Contains(names, container)
	})
}
