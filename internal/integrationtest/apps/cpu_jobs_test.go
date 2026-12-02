package apps_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// cpuJobApp has one job that needs no card.
const cpuJobApp = `name: cpujob
x-gpuworks:
  schema: 2
  title: {en: CPU job, zh: CPU 任务}
  description: {en: A job without GPUs, zh: 不用 GPU 的任务}
services:
  convert:
    image: example/cpujob:1
    profiles: [job]
    x-gpuworks:
      job:
        title: {en: Convert, zh: 转换}
        gpus: {min: 0}
`

// A node with no GPU at all (an agent that runs apps on a CPU-only host)
// takes a run of a job whose minimum is 0 cards: the options say the cards
// are optional and list the node eligible with none, the run starts with no
// card on its node, its container gets no device, and it succeeds.
//
//	go test ./internal/integrationtest/apps/ -run TestZeroGPUJobOnACPUOnlyNode -v
func TestZeroGPUJobOnACPUOnlyNode(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	node := env.AddNode("cpu-1")
	env.WaitNodeOnline(t, "cpu-1")
	var mu sync.Mutex
	specs := map[string]runtime.WorkloadSpec{}
	node.Driver.AfterRun(func(s runtime.WorkloadSpec) {
		mu.Lock()
		specs[s.Name] = s
		mu.Unlock()
	})
	api := env.API(t)
	ctx := context.Background()
	env.Eventually(t, 10*time.Second, func() bool {
		return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapAppJobs)
	})
	body, _ := json.Marshal(dto.AppImportRequest{Compose: cpuJobApp})
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	instBody, _ := json.Marshal(dto.AppInstanceCreateRequest{App: "cpujob", NodeUUID: node.UUID})
	resp, err = api.PostJSON("/api/v1/app-instances", instBody)
	if err != nil {
		t.Fatal(err)
	}
	inst := decode[dto.AppInstance](t, resp, http.StatusCreated)

	resp, err = api.Get("/api/v1/app-instances/" + inst.ID + "/job-options?job=convert")
	if err != nil {
		t.Fatal(err)
	}
	opts := decode[dto.AppJobOptions](t, resp, http.StatusOK)
	if opts.GPUsMin != 0 || !opts.GPUsOptional || len(opts.Nodes) != 1 || !opts.Nodes[0].Eligible || len(opts.Nodes[0].Cards) != 0 {
		t.Fatalf("options = %+v", opts)
	}
	raw, _ := json.Marshal(dto.AppJobRunCreateRequest{Job: "convert", NodeUUID: node.UUID, GPUIndexes: []int{}})
	resp, err = api.PostJSON("/api/v1/app-instances/"+inst.ID+"/job-runs", raw)
	if err != nil {
		t.Fatal(err)
	}
	run := decode[dto.AppJobRun](t, resp, http.StatusCreated)
	get := func() dto.AppJobRun {
		t.Helper()
		resp, err := api.Get("/api/v1/app-job-runs/" + run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return decode[dto.AppJobRun](t, resp, http.StatusOK)
	}
	container := proto.AppJobContainerPrefix + run.ID
	env.Eventually(t, 30*time.Second, func() bool { return get().State == proto.AppJobRunning })
	if names, err := node.Driver.RunningContainers(ctx); err != nil || !slices.Contains(names, container) {
		t.Fatalf("running containers = %v %v", names, err)
	}
	mu.Lock()
	spec, ok := specs[container]
	mu.Unlock()
	if !ok || len(spec.GPUIndexes) != 0 || spec.Grant.Vendor != "" || len(spec.Grant.Devices) != 0 || len(spec.Grant.ToolkitDevices) != 0 {
		t.Fatalf("the container of a run without cards = %+v (found %v)", spec, ok)
	}
	if got := get(); got.GPUCount != 0 || len(got.GPUIndexes) != 0 {
		t.Fatalf("running run = %+v", got)
	}
	node.Driver.Exit(container, 0)
	env.Eventually(t, 30*time.Second, func() bool { return get().State == proto.AppJobSucceeded })
}
