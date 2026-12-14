package apps

import (
	"reflect"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// collectiveRig is a rig with the collective app (a job over 1-4 nodes, one
// card per rank at least) installed, a shared storage ready on both nodes,
// both nodes running ranks with cards 0-1, and a data-only instance.
func collectiveRig(t *testing.T) (*rig, dto.AppInstance) {
	t.Helper()
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs, proto.CapAppJobRanks)
	r.connect(t, r.b, proto.CapApps, proto.CapAppJobs, proto.CapAppJobRanks)
	r.install(t, "collective", false)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.ready[r.b.ID] = r.ready[r.a.ID]
	if err := r.st.ApplyStorageStatus(r.b.ID, proto.StorageStatusReport{Storages: r.ready[r.b.ID]}); err != nil {
		t.Fatal(err)
	}
	r.cards(t, r.a, 0, 1)
	r.cards(t, r.b, 0, 1)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "collective", StorageID: storage, NodeUUID: r.a.UUID})
	return r, inst
}

func twoRanks(r *rig, cardsA, cardsB []int) dto.AppJobRunCreateRequest {
	return dto.AppJobRunCreateRequest{Job: "allreduce", Ranks: []dto.AppJobRankPlacement{
		{NodeUUID: r.a.UUID, GPUIndexes: cardsA}, {NodeUUID: r.b.UUID, GPUIndexes: cardsB},
	}}
}

// report is one status of run from node, as an agent words it: a failed
// exit carries APP_JOB_EXITED.
func (r *rig) report(t *testing.T, node *store.Node, id, state string, exit *int) {
	t.Helper()
	st := proto.AppJobRunStatus{ID: id, State: state, ExitCode: exit}
	if state == proto.AppJobFailed && exit != nil {
		st.Code, st.Message = proto.ErrorAppJobExited, "the job exited with code "+strconv.Itoa(*exit)
	}
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: node.ID, Status: st}}); err != nil {
		t.Fatal(err)
	}
}

// body is what node is told about run.
func (r *rig) body(t *testing.T, node *store.Node, id string) proto.AppJobRun {
	t.Helper()
	runs, err := r.svc.NodeJobRuns(node.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if run.ID == id {
			return run
		}
	}
	t.Fatalf("node %s holds no body of %s: %+v", node.Name, id, runs)
	return proto.AppJobRun{}
}

func exit(code int) *int { return &code }

// A run over two nodes: both ranks' cards claimed, a master port held on
// rank 0's node, each node told its own rank with the rank variables and
// the network's selection; the ranks wait for each other until both have
// their image; the run is running once both run, succeeds once both exit 0,
// and then lets every card and the port go.
func TestARunOverTwoNodesSucceedsWhenEveryRankDoes(t *testing.T) {
	r, inst := collectiveRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0, 1}, []int{1, 0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.NodeUUID != r.a.UUID || run.GPUCount != 2 || len(run.Ranks) != 2 ||
		run.Ranks[1].NodeUUID != r.b.UUID || !reflect.DeepEqual(run.Ranks[1].GPUIndexes, []int{0, 1}) || run.Ranks[1].State != proto.AppJobPending {
		t.Fatalf("created = %+v", run)
	}
	for _, node := range []*store.Node{r.a, r.b} {
		if held, _ := r.st.JobRunCardsForNode(node.ID); len(held) != 2 {
			t.Fatalf("node %s holds %v", node.Name, held)
		}
	}
	ports, _ := r.st.AppJobMasterPorts(r.a.ID)
	if len(ports) != 1 {
		t.Fatalf("master ports = %v", ports)
	}
	var port int
	for p := range ports {
		port = p
	}
	if port < DefaultPorts.Start || port > DefaultPorts.End {
		t.Fatalf("master port %d outside the apps' range", port)
	}
	a, b := r.body(t, r.a, run.ID), r.body(t, r.b, run.ID)
	addrA, addrB := "10.0.0."+strconv.Itoa(int(r.a.ID)), "10.0.0."+strconv.Itoa(int(r.b.ID))
	wantEnv := func(rank int, addr string) map[string]string {
		return map[string]string{
			"NNODES": "2", "NODE_RANK": strconv.Itoa(rank), "NODE_ADDR": addr, "MASTER_ADDR": addrA, "MASTER_PORT": strconv.Itoa(port),
			"SIZE": "8", "NCCL_SOCKET_IFNAME": "eth1", "GLOO_SOCKET_IFNAME": "eth1", "NCCL_IB_DISABLE": "1", EnvJobRunID: run.ID,
			EnvJobGPUIndexes: "0,1", EnvJobNodeName: map[int]string{0: r.a.DisplayName(), 1: r.b.DisplayName()}[rank], EnvJobCancelGrace: "30",
		}
	}
	if a.Rank != 0 || a.Ranks != 2 || !a.WaitForRanks || !a.HostNetwork || a.ShmBytes != 1<<30 ||
		!reflect.DeepEqual(a.Env, wantEnv(0, addrA)) || !reflect.DeepEqual(a.GPUIndexes, []int{0, 1}) ||
		!reflect.DeepEqual(a.Command, []string{"collective", "--nodes", "2", "--rank", "0", "--size", "8"}) {
		t.Fatalf("rank 0 body = %+v", a)
	}
	if b.Rank != 1 || b.Ranks != 2 || !b.WaitForRanks || !reflect.DeepEqual(b.Env, wantEnv(1, addrB)) ||
		!reflect.DeepEqual(b.GPUIndexes, []int{0, 1}) || b.Command[4] != "1" {
		t.Fatalf("rank 1 body = %+v", b)
	}
	// Rank 0 has its image first: still waiting for rank 1.
	r.report(t, r.a, run.ID, proto.AppJobReady, nil)
	if got := r.body(t, r.a, run.ID); !got.WaitForRanks {
		t.Fatalf("released before rank 1 was ready: %+v", got)
	}
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobPulling || got.Ranks[0].State != proto.AppJobReady {
		t.Fatalf("one rank ready = %+v", got)
	}
	r.report(t, r.b, run.ID, proto.AppJobReady, nil)
	// The bus may hand the ranks change over as the status change that
	// followed it (it coalesces a backlog by key): either sends the bodies.
	before := len(r.nodes.pushed(r.a.UUID))
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunStatus, map[string]bool{})
	if pushed := r.nodes.pushed(r.a.UUID); len(pushed) != before+1 || pushed[len(pushed)-1].AppJobRuns[0].WaitForRanks {
		t.Fatalf("a status change after both ranks were ready sent %+v", pushed[before:])
	}
	for _, node := range []*store.Node{r.a, r.b} {
		if got := r.body(t, node, run.ID); got.WaitForRanks || got.Done || got.Cancel {
			t.Fatalf("node %s after both ready = %+v", node.Name, got)
		}
	}
	r.report(t, r.a, run.ID, proto.AppJobRunning, nil)
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobPulling || got.StartedAt != nil {
		t.Fatalf("one rank running = %+v", got)
	}
	r.report(t, r.b, run.ID, proto.AppJobRunning, nil)
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobRunning || got.StartedAt == nil {
		t.Fatalf("both running = %+v", got)
	}
	r.report(t, r.b, run.ID, proto.AppJobSucceeded, exit(0))
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobRunning || got.Ranks[1].State != proto.AppJobSucceeded {
		t.Fatalf("one rank done = %+v", got)
	}
	if held, _ := r.st.JobRunCardsForNode(r.b.ID); len(held) != 2 {
		t.Fatalf("rank 1's cards went before the run ended: %v", held)
	}
	r.report(t, r.a, run.ID, proto.AppJobSucceeded, exit(0))
	got, _ := r.svc.JobRun(t.Context(), run.ID)
	if got.State != proto.AppJobSucceeded || got.Failure != nil || got.ExitCode == nil || *got.ExitCode != 0 || got.FinishedAt == nil || !got.Deletable {
		t.Fatalf("ended = %+v", got)
	}
	for _, node := range []*store.Node{r.a, r.b} {
		if held, _ := r.st.JobRunCardsForNode(node.ID); len(held) != 0 {
			t.Fatalf("node %s still holds %v", node.Name, held)
		}
	}
	if ports, _ := r.st.AppJobMasterPorts(r.a.ID); len(ports) != 0 {
		t.Fatalf("the master port is still held: %v", ports)
	}
	// Logs per rank.
	if uuid, err := r.svc.JobRunNodeUUID(t.Context(), run.ID, 1); err != nil || uuid != r.b.UUID {
		t.Fatalf("rank 1's node = %q %v", uuid, err)
	}
	if _, err := r.svc.JobRunNodeUUID(t.Context(), run.ID, 2); productCode(err) != messages.ErrorAppJobRankNotFound {
		t.Fatalf("rank 2: %v", err)
	}
	// Delete: both nodes remove the container, told by the leader's loop.
	if err := r.svc.DeleteJobRun(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.sendRemovals(); err != nil {
		t.Fatal(err)
	}
	for _, node := range []*store.Node{r.a, r.b} {
		pushed := r.nodes.pushed(node.UUID)
		if len(pushed) == 0 || !reflect.DeepEqual(pushed[len(pushed)-1].RemovedAppJobRuns, []string{run.ID}) {
			t.Fatalf("node %s pushes = %+v", node.Name, pushed)
		}
	}
}

// Rank 1 exits 1: rank 0 is told to stop (its body cancels), the run is
// canceling until rank 0 has ended, then failed with rank 1's code, exit
// code and rank; the cards go only then.
func TestOneRankFailingCancelsTheOthersAndFailsTheRun(t *testing.T) {
	r, inst := collectiveRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0}, []int{0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []*store.Node{r.a, r.b} {
		r.report(t, node, run.ID, proto.AppJobRunning, nil)
	}
	r.report(t, r.b, run.ID, proto.AppJobFailed, exit(1))
	got, _ := r.svc.JobRun(t.Context(), run.ID)
	if got.State != proto.AppJobCanceling || got.Cancelable || got.Failure != nil {
		t.Fatalf("after rank 1 failed = %+v", got)
	}
	if a := r.body(t, r.a, run.ID); !a.Cancel || a.Done {
		t.Fatalf("rank 0 body = %+v", a)
	}
	if b := r.body(t, r.b, run.ID); !b.Done {
		t.Fatalf("rank 1 body = %+v", b)
	}
	// The change sends every rank its body again.
	failed := map[string]bool{}
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunRanks, failed)
	if pushed := r.nodes.pushed(r.a.UUID); len(pushed) == 0 || len(pushed[len(pushed)-1].AppJobRuns) != 1 || !pushed[len(pushed)-1].AppJobRuns[0].Cancel {
		t.Fatalf("rank 0 was not told to stop: %+v", pushed)
	}
	if held, _ := r.st.JobRunCardsForNode(r.a.ID); len(held) != 1 {
		t.Fatalf("cards went while rank 0 still ran: %v", held)
	}
	r.report(t, r.a, run.ID, proto.AppJobCanceled, exit(143))
	got, _ = r.svc.JobRun(t.Context(), run.ID)
	if got.State != proto.AppJobFailed || got.Failure == nil || got.Failure.Code != proto.ErrorAppJobExited ||
		got.Failure.Params["rank"] != "1" || got.Failure.Params["exit_code"] != "1" || *got.ExitCode != 1 {
		t.Fatalf("ended = %+v failure %+v", got, got.Failure)
	}
	if got.Ranks[0].State != proto.AppJobCanceled || got.Ranks[0].Failure != nil || got.Ranks[1].Failure == nil || got.Ranks[1].Failure.Code != proto.ErrorAppJobExited {
		t.Fatalf("ranks = %+v", got.Ranks)
	}
	for _, node := range []*store.Node{r.a, r.b} {
		if held, _ := r.st.JobRunCardsForNode(node.ID); len(held) != 0 {
			t.Fatalf("node %s still holds %v", node.Name, held)
		}
	}
}

// Cancel cancels every rank; a rank whose node never took it up and is
// offline now ends at once, so the run does not wait for it.
func TestCancelStopsEveryRank(t *testing.T) {
	r, inst := collectiveRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0}, []int{0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{1}, []int{1}), 0)
	if err != nil {
		t.Fatal(err)
	}
	r.report(t, r.a, run.ID, proto.AppJobRunning, nil)
	r.nodes.mu.Lock()
	r.nodes.online[r.b.UUID] = false
	r.nodes.mu.Unlock()
	got, err := r.svc.CancelJobRun(t.Context(), run.ID)
	if err != nil || got.State != proto.AppJobCanceling || got.Ranks[1].State != proto.AppJobCanceled {
		t.Fatalf("cancel = %+v %v", got, err)
	}
	if a := r.body(t, r.a, run.ID); !a.Cancel {
		t.Fatalf("rank 0 body = %+v", a)
	}
	r.report(t, r.a, run.ID, proto.AppJobCanceled, exit(143))
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobCanceled || got.Failure != nil {
		t.Fatalf("ended = %+v", got)
	}
	// A run neither node took up is canceled at once.
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if got, err := r.svc.CancelJobRun(t.Context(), second.ID); err != nil || got.State != proto.AppJobCanceled {
		t.Fatalf("cancel of a run no node took up = %+v %v", got, err)
	}
}

// A rank whose node stays offline past the grace fails APP_JOB_NODE_LOST;
// the other rank is told to stop and the run fails naming the lost rank.
func TestALostRankFailsTheRun(t *testing.T) {
	r, inst := collectiveRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0}, []int{0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range []*store.Node{r.a, r.b} {
		r.report(t, node, run.ID, proto.AppJobRunning, nil)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.b.UUID] = false
	r.nodes.mu.Unlock()
	now := time.Now()
	r.svc.sweepJobRuns(now.Add(jobNodeLostAfter/2), now)
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobRunning {
		t.Fatalf("within the grace = %+v", got)
	}
	r.svc.sweepJobRuns(now.Add(jobNodeLostAfter+time.Minute), now)
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobCanceling || got.Ranks[1].State != proto.AppJobFailed {
		t.Fatalf("after the sweep = %+v", got)
	}
	if a := r.body(t, r.a, run.ID); !a.Cancel {
		t.Fatalf("rank 0 body = %+v", a)
	}
	r.report(t, r.a, run.ID, proto.AppJobCanceled, exit(143))
	got, _ := r.svc.JobRun(t.Context(), run.ID)
	if got.State != proto.AppJobFailed || got.Failure.Code != proto.ErrorAppJobNodeLost || got.Failure.Params["rank"] != "1" || got.Failure.Params["node"] != "host-b" {
		t.Fatalf("ended = %+v %+v", got, got.Failure)
	}
	for _, node := range []*store.Node{r.a, r.b} {
		if held, _ := r.st.JobRunCardsForNode(node.ID); len(held) != 0 {
			t.Fatalf("node %s still holds %v", node.Name, held)
		}
	}
}

// Not every rank running within the start timeout: the first rank that has
// not run fails APP_JOB_START_TIMEOUT and the others are told to stop.
func TestARunWhoseRanksDoNotAllStartTimesOut(t *testing.T) {
	r, inst := collectiveRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0}, []int{0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	r.report(t, r.a, run.ID, proto.AppJobReady, nil)
	r.report(t, r.b, run.ID, proto.AppJobPulling, nil)
	now := time.Now()
	r.svc.sweepJobRuns(now.Add(jobStartTimeout/2), now)
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobPulling {
		t.Fatalf("within the timeout = %+v", got)
	}
	r.svc.sweepJobRuns(now.Add(jobStartTimeout+time.Minute), now)
	got, _ := r.svc.JobRun(t.Context(), run.ID)
	if got.State != proto.AppJobCanceling || got.Ranks[0].State != proto.AppJobFailed || got.Ranks[0].Failure.Code != proto.ErrorAppJobStartTimeout {
		t.Fatalf("after the timeout = %+v", got)
	}
	if b := r.body(t, r.b, run.ID); !b.Cancel {
		t.Fatalf("rank 1 body = %+v", b)
	}
	r.report(t, r.b, run.ID, proto.AppJobCanceled, nil)
	got, _ = r.svc.JobRun(t.Context(), run.ID)
	if got.State != proto.AppJobFailed || got.Failure.Code != proto.ErrorAppJobStartTimeout || got.Failure.Params["rank"] != "0" || got.Failure.Params["minutes"] != "30" {
		t.Fatalf("ended = %+v %+v", got, got.Failure)
	}
}

// What a request for a run over several nodes must be, each refused with
// its code and nothing claimed.
func TestRanksAreChecked(t *testing.T) {
	r, inst := collectiveRig(t)
	busy := store.Instance{TenantID: store.DefaultTenantID, UUID: "i-busy", NodeID: r.b.ID, State: proto.InstRunning, GPUIndexes: "[1]"}
	if err := r.st.DB().Create(&busy).Error; err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		req    dto.AppJobRunCreateRequest
		code   string
		params map[string]any
	}{
		{"mismatched cards", twoRanks(r, []int{0, 1}, []int{0}), messages.ErrorAppJobRankGPUsMismatch, map[string]any{"rank": 1, "given": 1, "want": 2}},
		{"same node twice", dto.AppJobRunCreateRequest{Job: "allreduce", Ranks: []dto.AppJobRankPlacement{{NodeUUID: r.a.UUID, GPUIndexes: []int{0}}, {NodeUUID: r.a.UUID, GPUIndexes: []int{1}}}},
			messages.ErrorAppJobRanksInvalid, map[string]any{"reason": "duplicate_node", "node": "host-a"}},
		{"too many", dto.AppJobRunCreateRequest{Job: "allreduce", Ranks: make([]dto.AppJobRankPlacement, 5)},
			messages.ErrorAppJobRanksInvalid, map[string]any{"reason": "count", "min": 1, "max": 4, "given": 5}},
		{"both forms", dto.AppJobRunCreateRequest{Job: "allreduce", NodeUUID: r.a.UUID, Ranks: []dto.AppJobRankPlacement{{NodeUUID: r.a.UUID, GPUIndexes: []int{0}}}},
			messages.ErrorAppJobRanksInvalid, map[string]any{"reason": "both_forms"}},
		// Rank 1's card is an instance's: rank 0's idle card is not claimed either.
		{"rank 1's card busy", twoRanks(r, []int{0}, []int{1}), messages.ErrorAppJobCardBusy, map[string]any{"node": "host-b", "gpu_index": 1, "reason": "instance", "rank": 1}},
	}
	for _, tc := range cases {
		_, err := r.svc.CreateJobRun(t.Context(), inst.ID, tc.req, 0)
		if productCode(err) != tc.code || !reflect.DeepEqual(productParams(err), tc.params) {
			t.Fatalf("%s: %v %v", tc.name, err, productParams(err))
		}
	}
	for _, node := range []*store.Node{r.a, r.b} {
		if held, _ := r.st.JobRunCardsForNode(node.ID); len(held) != 0 {
			t.Fatalf("a refused run claimed %v on %s", held, node.Name)
		}
	}
	// Nodes that share no network: the planner's refusal, nothing claimed.
	r.planner.mu.Lock()
	r.planner.err = messages.NewProductError(messages.ErrorAppJobComputeGroup, "no shared network", map[string]any{"reason": "mismatch"})
	r.planner.mu.Unlock()
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0}, []int{0}), 0); productCode(err) != messages.ErrorAppJobComputeGroup {
		t.Fatalf("different networks: %v", err)
	}
	if held, _ := r.st.JobRunCardsForNode(r.a.ID); len(held) != 0 {
		t.Fatalf("a refused run claimed %v", held)
	}
	r.planner.mu.Lock()
	r.planner.err = nil
	r.planner.mu.Unlock()
	// An agent that runs jobs but no ranks.
	r.nodes.connect(r.b.UUID, proto.CapApps, proto.CapAppJobs)
	_, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0}, []int{0}), 0)
	if productCode(err) != messages.ErrorAppJobNodeIneligible || productParams(err)["reason"] != "agent" {
		t.Fatalf("old agent: %v", err)
	}
	// One rank of the same job is an ordinary single-node run.
	single, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "allreduce", NodeUUID: r.b.UUID, GPUIndexes: []int{0}}, 0)
	if err != nil || len(single.Ranks) != 1 || single.NodeUUID != r.b.UUID {
		t.Fatalf("single = %+v %v", single, err)
	}
	body := r.body(t, r.b, single.ID)
	if body.Ranks != 0 || body.WaitForRanks || body.Env["NNODES"] != "" || body.ShmBytes != 1<<30 ||
		!reflect.DeepEqual(body.Command, []string{"collective", "--nodes", "1", "--rank", "0", "--size", "8"}) || body.Env["MASTER_ADDR"] != "127.0.0.1" {
		t.Fatalf("single-node body = %+v", body)
	}
}

// A run over several nodes on a host RDMA network: each rank's container
// gets the network's options.
func TestRanksOnAHostRDMANetworkGetItsDevices(t *testing.T) {
	r, inst := collectiveRig(t)
	r.planner.rdma = true
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, twoRanks(r, []int{0}, []int{0}), 0)
	if err != nil {
		t.Fatal(err)
	}
	b := r.body(t, r.b, run.ID)
	if !reflect.DeepEqual(b.DockerArgs, []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}) ||
		b.Env["NCCL_NET"] != "IB" || b.Env["NCCL_IB_HCA"] != "mlx5_0:1" {
		t.Fatalf("rank 1 body = %+v", b)
	}
	// The ranks were planned once for both bodies of one pass.
	r.planner.mu.Lock()
	r.planner.calls = 0
	r.planner.mu.Unlock()
	if err := r.svc.pushJobRun(run.ID); err != nil {
		t.Fatal(err)
	}
	if r.planner.calls != 1 {
		t.Fatalf("planned %d times for one push", r.planner.calls)
	}
	// A network that no longer carries the ranks fails a rank that has not
	// started, and with it the run; a rank that has started keeps its
	// container (it is only told to stop, as the run now fails).
	r.report(t, r.b, run.ID, proto.AppJobRunning, nil)
	r.planner.mu.Lock()
	r.planner.err = messages.NewProductError(messages.ErrorAppJobComputeGroup, "no shared network", map[string]any{"reason": "mismatch"})
	r.planner.mu.Unlock()
	if got := r.body(t, r.a, run.ID); !got.Done {
		t.Fatalf("body on a network that cannot carry the ranks = %+v", got)
	}
	if got := r.body(t, r.b, run.ID); got.Done || !got.Started || !got.Cancel || got.Image != "" {
		t.Fatalf("started rank's body on a network that cannot carry the ranks = %+v", got)
	}
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobCanceling || got.Ranks[0].State != proto.AppJobFailed ||
		got.Ranks[0].Failure.Code != messages.ErrorAppJobComputeGroup || got.Ranks[1].State != proto.AppJobRunning {
		t.Fatalf("run = %+v", got)
	}
}

// The form's options for a job over several nodes: its node range, the
// network groups, and per node the groups it is in and whether it can be a
// rank.
func TestJobOptionsForAJobOverSeveralNodes(t *testing.T) {
	r, inst := collectiveRig(t)
	r.nodes.connect(r.b.UUID, proto.CapApps, proto.CapAppJobs)
	opts, err := r.svc.JobOptions(t.Context(), inst.ID, "allreduce")
	if err != nil {
		t.Fatal(err)
	}
	if opts.NodesMin != 1 || opts.NodesMax != 4 || len(opts.NetworkGroups) != 2 || opts.NetworkGroups[0].Key != "network-7" {
		t.Fatalf("options = %+v", opts)
	}
	byNode := map[string]dto.AppJobNodeOption{}
	for _, n := range opts.Nodes {
		byNode[n.NodeUUID] = n
	}
	if a := byNode[r.a.UUID]; !a.Eligible || a.MultiNodeReason != "" || !reflect.DeepEqual(a.NetworkGroups, []string{"network-7", "management"}) {
		t.Fatalf("node a = %+v", a)
	}
	if b := byNode[r.b.UUID]; !b.Eligible || b.MultiNodeReason != "agent" {
		t.Fatalf("node b = %+v", b)
	}
	r.nodes.connect(r.b.UUID, proto.CapApps, proto.CapAppJobs, proto.CapAppJobRanks)
	r.planner.vendorless[r.b.ID] = true
	opts, _ = r.svc.JobOptions(t.Context(), inst.ID, "allreduce")
	for _, n := range opts.Nodes {
		if n.NodeUUID == r.b.UUID && n.MultiNodeReason != "vendor" {
			t.Fatalf("node b with a vendor that runs no multi-node jobs = %+v", n)
		}
	}
}

// A single-node job's options: one node, no groups, nothing to say per node.
func TestJobOptionsForASingleNodeJob(t *testing.T) {
	r, inst, _ := burnRig(t)
	single, err := r.svc.JobOptions(t.Context(), inst.ID, "burn")
	if err != nil || single.NodesMin != 1 || single.NodesMax != 1 || len(single.NetworkGroups) != 0 || single.NetworkGroups == nil {
		t.Fatalf("single-node options = %+v %v", single, err)
	}
}
