package apps_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	agentapps "gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/testenv"
)

func mustAtoi(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// specRecorder keeps the workload of each job container a node created.
type specRecorder struct {
	mu    sync.Mutex
	specs map[string]runtime.WorkloadSpec
}

func (r *specRecorder) record(s runtime.WorkloadSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs[s.Name] = s
}

func (r *specRecorder) get(name string) (runtime.WorkloadSpec, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.specs[name]
	return s, ok
}

// withoutData is a compose file with its data directory left out: no
// x-gpuworks.data, no volumes, no volume labels. Everything else is kept.
func withoutData(t *testing.T, raw []byte) []byte {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	drop := func(m *yaml.Node, keys ...string) {
		for i := 0; i+1 < len(m.Content); {
			if slices.Contains(keys, m.Content[i].Value) {
				m.Content = append(m.Content[:i], m.Content[i+2:]...)
				continue
			}
			i += 2
		}
	}
	child := func(m *yaml.Node, key string) *yaml.Node {
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == key {
				return m.Content[i+1]
			}
		}
		t.Fatalf("no %s", key)
		return nil
	}
	root := doc.Content[0]
	drop(child(root, "x-gpuworks"), "data")
	services := child(root, "services")
	for i := 1; i < len(services.Content); i += 2 {
		svc := services.Content[i]
		drop(svc, "volumes")
		drop(child(svc, "x-gpuworks"), "volume_labels")
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A real server and two in-process agents run the acceptance app's
// collective job over both nodes. The hermetic agents cannot offer a shared
// storage (an agent checks that a share is really mounted, which a test
// directory is not), so the run takes the app's no-data path: the same file
// with its data directory left out, run against an instance that keeps no
// data. Then: the run holds a card on each node, each
// node creates one container for its rank with the rank variables (rank 0's
// management address as MASTER_ADDR, a master port from the apps' range)
// (held while the run lasts) and 1 GiB of /dev/shm, the run is running once both are, and it succeeds
// when both exit 0. A second run whose rank 1 exits 1 has rank 0 canceled
// and fails naming rank 1; every card is free again afterwards.
//
//	go test ./internal/integrationtest/apps/ -run TestCollectiveTestRunsOverTwoNodes -v
func TestCollectiveTestRunsOverTwoNodes(t *testing.T) {
	env := testenv.New(t)
	env.UseAppPorts()
	nodes := []*testenv.Node{
		env.AddNode("ranks-0", testenv.WithGPUs(1, testenv.GPUSpec{}), testenv.WithManagementAddress("10.9.0.1")),
		env.AddNode("ranks-1", testenv.WithGPUs(1, testenv.GPUSpec{}), testenv.WithManagementAddress("10.9.0.2")),
	}
	recorders := make([]*specRecorder, len(nodes))
	for i, node := range nodes {
		env.WaitNodeOnline(t, node.Name)
		env.WaitNodeGPUs(t, node.Name, 1)
		recorders[i] = &specRecorder{specs: map[string]runtime.WorkloadSpec{}}
		node.Driver.AfterRunHook = recorders[i].record
		env.Eventually(t, 10*time.Second, func() bool {
			return slices.Contains(env.Hub().NodeCaps(node.UUID), proto.CapAppJobRanks)
		})
	}
	api := env.API(t)
	ctx := context.Background()

	compose, err := os.ReadFile("../../../apps/acceptance/compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	// The app ships with the server under its own name, which an import may
	// not replace; the copy without data is installed under another.
	compose = bytes.Replace(compose, []byte("name: acceptance\n"), []byte("name: acceptance-nodata\n"), 1)
	body, _ := json.Marshal(importRequest(t, string(withoutData(t, compose)), false))
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decode[dto.AppImportResult](t, resp, http.StatusCreated)
	instBody, _ := json.Marshal(dto.AppInstanceCreateRequest{App: "acceptance-nodata", NodeUUID: nodes[0].UUID})
	resp, err = api.PostJSON("/api/v1/app-instances", instBody)
	if err != nil {
		t.Fatal(err)
	}
	inst := decode[dto.AppInstance](t, resp, http.StatusCreated)

	resp, err = api.Get("/api/v1/app-instances/" + inst.ID + "/job-options?job=all-reduce")
	if err != nil {
		t.Fatal(err)
	}
	opts := decode[dto.AppJobOptions](t, resp, http.StatusOK)
	if opts.NodesMin != 1 || opts.NodesMax != 64 || len(opts.Nodes) != 2 || len(opts.NetworkGroups) != 1 || opts.NetworkGroups[0].Key != "management" {
		t.Fatalf("options = %+v", opts)
	}
	for _, n := range opts.Nodes {
		if !n.Eligible || n.MultiNodeReason != "" || !slices.Equal(n.NetworkGroups, []string{"management"}) || len(n.Cards) != 1 {
			t.Fatalf("node option = %+v", n)
		}
	}

	start := func() dto.AppJobRun {
		t.Helper()
		raw, _ := json.Marshal(dto.AppJobRunCreateRequest{Job: "all-reduce", Params: map[string]string{"MAX_BYTES": "1M"}, Ranks: []dto.AppJobRankPlacement{
			{NodeUUID: nodes[0].UUID, GPUIndexes: []int{0}}, {NodeUUID: nodes[1].UUID, GPUIndexes: []int{0}},
		}})
		resp, err := api.PostJSON("/api/v1/app-instances/"+inst.ID+"/job-runs", raw)
		if err != nil {
			t.Fatal(err)
		}
		return decode[dto.AppJobRun](t, resp, http.StatusCreated)
	}
	get := func(id string) dto.AppJobRun {
		t.Helper()
		resp, err := api.Get("/api/v1/app-job-runs/" + id)
		if err != nil {
			t.Fatal(err)
		}
		return decode[dto.AppJobRun](t, resp, http.StatusOK)
	}
	run := start()
	if len(run.Ranks) != 2 || run.Ranks[1].NodeUUID != nodes[1].UUID {
		t.Fatalf("created = %+v", run)
	}
	env.Eventually(t, 60*time.Second, func() bool { return get(run.ID).State == proto.AppJobRunning })
	var port string
	for rank, rec := range recorders {
		spec, ok := rec.get(agentapps.JobContainerName(run.ID, rank, 2))
		if !ok {
			t.Fatalf("node %d created no container for its rank", rank)
		}
		if rank == 0 {
			port = spec.Env["MASTER_PORT"]
		}
		p, _ := strconv.Atoi(spec.Env["MASTER_PORT"])
		want := map[string]string{"NNODES": "2", "NODE_RANK": strconv.Itoa(rank), "NODE_ADDR": "10.9.0." + strconv.Itoa(rank+1), "MASTER_ADDR": "10.9.0.1",
			"MASTER_PORT": port, "MAX_BYTES": "1M", "NCCL_SOCKET_IFNAME": "fake0", "NCCL_IB_DISABLE": "1", apps.EnvJobRunID: run.ID}
		for k, v := range want {
			if spec.Env[k] != v {
				t.Fatalf("rank %d env %s = %q, want %q (env %v)", rank, k, spec.Env[k], v, spec.Env)
			}
		}
		if p <= 0 || !spec.HostNetwork || spec.ShmBytes != 1<<30 ||
			!slices.Equal(spec.Cmd, []string{"acceptance-app", "all-reduce", "--data", "/data"}) ||
			len(spec.Mounts) != 1 || spec.Mounts[0].Target != proto.AppJobResultDir {
			t.Fatalf("rank %d workload = %+v", rank, spec)
		}
	}
	for rank, node := range nodes {
		node.Driver.Exit(agentapps.JobContainerName(run.ID, rank, 2), 0)
	}
	row0, err := env.Store().NodeByUUID(nodes[0].UUID)
	if err != nil {
		t.Fatal(err)
	}
	if held, _ := env.Store().AppJobMasterPorts(row0.ID); !held[mustAtoi(t, port)] {
		t.Fatalf("master port %s is not held on rank 0's node: %v", port, held)
	}
	env.Eventually(t, 60*time.Second, func() bool { return get(run.ID).State == proto.AppJobSucceeded })
	if held, _ := env.Store().AppJobMasterPorts(row0.ID); len(held) != 0 {
		t.Fatalf("master ports held after the run: %v", held)
	}
	if done := get(run.ID); done.Failure != nil || done.Ranks[0].State != proto.AppJobSucceeded || done.Ranks[1].State != proto.AppJobSucceeded {
		t.Fatalf("succeeded = %+v", done)
	}

	// Rank 1 exits 1: rank 0 is stopped, the run fails naming rank 1.
	second := start()
	env.Eventually(t, 60*time.Second, func() bool { return get(second.ID).State == proto.AppJobRunning })
	nodes[1].Driver.Exit(agentapps.JobContainerName(second.ID, 1, 2), 1)
	env.Eventually(t, 60*time.Second, func() bool { return get(second.ID).State == proto.AppJobFailed })
	failed := get(second.ID)
	if failed.Failure == nil || failed.Failure.Code != proto.ErrorAppJobExited || failed.Failure.Params["rank"] != "1" ||
		failed.Failure.Params["exit_code"] != "1" || failed.Ranks[0].State != proto.AppJobCanceled {
		t.Fatalf("failed = %+v %+v", failed, failed.Failure)
	}
	if names, _ := nodes[0].Driver.RunningContainers(ctx); slices.Contains(names, agentapps.JobContainerName(second.ID, 0, 2)) {
		t.Fatal("rank 0's container still runs after rank 1 failed")
	}
	resp, err = api.Get("/api/v1/app-instances/" + inst.ID + "/job-options?job=all-reduce")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range decode[dto.AppJobOptions](t, resp, http.StatusOK).Nodes {
		if len(n.Cards) != 1 {
			t.Fatalf("a card is still held after the runs: %+v", n)
		}
	}
}
