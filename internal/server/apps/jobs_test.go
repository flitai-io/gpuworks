package apps

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

// cards gives node n cards with these indexes.
func (r *rig) cards(t *testing.T, node *store.Node, indexes ...int) {
	t.Helper()
	for _, i := range indexes {
		card := store.GPU{NodeID: node.ID, Index: i, Ident: node.UUID + "-gpu" + string(rune('0'+i)), Name: "H100", MemoryTotal: 80 << 30}
		if err := r.st.DB().Create(&card).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// burnRig is a rig with the burn app installed, a shared storage ready on
// both nodes, node a running jobs with cards 0-2, node b online without job
// runs, and an instance on a.
func burnRig(t *testing.T) (*rig, dto.AppInstance, uint) {
	t.Helper()
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	r.connect(t, r.b, proto.CapApps)
	r.install(t, "burn", false)
	storage := r.sharedStorage(t, "team", r.a, true)
	ready := r.ready[r.a.ID]
	r.ready[r.b.ID] = ready
	if err := r.st.ApplyStorageStatus(r.b.ID, proto.StorageStatusReport{Storages: ready}); err != nil {
		t.Fatal(err)
	}
	r.cards(t, r.a, 0, 1, 2)
	r.cards(t, r.b, 0)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "burn", StorageID: storage, NodeUUID: r.a.UUID})
	return r, inst, storage
}

func runRequest(params map[string]string, node string, cards ...int) dto.AppJobRunCreateRequest {
	if cards == nil {
		cards = []int{}
	}
	return dto.AppJobRunCreateRequest{Job: "burn", Params: params, NodeUUID: node, GPUIndexes: cards}
}

func productParams(err error) map[string]any {
	var p *messages.ProductError
	if errors.As(err, &p) {
		return p.Params()
	}
	return nil
}

// An app with only jobs gets instances: no container, no ports, no entry,
// state jobs_only, nothing to start, stop or restart, nothing sent to its
// node.
func TestAnAppWithOnlyJobsGetsADataOnlyInstance(t *testing.T) {
	r := newRig(t)
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs)
	r.install(t, "tools", false)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "tools"})
	if inst.State != approw.StateJobsOnly || inst.WebPort != 0 || inst.GatewayPort != 0 || inst.EntryMode != EntryNone {
		t.Fatalf("created = %+v", inst)
	}
	for name, action := range map[string]func() error{
		"start":   func() error { return r.svc.Start(t.Context(), inst.ID) },
		"stop":    func() error { return r.svc.Stop(t.Context(), inst.ID) },
		"restart": func() error { return r.svc.Restart(t.Context(), inst.ID) },
	} {
		if err := action(); productCode(err) != messages.ErrorAppJobsOnly {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := r.svc.push(inst.ID); err != nil {
		t.Fatal(err)
	}
	if states, err := r.svc.NodeAppStates(r.a.ID); err != nil || len(states) != 0 {
		t.Fatalf("node states = %+v %v", states, err)
	}
	if pushed := r.nodes.pushed(r.a.UUID); len(pushed) != 0 {
		t.Fatalf("pushed %+v for an instance without a container", pushed)
	}
	// Its node going away and back leaves it as it is.
	if err := r.svc.nodeState(r.a.UUID, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.svc.Get(t.Context(), inst.ID); got.State != approw.StateJobsOnly {
		t.Fatalf("after its node went offline: %+v", got.AppInstance)
	}
	// A CPU-only job runs against it on any node that runs jobs.
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, dto.AppJobRunCreateRequest{Job: "convert", GPUIndexes: []int{}}, 0)
	if err != nil || run.GPUCount != 0 || !reflect.DeepEqual(run.Params, map[string]string{"FORMAT": "jsonl"}) {
		t.Fatalf("cpu-only run = %+v %v", run, err)
	}
}

// The form's options: the job's parameters, and every node that can hold
// the instance's data with its idle cards, or why it cannot take a run.
func TestJobOptionsListIdleCardsAndWhyANodeCannot(t *testing.T) {
	r, inst, _ := burnRig(t)
	busy := store.Instance{TenantID: store.DefaultTenantID, UUID: "i-busy", NodeID: r.a.ID, State: proto.InstRunning, GPUIndexes: "[1]"}
	if err := r.st.DB().Create(&busy).Error; err != nil {
		t.Fatal(err)
	}
	opts, err := r.svc.JobOptions(t.Context(), inst.ID, "burn")
	if err != nil {
		t.Fatal(err)
	}
	if opts.Job.Name != "burn" || opts.Job.GPUs != 1 || len(opts.Job.Params) != 4 || opts.Job.Params[0].Name != "DURATION" {
		t.Fatalf("job = %+v", opts.Job)
	}
	byNode := map[string]dto.AppJobNodeOption{}
	for _, n := range opts.Nodes {
		byNode[n.NodeUUID] = n
	}
	a, b := byNode[r.a.UUID], byNode[r.b.UUID]
	if !a.Eligible || a.Reason != "" || len(a.Cards) != 2 || a.Cards[0].Index != 0 || a.Cards[1].Index != 2 || a.Cards[0].MemoryBytes != 80<<30 || a.Cards[0].Name != "H100" {
		t.Fatalf("node a = %+v", a)
	}
	if b.Eligible || b.Reason != "agent" || len(b.Cards) != 0 {
		t.Fatalf("node b = %+v", b)
	}
	// Every idle card taken: the node cannot take a run.
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0, 2), 0); err != nil {
		t.Fatal(err)
	}
	opts, _ = r.svc.JobOptions(t.Context(), inst.ID, "burn")
	for _, n := range opts.Nodes {
		if n.NodeUUID == r.a.UUID && (n.Eligible || n.Reason != "cards" || len(n.Cards) != 0) {
			t.Fatalf("node a with its cards taken = %+v", n)
		}
	}
	if _, err := r.svc.JobOptions(t.Context(), inst.ID, "web"); productCode(err) != messages.ErrorAppJobNotFound {
		t.Fatalf("the resident service as a job: %v", err)
	}
	if _, err := r.svc.JobOptions(t.Context(), "app-0000000000ff", "burn"); productCode(err) != messages.ErrorAppInstanceNotFound {
		t.Fatalf("a missing instance: %v", err)
	}
}

// Parameters are checked through appspec: each problem comes back with its
// path and code, and nothing is stored.
func TestCreateJobRunChecksTheParameters(t *testing.T) {
	r, inst, _ := burnRig(t)
	for _, tc := range []struct {
		name   string
		params map[string]string
		want   map[string]string // path -> code
	}{
		{"not an int", map[string]string{"DURATION": "ten"}, map[string]string{"params.DURATION": "APP_PARAM_VALUE"}},
		{"below min", map[string]string{"DURATION": "5"}, map[string]string{"params.DURATION": "APP_PARAM_VALUE_RANGE"}},
		{"above max", map[string]string{"DURATION": "3601"}, map[string]string{"params.DURATION": "APP_PARAM_VALUE_RANGE"}},
		{"required emptied", map[string]string{"DURATION": ""}, map[string]string{"params.DURATION": "APP_PARAM_REQUIRED"}},
		{"not an option", map[string]string{"MODE": "half"}, map[string]string{"params.MODE": "APP_PARAM_VALUE_OPTION"}},
		{"not a bool", map[string]string{"VERBOSE": "yes"}, map[string]string{"params.VERBOSE": "APP_PARAM_VALUE"}},
		{"unknown", map[string]string{"SPEED": "1"}, map[string]string{"params.SPEED": "APP_PARAM_UNKNOWN"}},
		{"platform", map[string]string{"GPUWORKS_WEB_PORT": "1"}, map[string]string{"params.GPUWORKS_WEB_PORT": "APP_PARAM_UNKNOWN"}},
		{"several", map[string]string{"DURATION": "1", "MODE": "x"}, map[string]string{"params.DURATION": "APP_PARAM_VALUE_RANGE", "params.MODE": "APP_PARAM_VALUE_OPTION"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(tc.params, r.a.UUID, 0), 0)
			if productCode(err) != messages.ErrorAppJobParamsInvalid {
				t.Fatalf("err = %v", err)
			}
			var fp interface{ FieldProblems() []dto.AppProblem }
			if !errors.As(err, &fp) {
				t.Fatal("no field problems")
			}
			got := map[string]string{}
			for _, p := range fp.FieldProblems() {
				got[p.Path] = p.Code
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("problems = %v, want %v", got, tc.want)
			}
		})
	}
	runs, err := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{Limit: 0, Before: ""})
	if err != nil || len(runs) != 0 {
		t.Fatalf("runs after refusals = %+v %v", runs, err)
	}
}

// Cards and nodes are checked: a card named twice, too few, a node that does
// not run jobs or is offline, a card that is not idle (two runs for one card:
// the second is refused with the card and why).
func TestCreateJobRunChecksCardsAndNode(t *testing.T) {
	r, inst, _ := burnRig(t)
	for _, tc := range []struct {
		req    dto.AppJobRunCreateRequest
		code   string
		reason string
	}{
		{runRequest(nil, r.a.UUID), messages.ErrorAppJobGPUsInvalid, ""},
		{runRequest(nil, r.a.UUID, 0, 0), messages.ErrorAppJobGPUsInvalid, ""},
		{runRequest(nil, r.a.UUID, -1), messages.ErrorAppJobGPUsInvalid, ""},
		{runRequest(nil, r.b.UUID, 0), messages.ErrorAppJobNodeIneligible, "agent"},
		{runRequest(nil, "no-such-node", 0), messages.ErrorAppJobNodeIneligible, "missing"},
		{runRequest(nil, r.a.UUID, 9), messages.ErrorAppJobCardBusy, "missing"},
		{dto.AppJobRunCreateRequest{Job: "nope", GPUIndexes: []int{0}}, messages.ErrorAppJobNotFound, ""},
	} {
		_, err := r.svc.CreateJobRun(t.Context(), inst.ID, tc.req, 0)
		if productCode(err) != tc.code || (tc.reason != "" && productParams(err)["reason"] != tc.reason) {
			t.Fatalf("%+v: err = %v, want %s %s", tc.req, err, tc.code, tc.reason)
		}
	}
	first, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"DURATION": "60"}, "", 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.State != proto.AppJobPending || first.NodeUUID != r.a.UUID || !reflect.DeepEqual(first.GPUIndexes, []int{1}) ||
		!reflect.DeepEqual(first.Params, map[string]string{"DURATION": "60", "MODE": "single", "VERBOSE": "false", "NOTE": ""}) ||
		first.Image != "example/burn:1" || len(first.ContentDigest) != 64 || !first.Cancelable || first.Deletable || first.Failure != nil || first.ExitCode != nil {
		t.Fatalf("first = %+v", first)
	}
	_, err = r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0)
	if productCode(err) != messages.ErrorAppJobCardBusy || productParams(err)["reason"] != approw.CardBusyJob || productParams(err)["gpu_index"] != 1 {
		t.Fatalf("second run on the same card: %v %v", err, productParams(err))
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 2), 0); productCode(err) != messages.ErrorAppJobNodeIneligible || productParams(err)["reason"] != "offline" {
		t.Fatalf("offline node: %v", err)
	}
}

// The body a node gets: the job's service with the instance's data
// directories (exactly as its resident service binds them) and the run's
// parameters substituted, each parameter in the environment, the run's ID,
// the cards by index and identity, the host network the job asked for, and
// the image's pull planned. A run that ended is sent by ID.
func TestJobRunIsSentToItsNodeRendered(t *testing.T) {
	r, inst, storage := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"DURATION": "60", "NOTE": "hi"}, r.a.UUID, 2, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	failed := map[string]bool{}
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunCreated, failed)
	pushed := r.nodes.pushed(r.a.UUID)
	if len(pushed) != 1 || len(pushed[0].AppJobRuns) != 1 || len(failed) != 0 {
		t.Fatalf("pushed = %+v failed = %v", pushed, failed)
	}
	got := pushed[0].AppJobRuns[0]
	sort.Ints(got.GPUIndexes)
	want := proto.AppJobRun{
		ID: run.ID, Instance: inst.ID, App: "burn", Job: "burn", CancelGraceSeconds: proto.DefaultAppJobCancelGrace,
		Image:               "example/burn:1",
		ImagePullCandidates: []proto.ImagePullCandidate{{Ref: "example/burn:1"}, {Ref: "mirror.example/example/burn:1"}},
		Command:             []string{"burn", "--seconds", "60", "--data", "/data"},
		Env: map[string]string{"MODE": "single", "VERBOSE": "false", "NOTE": "hi", "DURATION": "60", EnvJobRunID: run.ID,
			EnvJobGPUIndexes: "0,2", EnvJobNodeName: r.a.DisplayName(), EnvJobCancelGrace: "30"},
		Mounts: []proto.AppMount{
			{StorageID: storage, Rel: ".gpuworks/apps/burn", Target: "/data"},
			{StorageID: storage, Rel: ".gpuworks/apps/burn/" + inst.ID + "/scratch", Target: "/scratch"},
		},
		GPUIndexes: []int{0, 2}, GPUIdents: got.GPUIdents, HostNetwork: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("body =\n%#v\nwant\n%#v", got, want)
	}
	if len(got.GPUIdents) != 2 {
		t.Fatalf("idents = %v", got.GPUIdents)
	}
	// The resident service binds the same app directory.
	states, err := r.svc.NodeAppStates(r.a.ID)
	if err != nil || len(states) != 1 || states[0].Mounts[0].Rel != want.Mounts[0].Rel || states[0].Mounts[0].Target != want.Mounts[0].Target {
		t.Fatalf("resident = %+v %v", states, err)
	}
	// A node that runs no jobs gets nothing; a failed send is retried.
	r.nodes.mu.Lock()
	r.nodes.failPush[r.a.UUID] = true
	r.nodes.mu.Unlock()
	r.svc.jobEvent(approw.JobRunKey(run.ID), approw.ChangeJobRunCanceled, failed)
	if !failed[approw.JobRunKey(run.ID)] {
		t.Fatal("a failed send was not kept for retry")
	}
	r.nodes.mu.Lock()
	r.nodes.failPush[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if err := r.svc.retryKey(approw.JobRunKey(run.ID)); err != nil {
		t.Fatal(err)
	}
	// Ended: sent by ID, as done.
	code := 0
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobSucceeded, ExitCode: &code}}}); err != nil {
		t.Fatal(err)
	}
	all, err := r.svc.NodeJobRuns(r.a.ID)
	if err != nil || len(all) != 1 || !all[0].Done || all[0].Image != "" || !reflect.DeepEqual(all[0].ID, run.ID) {
		t.Fatalf("node runs = %+v %v", all, err)
	}
}

// Importing the app again with other content: each run keeps the content
// it was created from, the kept version with its digest - a started run is
// sent as it runs, one that has not started still starts with it. One
// whose version is no longer kept ends APP_JOB_CONTENT_CHANGED before it
// starts.
func TestReimportDoesNotDisturbAStartedRun(t *testing.T) {
	r, inst, _ := burnRig(t)
	started, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: proto.AppJobRunStatus{ID: started.ID, State: proto.AppJobRunning}}}); err != nil {
		t.Fatal(err)
	}
	changed := strings.ReplaceAll(fixture(t, "burn"), "example/burn:1", "example/burn:2") // the image and its source
	if _, problems, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: changed, Grants: grantsFor(t, changed, true)}); err != nil || len(problems) > 0 {
		t.Fatalf("reimport: %v %v", problems, err)
	}
	runs, err := r.svc.NodeJobRuns(r.a.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %+v %v", runs, err)
	}
	byID := map[string]proto.AppJobRun{}
	for _, run := range runs {
		byID[run.ID] = run
	}
	if got := byID[started.ID]; got.Done || !got.Started || got.Image != "example/burn:1" {
		t.Fatalf("started run = %+v", got)
	}
	if got := byID[waiting.ID]; got.Done || got.Image != "example/burn:1" {
		t.Fatalf("waiting run = %+v", got)
	}
	// Its version is no longer kept: the waiting run cannot start.
	if err := r.st.DB().Exec("DELETE FROM app_versions WHERE app = 'burn' AND digest = ?", contentDigest(fixture(t, "burn"))).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.NodeJobRuns(r.a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.svc.JobRun(t.Context(), waiting.ID); got.State != proto.AppJobFailed || got.Failure == nil || got.Failure.Code != proto.ErrorAppJobContentChanged {
		t.Fatalf("waiting run = %+v", got)
	}
	if got, _ := r.svc.JobRun(t.Context(), started.ID); got.State != proto.AppJobRunning {
		t.Fatalf("started run = %+v", got)
	}
}

// Cancel: a run its node has is set canceling (and sent); one its node
// cannot take up is canceled at once; a cancel is idempotent. Delete: only
// an ended run, and its node removes the container. The instance cannot be
// deleted while a run has not ended.
func TestCancelDeleteAndTheInstancesDelete(t *testing.T) {
	r, inst, _ := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	canceling, err := r.svc.CancelJobRun(t.Context(), run.ID)
	if err != nil || canceling.State != proto.AppJobCanceling || canceling.Cancelable || canceling.Deletable {
		t.Fatalf("cancel = %+v %v", canceling, err)
	}
	if again, err := r.svc.CancelJobRun(t.Context(), run.ID); err != nil || again.State != proto.AppJobCanceling {
		t.Fatalf("second cancel = %+v %v", again, err)
	}
	if err := r.svc.DeleteJobRun(t.Context(), run.ID); productCode(err) != messages.ErrorAppJobRunActive {
		t.Fatalf("delete of a canceling run: %v", err)
	}
	if err := r.svc.Delete(t.Context(), inst.ID); productCode(err) != messages.ErrorAppInstanceHasActiveRuns {
		t.Fatalf("delete of the instance: %v", err)
	}
	code := 143
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobCanceled, ExitCode: &code}}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobCanceled || *got.ExitCode != 143 || got.Failure != nil || !got.Deletable || got.Cancelable {
		t.Fatalf("canceled = %+v", got)
	}
	// A run on a node that went offline before taking it up ends at once.
	other, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatalf("the canceled run's card is idle again: %v", err)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	if got, err := r.svc.CancelJobRun(t.Context(), other.ID); err != nil || got.State != proto.AppJobCanceled {
		t.Fatalf("cancel on an offline node = %+v %v", got, err)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = true
	r.nodes.mu.Unlock()
	before := len(r.nodes.pushed(r.a.UUID))
	if err := r.svc.DeleteJobRun(t.Context(), run.ID); err != nil {
		t.Fatal(err)
	}
	if got := len(r.nodes.pushed(r.a.UUID)); got != before {
		t.Fatalf("the delete pushed to the node itself: %d pushes, %d before", got, before)
	}
	if err := r.svc.sendRemovals(); err != nil {
		t.Fatal(err)
	}
	last := r.nodes.pushed(r.a.UUID)
	if len(last) == 0 || !reflect.DeepEqual(last[len(last)-1].RemovedAppJobRuns, []string{run.ID}) {
		t.Fatalf("pushes = %+v", last)
	}
	if _, err := r.svc.JobRun(t.Context(), run.ID); productCode(err) != messages.ErrorAppJobRunNotFound {
		t.Fatalf("deleted run: %v", err)
	}
	if err := r.svc.Delete(t.Context(), inst.ID); err != nil {
		t.Fatal(err)
	}
	if err := r.svc.sendRemovals(); err != nil {
		t.Fatal(err)
	}
	removed := false
	for _, su := range r.nodes.pushed(r.a.UUID) {
		removed = removed || reflect.DeepEqual(su.RemovedAppJobRuns, []string{other.ID})
	}
	if !removed {
		t.Fatalf("the instance's delete did not remove its runs' containers: %+v", r.nodes.pushed(r.a.UUID))
	}
}

// A run on a node gone too long fails APP_JOB_NODE_LOST and frees its cards;
// a server that has just started waits the whole grace; a deleted node's
// run fails at once; an online node's is left alone.
func TestSweepEndsRunsOnLostNodes(t *testing.T) {
	r, inst, _ := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r.svc.sweepJobRuns(now.Add(time.Hour), now) // online: untouched
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobPending {
		t.Fatalf("online node's run = %+v", got)
	}
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = false
	r.nodes.mu.Unlock()
	r.svc.sweepJobRuns(now.Add(jobNodeLostAfter/2), now)
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.State != proto.AppJobPending {
		t.Fatalf("within the grace = %+v", got)
	}
	r.svc.sweepJobRuns(now.Add(jobNodeLostAfter+time.Minute), now)
	got, _ := r.svc.JobRun(t.Context(), run.ID)
	if got.State != proto.AppJobFailed || got.Failure == nil || got.Failure.Code != proto.ErrorAppJobNodeLost || got.Failure.Params["node"] == "" {
		t.Fatalf("lost node's run = %+v", got)
	}
	// The task center words the failure as the run's page does: the node.
	rows, err := r.svc.JobRunTasks().List(t.Context(), tasks.Query{Since: now.Add(-time.Hour), Limit: 50, Caller: admin})
	if err != nil || len(rows) != 1 || rows[0].Task.Failure == nil || !reflect.DeepEqual(rows[0].Task.Failure.Params, got.Failure.Params) {
		t.Fatalf("task rows = %+v %v, want the failure %+v", rows, err, got.Failure)
	}
	if held, _ := r.st.JobRunCardsForNode(r.a.ID); len(held) != 0 {
		t.Fatalf("a lost run still holds %v", held)
	}
	// A deleted node: at once.
	r.nodes.mu.Lock()
	r.nodes.online[r.a.UUID] = true
	r.nodes.mu.Unlock()
	second, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.DB().Exec("DELETE FROM nodes WHERE id = ?", r.a.ID).Error; err != nil {
		t.Fatal(err)
	}
	r.svc.sweepJobRuns(time.Now(), time.Now())
	if got, _ := r.svc.JobRun(t.Context(), second.ID); got.State != proto.AppJobFailed || got.Failure.Code != proto.ErrorAppJobNodeLost {
		t.Fatalf("deleted node's run = %+v", got)
	}
}

// An instance's runs page newest first; the bounds are the server's.
func TestJobRunsPageNewestFirst(t *testing.T) {
	r, inst, _ := burnRig(t)
	var ids []string
	for i := 0; i < 3; i++ {
		run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(nil, r.a.UUID, i), 0)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, run.ID)
		time.Sleep(2 * time.Millisecond)
	}
	page, err := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{Limit: 2, Before: ""})
	if err != nil || len(page) != 2 || page[0].ID != ids[2] || page[1].ID != ids[1] {
		t.Fatalf("page = %+v %v", page, err)
	}
	rest, err := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{Limit: 2, Before: page[1].ID})
	if err != nil || len(rest) != 1 || rest[0].ID != ids[0] {
		t.Fatalf("rest = %+v %v", rest, err)
	}
	if _, err := r.svc.JobRuns(t.Context(), inst.ID, dto.AppJobRunQuery{Limit: 2, Before: "bogus"}); productCode(err) != messages.ErrorAppJobRunNotFound {
		t.Fatalf("bad cursor: %v", err)
	}
	if _, err := r.svc.JobRun(t.Context(), "jobrun-0000000000ff"); productCode(err) != messages.ErrorAppJobRunNotFound {
		t.Fatalf("missing run: %v", err)
	}
	if uuid, err := r.svc.JobRunNodeUUID(t.Context(), ids[0], 0); err != nil || uuid != r.a.UUID {
		t.Fatalf("node = %q %v", uuid, err)
	}
}
