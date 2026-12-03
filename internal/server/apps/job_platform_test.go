package apps

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func allIdle() *dto.AppJobGPURule { return &dto.AppJobGPURule{Rule: "all_idle"} }

// A run's cards by rule are resolved when it is claimed: all_idle takes
// every idle card, count the lowest idle ones, both forms or a bad rule are
// refused, and a rule that finds too few is APP_JOB_CARDS_SHORT; the run
// shows the cards it got.
func TestCardRulesResolveInTheClaim(t *testing.T) {
	r, inst, _ := burnRig(t)
	busy, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	req := runRequest(nil, r.a.UUID)
	req.GPUs = allIdle()
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0)
	if err != nil || !reflect.DeepEqual(run.GPUIndexes, []int{0, 2}) || run.GPUCount != 2 {
		t.Fatalf("all_idle = %+v %v", run, err)
	}
	req.GPUs = allIdle()
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0); productCode(err) != messages.ErrorAppJobCardsShort ||
		productParams(err)["idle"] != 0 || productParams(err)["want"] != 1 {
		t.Fatalf("nothing idle: %v %v", err, productParams(err))
	}
	if _, err := r.svc.CancelJobRun(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	r.report(t, r.a, run.ID, proto.AppJobCanceled, exit(143))
	req.GPUs = &dto.AppJobGPURule{Rule: "count", Count: 1}
	one, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0)
	if err != nil || !reflect.DeepEqual(one.GPUIndexes, []int{0}) {
		t.Fatalf("count 1 = %+v %v", one, err)
	}
	for _, tc := range []struct {
		name   string
		req    dto.AppJobRunCreateRequest
		reason string
	}{
		{"both forms", dto.AppJobRunCreateRequest{Job: "burn", GPUIndexes: []int{2}, GPUs: allIdle()}, "both_forms"},
		{"unknown rule", dto.AppJobRunCreateRequest{Job: "burn", GPUs: &dto.AppJobGPURule{Rule: "most"}}, "rule"},
		{"count zero", dto.AppJobRunCreateRequest{Job: "burn", GPUs: &dto.AppJobGPURule{Rule: "count"}}, "count"},
		{"all_idle with a count", dto.AppJobRunCreateRequest{Job: "burn", GPUs: &dto.AppJobGPURule{Rule: "all_idle", Count: 2}}, "count"},
		{"equalize on count", dto.AppJobRunCreateRequest{Job: "burn", GPUs: &dto.AppJobGPURule{Rule: "count", Count: 1, Equalize: true}}, "equalize"},
	} {
		if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, tc.req, 0); productCode(err) != messages.ErrorAppJobGPUsInvalid || productParams(err)["reason"] != tc.reason {
			t.Fatalf("%s: %v %v", tc.name, err, productParams(err))
		}
	}
	_ = busy
}

// Over several nodes each rank resolves on its own node; unequal counts are
// refused naming the rank, unless equalize trims every rank to the
// smallest.
func TestAllIdleOverRanksEqualizes(t *testing.T) {
	r, inst := collectiveRig(t)
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "allreduce", NodeUUID: r.b.UUID, GPUIndexes: []int{1}}, 0); err != nil {
		t.Fatal(err)
	}
	ranks := func(equalize bool) dto.AppJobRunCreateRequest {
		rule := &dto.AppJobGPURule{Rule: "all_idle", Equalize: equalize}
		return dto.AppJobRunCreateRequest{Job: "allreduce", Ranks: []dto.AppJobRankPlacement{{NodeUUID: r.a.UUID, GPUs: rule}, {NodeUUID: r.b.UUID, GPUs: rule}}}
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, ranks(false), 0); productCode(err) != messages.ErrorAppJobRankGPUsMismatch ||
		productParams(err)["rank"] != 1 || productParams(err)["given"] != 1 || productParams(err)["want"] != 2 {
		t.Fatalf("unequal: %v %v", err, productParams(err))
	}
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, ranks(true), 0)
	if err != nil || run.GPUCount != 1 || !reflect.DeepEqual(run.Ranks[0].GPUIndexes, []int{0}) || !reflect.DeepEqual(run.Ranks[1].GPUIndexes, []int{0}) {
		t.Fatalf("equalized = %+v %v", run, err)
	}
}

func replaceOnce(t *testing.T, s, old, new string) string {
	t.Helper()
	if !strings.Contains(s, old) {
		t.Fatalf("%q is not in the file", old)
	}
	return strings.Replace(s, old, new, 1)
}

// gpusRig is the burn app with its job asking for vendors and memory.
func gpusRig(t *testing.T, gpus string) (*rig, dto.AppInstance) {
	t.Helper()
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	compose := replaceOnce(t, fixture(t, "burn"), "gpus: {min: 1, exclusive: true}", gpus)
	if _, _, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: compose}); err != nil {
		t.Fatal(err)
	}
	storage := r.sharedStorage(t, "team", r.a, true)
	for i, c := range []store.GPU{{Name: "H100", Vendor: "nvidia", MemoryTotal: 80 << 30}, {Name: "T4", Vendor: "nvidia", MemoryTotal: 16 << 30}} {
		c.NodeID, c.Index, c.Ident = r.a.ID, i, r.a.UUID+"-gpu"+string(rune('0'+i))
		if err := r.st.DB().Create(&c).Error; err != nil {
			t.Fatal(err)
		}
	}
	return r, r.create(t, dto.AppInstanceCreateRequest{App: "burn", StorageID: storage, NodeUUID: r.a.UUID})
}

// A job's vendors and memory mark cards and nodes ineligible in the
// options, and the claim refuses a card the job cannot use; a rule leaves
// such cards out.
func TestJobVendorsAndMemory(t *testing.T) {
	r, inst := gpusRig(t, "gpus: {min: 1, min_memory_gib: 40}")
	opts, err := r.svc.JobOptions(t.Context(), inst.ID, "burn")
	if err != nil {
		t.Fatal(err)
	}
	want := []dto.AppJobCard{{Index: 0, Name: "H100", MemoryBytes: 80 << 30, Eligible: true}, {Index: 1, Name: "T4", MemoryBytes: 16 << 30, Reason: "memory"}}
	if !reflect.DeepEqual(opts.Nodes[0].Cards, want) || !opts.Nodes[0].Eligible || opts.Job.GPUMinMemoryGiB != 40 {
		t.Fatalf("options = %+v", opts.Nodes[0])
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0); productCode(err) != messages.ErrorAppJobCardIneligible ||
		productParams(err)["reason"] != "memory" {
		t.Fatalf("a small card: %v", err)
	}
	req := runRequest(nil, r.a.UUID)
	req.GPUs = allIdle()
	if run, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0); err != nil || !reflect.DeepEqual(run.GPUIndexes, []int{0}) {
		t.Fatalf("all_idle = %+v %v", run, err)
	}

	t.Run("vendor", func(t *testing.T) {
		r, inst := gpusRig(t, "gpus: {min: 1, vendors: [ascend]}")
		opts, err := r.svc.JobOptions(t.Context(), inst.ID, "burn")
		if err != nil || opts.Nodes[0].Eligible || opts.Nodes[0].Reason != "vendor" || !reflect.DeepEqual(opts.Job.GPUVendors, []string{"ascend"}) {
			t.Fatalf("vendor options = %+v %v", opts, err)
		}
		if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 0); productCode(err) != messages.ErrorAppJobCardIneligible ||
			productParams(err)["reason"] != "vendor" {
			t.Fatalf("another vendor's card: %v", err)
		}
	})
}

// A group's runs are listed, summarized and canceled together, by the
// instance they belong to; the run records how it was created and for whom.
func TestRunGroups(t *testing.T) {
	r, inst, _ := burnRig(t)
	var ids []string
	for i := 0; i < 2; i++ {
		req := runRequest(nil, r.a.UUID, i)
		req.Group = "suite-1"
		run, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 1)
		if err != nil {
			t.Fatal(err)
		}
		if run.Group != "suite-1" || run.CreatedVia != approw.CreatedViaConsole || run.CreatedBy == nil || run.CreatedBy.ID != 1 {
			t.Fatalf("run = %+v", run)
		}
		ids = append(ids, run.ID)
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 2), 0); err != nil {
		t.Fatal(err)
	}
	bad := runRequest(nil, r.a.UUID, 2)
	bad.Group = "Suite"
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, bad, 0); productCode(err) != messages.ErrorAppJobGroupInvalid {
		t.Fatalf("a bad group: %v", err)
	}
	list, err := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{Group: "suite-1"})
	if err != nil || len(list) != 2 || list[0].ID != ids[1] || list[1].ID != ids[0] {
		t.Fatalf("group list = %+v %v", list, err)
	}
	if pending, _ := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{States: []string{proto.AppJobPending}}); len(pending) != 3 {
		t.Fatalf("pending = %d", len(pending))
	}
	if g, err := r.svc.JobRunGroup(t.Context(), inst.ID, "suite-1"); err != nil || g.Verdict != "" || len(g.Verdicts) != 0 || g.Verdicts == nil {
		t.Fatalf("a group no run of which ended = %+v %v", g, err)
	}
	r.report(t, r.a, ids[0], proto.AppJobSucceeded, exit(0))
	g, err := r.svc.JobRunGroup(t.Context(), inst.ID, "suite-1")
	if err != nil || g.Total != 2 || g.Active != 1 || g.Counts[proto.AppJobSucceeded] != 1 || g.Counts[proto.AppJobPending] != 1 || g.LastFinishedAt == nil ||
		g.Verdict != "" || len(g.Verdicts) != 0 {
		t.Fatalf("group = %+v %v", g, err)
	}
	// The group's verdict is the worst of its ended runs' results, with
	// how many reported each; a run without a result is not counted.
	for _, verdict := range []string{"warn", "pass"} {
		req := runRequest(nil, r.a.UUID, 0)
		req.Group = "suite-2"
		run, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 1)
		if err != nil {
			t.Fatal(err)
		}
		st := proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobSucceeded, ExitCode: exit(0), ResultFile: []byte(`{"schema":1,"verdict":"` + verdict + `"}`)}
		if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: st}}); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := r.svc.JobRunGroup(t.Context(), inst.ID, "suite-2")
	if before.Verdict != "warn" || !reflect.DeepEqual(before.Verdicts, map[string]int{"warn": 1, "pass": 1}) {
		t.Fatalf("suite-2 = %+v", before)
	}
	canceled, err := r.svc.CancelJobRunGroup(t.Context(), inst.ID, "suite-1")
	if err != nil || !reflect.DeepEqual(canceled.Canceled, []string{ids[1]}) || canceled.Group.Active != 1 {
		t.Fatalf("cancel = %+v %v", canceled, err)
	}
	if got, _ := r.svc.JobRun(t.Context(), ids[1]); got.State != proto.AppJobCanceling {
		t.Fatalf("canceled run = %s", got.State)
	}
	if _, err := r.svc.JobRunGroup(t.Context(), inst.ID, "nope"); productCode(err) != messages.ErrorAppJobGroupNotFound {
		t.Fatalf("no such group: %v", err)
	}
}

// The platform methods are the instance's own: another instance's run is
// not found, a run started through them records the app and the account it
// forwarded, and an instance has at most MaxAppActiveRuns of them running.
func TestPlatformMethodsAreScopedToTheInstance(t *testing.T) {
	r, inst, storage := burnRig(t)
	other := r.create(t, dto.AppInstanceCreateRequest{App: "burn", StorageID: storage, NodeUUID: r.a.UUID, Name: "burn-2"})
	theirs, err := r.svc.CreateJobRun(t.Context(), other.ID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	for name, call := range map[string]func() error{
		"get":    func() error { _, err := r.svc.PlatformJobRun(t.Context(), inst.ID, theirs.ID); return err },
		"cancel": func() error { _, err := r.svc.PlatformCancelJobRun(t.Context(), inst.ID, theirs.ID); return err },
		"delete": func() error { return r.svc.PlatformDeleteJobRun(t.Context(), inst.ID, theirs.ID) },
		"logs":   func() error { _, err := r.svc.PlatformJobRunNodeUUID(t.Context(), inst.ID, theirs.ID, 0); return err },
	} {
		if err := call(); productCode(err) != messages.ErrorAppJobRunNotFound {
			t.Fatalf("%s another instance's run: %v", name, err)
		}
	}
	mine, err := r.svc.PlatformCreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 1)
	if err != nil || mine.CreatedVia != approw.CreatedViaApp || mine.CreatedBy == nil || mine.CreatedBy.ID != 1 {
		t.Fatalf("mine = %+v %v", mine, err)
	}
	if got, err := r.svc.PlatformJobRun(t.Context(), inst.ID, mine.ID); err != nil || got.ID != mine.ID {
		t.Fatalf("own run = %+v %v", got, err)
	}
	limit := MaxAppActiveRuns
	MaxAppActiveRuns = 1
	t.Cleanup(func() { MaxAppActiveRuns = limit })
	if _, err := r.svc.PlatformCreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 2), 0); productCode(err) != messages.ErrorAppPlatformRunsLimit {
		t.Fatalf("over the cap: %v", err)
	}
	nodes, err := r.svc.PlatformNodes(t.Context(), inst.ID)
	if err != nil || len(nodes) != 1 || nodes[0].NodeUUID != r.a.UUID || len(nodes[0].GPUs) != 3 || nodes[0].GPUs[0].Idle || nodes[0].GPUs[1].Idle || !nodes[0].GPUs[2].Idle {
		t.Fatalf("nodes = %+v %v", nodes, err)
	}
}

// A result file a rank reports with its end reaches the run on the wire:
// the read carries the checks, a listing the verdict and the headline only;
// a file that breaks the schema is a warning and no result; the node read
// model holds each card's latest checks.
func TestResultsReachTheRunAndTheNode(t *testing.T) {
	r, inst, _ := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	file := `{"schema":1,"verdict":"fail","headline":{"label":{"en":"Max temperature","zh":"最高温度"},"value":91,"unit":"C"},
	  "checks":[{"id":"temp","status":"fail","entity":{"kind":"gpu","gpu_index":1},"code":"GPU_HOT","params":{"limit":"85"},
	             "metrics":[{"name":"max_temperature","value":91,"unit":"C"}],"title":{"en":"Temperature"}},
	            {"id":"temp","status":"pass","entity":{"kind":"gpu","gpu_index":0}}]}`
	st := proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobSucceeded, ExitCode: exit(0), ResultFile: []byte(file)}
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: st}}); err != nil {
		t.Fatal(err)
	}
	got, err := r.svc.JobRun(t.Context(), run.ID)
	if err != nil || got.Result == nil || got.Result.Verdict != "fail" || got.Result.Consistent || got.Result.Headline.Value != 91 ||
		len(got.Result.Checks) != 2 || got.Ranks[0].Result == nil {
		t.Fatalf("run = %+v %v", got.Result, err)
	}
	one := 1
	if c := got.Result.Checks[0]; c.Code != "GPU_HOT" || c.Params["limit"] != "85" || c.Entity == nil || *c.Entity.GPUIndex != one ||
		!reflect.DeepEqual(c.Metrics, []dto.AppJobResultMetric{{Name: "max_temperature", Value: 91, Unit: "C"}}) || c.Title.EN != "Temperature" {
		t.Fatalf("check = %+v", c)
	}
	list, _ := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{})
	if len(list) != 1 || list[0].Result == nil || len(list[0].Result.Checks) != 0 || list[0].Result.Headline == nil || list[0].Ranks[0].Result != nil {
		t.Fatalf("listing = %+v", list[0].Result)
	}
	node, err := r.svc.NodeJobResults(t.Context(), r.a.UUID, 0)
	if err != nil || len(node.GPUs) != 2 || node.GPUs[0].InstanceName != inst.Name || node.GPUs[0].RunID != run.ID {
		t.Fatalf("node = %+v %v", node, err)
	}
	indexes := []int{node.GPUs[0].GPUIndex, node.GPUs[1].GPUIndex}
	slices.Sort(indexes)
	if !reflect.DeepEqual(indexes, []int{0, 1}) {
		t.Fatalf("cards = %v", indexes)
	}

	bad, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 2), 0)
	if err != nil {
		t.Fatal(err)
	}
	st = proto.AppJobRunStatus{ID: bad.ID, State: proto.AppJobFailed, ExitCode: exit(1), Code: proto.ErrorAppJobExited, ResultFile: []byte(`{"schema":1,"verdict":"maybe"}`)}
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: st}}); err != nil {
		t.Fatal(err)
	}
	got, _ = r.svc.JobRun(t.Context(), bad.ID)
	if got.Result != nil || got.State != proto.AppJobFailed || len(got.ResultWarnings) != 1 || got.ResultWarnings[0].Code != messages.WarningAppJobResultInvalid ||
		got.ResultWarnings[0].Params["reason"] != appspec.ResultSchema || got.ResultWarnings[0].Params["path"] != "verdict" {
		t.Fatalf("bad result = %+v / %+v", got.Result, got.ResultWarnings)
	}
}
