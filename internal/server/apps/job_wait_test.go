package apps

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func waitRequest(seconds int, node string, cards ...int) dto.AppJobRunCreateRequest {
	req := runRequest(map[string]string{"NOTE": "x"}, node, cards...)
	req.Wait = &dto.AppJobRunWait{TimeoutSeconds: seconds}
	return req
}

// A run whose cards are busy waits, holding nothing, when it asks to; the
// next pass after the cards are freed claims for the earliest waiting run
// first and sends it to its node; a later run for the same card keeps
// waiting with its reason, while a run for another card goes ahead; a
// waiting run is never sent to a node and is canceled at once.
func TestRunsWaitForTheirCardsFirstInFirstOut(t *testing.T) {
	r, inst, _ := burnRig(t)
	first, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"NOTE": "x"}, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"NOTE": "x"}, r.a.UUID, 0), 0); productCode(err) != messages.ErrorAppJobCardBusy {
		t.Fatalf("without a wait: %v", err)
	}
	for _, seconds := range []int{0, 86401} {
		if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, waitRequest(seconds, r.a.UUID, 0), 0); productCode(err) != messages.ErrorAppJobWaitInvalid {
			t.Fatalf("wait %d: %v", seconds, err)
		}
	}
	w1, err := r.svc.CreateJobRun(t.Context(), inst.ID, waitRequest(3600, r.a.UUID, 0), 0)
	if err != nil || w1.State != proto.AppJobWaiting || w1.WaitingSince == nil || w1.WaitDeadline == nil || !w1.Cancelable ||
		w1.WaitReason == nil || w1.WaitReason.Code != messages.ErrorAppJobCardBusy || w1.WaitReason.Params["reason"] != approw.CardBusyJob {
		t.Fatalf("first waiting run = %+v %v", w1, err)
	}
	time.Sleep(2 * time.Millisecond)
	w2, err := r.svc.CreateJobRun(t.Context(), inst.ID, waitRequest(3600, r.a.UUID, 0), 0)
	if err != nil || w2.State != proto.AppJobWaiting {
		t.Fatalf("second waiting run = %+v %v", w2, err)
	}
	if other, err := r.svc.CreateJobRun(t.Context(), inst.ID, waitRequest(3600, r.a.UUID, 1), 0); err != nil || other.State != proto.AppJobPending {
		t.Fatalf("a run for another card = %+v %v", other, err)
	}
	if bodies, _ := r.svc.NodeJobRuns(r.a.ID); slices.ContainsFunc(bodies, func(b proto.AppJobRun) bool { return b.ID == w1.ID || b.ID == w2.ID }) {
		t.Fatalf("a waiting run was sent to its node: %+v", bodies)
	}
	opts, err := r.svc.JobOptions(t.Context(), inst.ID, "burn")
	if err != nil || opts.Wait.WaitingInstance != 2 || opts.Wait.MaxPerInstance != approw.MaxWaitingRunsPerInstance || opts.Wait.MaxTimeoutSeconds != 86400 {
		t.Fatalf("wait limits = %+v %v", opts.Wait, err)
	}
	if _, err := r.st.EndAppJobRun(first.ID, proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	r.svc.passWaiting(time.Now())
	if got, _ := r.svc.JobRun(t.Context(), w1.ID); got.State != proto.AppJobPending || !reflect.DeepEqual(got.GPUIndexes, []int{0}) || got.WaitingSince != nil {
		t.Fatalf("the first waiting run after the pass = %+v", got)
	}
	got, _ := r.svc.JobRun(t.Context(), w2.ID)
	if got.State != proto.AppJobWaiting || got.WaitReason == nil || got.WaitReason.Params["reason"] != approw.CardBusyJob {
		t.Fatalf("the second waiting run = %+v", got)
	}
	if bodies, _ := r.svc.NodeJobRuns(r.a.ID); !slices.ContainsFunc(bodies, func(b proto.AppJobRun) bool { return b.ID == w1.ID }) {
		t.Fatalf("the claimed run is not its node's: %+v", bodies)
	}
	canceled, err := r.svc.CancelJobRun(t.Context(), w2.ID)
	if err != nil || canceled.State != proto.AppJobCanceled {
		t.Fatalf("canceled = %+v %v", canceled, err)
	}
}

// A run whose wait ran out fails APP_JOB_WAIT_TIMEOUT.
func TestAWaitThatRunsOutFails(t *testing.T) {
	r, inst, _ := burnRig(t)
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"NOTE": "x"}, r.a.UUID, 0), 0); err != nil {
		t.Fatal(err)
	}
	w, err := r.svc.CreateJobRun(t.Context(), inst.ID, waitRequest(60, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	r.svc.passWaiting(time.Now().Add(2 * time.Minute))
	got, _ := r.svc.JobRun(t.Context(), w.ID)
	if got.State != proto.AppJobFailed || got.Failure == nil || got.Failure.Code != proto.ErrorAppJobWaitTimeout || got.FinishedAt == nil ||
		got.Failure.Params["seconds"] != "60" {
		t.Fatalf("timed out = %+v", got)
	}
}

// A run an app creates in a group without a user is attributed to the user
// the group's first run was created for, while that run is recent.
func TestLaterRunsOfAGroupKeepItsUser(t *testing.T) {
	r, inst, _ := burnRig(t)
	req := runRequest(map[string]string{"NOTE": "x"}, r.a.UUID)
	req.GPUs, req.GPUIndexes = &dto.AppJobGPURule{Rule: approw.CardRuleCount, Count: 1}, nil
	req.Group = "suite-1"
	created := func(user uint) dto.AppJobRun {
		t.Helper()
		run, err := r.svc.PlatformCreateJobRun(t.Context(), inst.ID, req, user)
		if err != nil {
			t.Fatal(err)
		}
		// End it: the next takes the card again.
		if _, err := r.st.EndAppJobRun(run.ID, proto.AppJobSucceeded, "", ""); err != nil {
			t.Fatal(err)
		}
		return run
	}
	if run := created(1); run.CreatedBy == nil || run.CreatedBy.ID != 1 {
		t.Fatalf("first = %+v", run.CreatedBy)
	}
	if run := created(0); run.CreatedBy == nil || run.CreatedBy.ID != 1 {
		t.Fatalf("a later run of the group = %+v", run.CreatedBy)
	}
	req.Group = "other"
	if run := created(0); run.CreatedBy != nil {
		t.Fatalf("a run of a group with no user = %+v", run.CreatedBy)
	}
	req.Group = "suite-1"
	if err := r.st.DB().Model(&store.AppJobRun{}).Where("group_name = ?", "suite-1").Update("created_at", time.Now().Add(-8*24*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if run := created(0); run.CreatedBy != nil {
		t.Fatalf("a run of a group older than the attribution = %+v", run.CreatedBy)
	}
}

// trainerRig has the trainer app (a job with a model parameter, the
// endpoint, rdma and a grace) installed with a shared storage on node a,
// whose agent runs everything, and a model whose files are on node a.
func trainerRig(t *testing.T) (*rig, dto.AppInstance, uint) {
	t.Helper()
	return setupTrainer(t, newRig(t))
}

func setupTrainer(t *testing.T, r *rig) (*rig, dto.AppInstance, uint) {
	t.Helper()
	r.connect(t, r.a, proto.CapApps, proto.CapAppJobs, proto.CapAppJobEndpoint, proto.CapAppJobModels)
	r.connect(t, r.b, proto.CapApps, proto.CapAppJobs)
	r.install(t, "trainer", false)
	storage := r.sharedStorage(t, "team", r.a, true)
	r.ready[r.b.ID] = r.ready[r.a.ID]
	if err := r.st.ApplyStorageStatus(r.b.ID, proto.StorageStatusReport{Storages: r.ready[r.a.ID]}); err != nil {
		t.Fatal(err)
	}
	r.cards(t, r.a, 0, 1)
	inst := r.create(t, dto.AppInstanceCreateRequest{App: "trainer", StorageID: storage, NodeUUID: r.a.UUID})
	m := store.Model{Source: "local", SourceID: "qwen", Revision: "local", Name: "Qwen"}
	if err := r.st.DB().Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	mf := store.ModelFile{ModelID: m.ID, StorageID: r.st.DefaultLocalStorageID(), NodeID: r.a.ID, Path: "/models/qwen", State: proto.MFPresent, Revision: "abc123"}
	if err := r.st.DB().Create(&mf).Error; err != nil {
		t.Fatal(err)
	}
	if err := r.st.DB().Model(&store.Node{}).Where("id = ?", r.a.ID).Update("server_url", "https://console.example").Error; err != nil {
		t.Fatal(err)
	}
	return r, inst, m.ID
}

// A run of a job with a model, an endpoint, rdma and a grace: its node is
// told to bind the model read-only and is given the model's variables, the
// endpoint's port and the run's tokens, the RDMA options and the grace; the
// run records the model; a node that cannot read the model, or whose agent
// gives no endpoint, is refused.
func TestARunTakesItsModelEndpointAndGrace(t *testing.T) {
	r, inst, modelID := trainerRig(t)
	id := itoa
	req := dto.AppJobRunCreateRequest{Job: "train", Params: map[string]string{"BASE": id(modelID)}, NodeUUID: r.a.UUID, GPUIndexes: []int{0}}
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.CancelGraceSeconds != 120 || !reflect.DeepEqual(run.Models, []dto.AppJobRunModel{{Param: "BASE", ID: modelID, Name: "Qwen"}}) {
		t.Fatalf("run = %+v", run)
	}
	bodies, err := r.svc.NodeJobRuns(r.a.ID)
	if err != nil || len(bodies) != 1 {
		t.Fatalf("bodies = %+v %v", bodies, err)
	}
	b := bodies[0]
	port := b.EndpointPort
	if port < r.svc.ports.Start || port > r.svc.ports.End || b.CancelGraceSeconds != 120 ||
		!reflect.DeepEqual(b.ModelMounts, []proto.AppJobModelMount{{Param: "BASE", HostPath: "/models/qwen", Target: "/gpuworks/models/BASE"}}) ||
		!slices.Equal(b.DockerArgs, []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}) ||
		!slices.Equal(b.Command, []string{"train", "--base", "/gpuworks/models/BASE", "--steps", "100"}) {
		t.Fatalf("body = %+v", b)
	}
	url := "http://127.0.0.1:" + itoa(uint(port))
	for k, want := range map[string]string{
		"BASE": id(modelID), "BASE_PATH": "/gpuworks/models/BASE", "BASE_NAME": "Qwen", "BASE_ID": id(modelID), "BASE_LABEL": "Qwen",
		EnvJobCancelGrace: "120",
		"CONSOLE":         "https://console.example", "GATEWAY": url + "/v1", "GATEWAY_KEY": "sk-gwjob-" + run.ID,
		"OPENAI_BASE_URL": url + "/v1", "OPENAI_API_KEY": "sk-gwjob-" + run.ID,
		"APPS": url + "/apps", "APPS_TOKEN": "gwapps_" + run.ID, "PLATFORM": url + "/platform", "PLATFORM_TOKEN": "gwplat_" + run.ID,
	} {
		if b.Env[k] != want {
			t.Fatalf("env %s = %q, want %q (env %v)", k, b.Env[k], want, b.Env)
		}
	}
	// The endpoint port is the run's while it has not ended.
	if used, _ := r.svc.usedPorts(r.a.ID); !used[port] {
		t.Fatalf("the endpoint port %d is not held", port)
	}
	party, ok := r.svc.RunParty(run.ID, r.a.UUID)
	if !ok || party.ID != inst.ID || !party.Gateway || !party.Calls || !party.Platform || !party.PlatformModels || party.RunID != run.ID {
		t.Fatalf("run party = %+v %v", party, ok)
	}
	if _, ok := r.svc.RunParty(run.ID, r.b.UUID); ok {
		t.Fatal("a node without a rank of the run speaks for it")
	}
	if _, err := r.st.EndAppJobRun(run.ID, proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.svc.RunParty(run.ID, r.a.UUID); ok {
		t.Fatal("an ended run's endpoint still speaks for it")
	}
	if used, _ := r.svc.usedPorts(r.a.ID); used[port] {
		t.Fatal("the endpoint port outlived the run")
	}

	// Node b's agent gives no endpoint, and b cannot read the model.
	r.cards(t, r.b, 0)
	req.NodeUUID, req.GPUIndexes = r.b.UUID, []int{0}
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0); productCode(err) != messages.ErrorAppJobNodeIneligible {
		t.Fatalf("an agent without endpoints: %v", err)
	}
	r.connect(t, r.b, proto.CapApps, proto.CapAppJobs, proto.CapAppJobEndpoint, proto.CapAppJobModels)
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0); productCode(err) != messages.ErrorAppJobModelNotPresent || productParams(err)["param"] != "BASE" {
		t.Fatalf("a node without the model: %v", err)
	}
	req.Params["BASE"] = "999"
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, req, 0); productCode(err) != messages.ErrorAppJobModelNotFound {
		t.Fatalf("no such model: %v", err)
	}
	opts, err := r.svc.JobOptionsForModels(t.Context(), inst.ID, "train", []string{"BASE:" + id(modelID)})
	if err != nil || len(opts.ModelParams) != 1 || opts.ModelParams[0].Param != "BASE" || len(opts.ModelParams[0].Models) != 1 || opts.CancelGraceSeconds != 120 ||
		opts.ModelParams[0].Models[0] != (dto.AppJobModelRef{ID: modelID, Name: "Qwen", SourceID: "qwen"}) {
		t.Fatalf("options = %+v %v", opts, err)
	}
	for _, n := range opts.Nodes {
		switch n.NodeUUID {
		case r.a.UUID:
			if !n.Eligible || len(n.MissingModels) != 0 {
				t.Fatalf("node a = %+v", n)
			}
		case r.b.UUID:
			if n.Eligible || n.Reason != jobNodeModel || !slices.Equal(n.MissingModels, []string{"BASE"}) {
				t.Fatalf("node b = %+v", n)
			}
		}
	}
}

func itoa(n uint) string {
	raw, _ := json.Marshal(n)
	return string(raw)
}

// The run's new fields on the wire: their names, and their values when a
// run does not wait, has no progress and names no model.
func TestJobRunWireCarriesWaitProgressGraceModels(t *testing.T) {
	r, inst, _ := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"NOTE": "x"}, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(run)
	var wire map[string]json.RawMessage
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"waiting_since": "null", "wait_deadline": "null", "wait_reason": "null", "progress_detail": "null",
		"cancel_grace_seconds": "30", "models": "[]",
	} {
		if string(wire[k]) != want {
			t.Fatalf("%s = %s, want %s", k, wire[k], want)
		}
	}
	if !strings.Contains(string(raw), `"ranks":[{"rank":0,`) || !strings.Contains(string(raw), `"progress_detail":null}]`) {
		t.Fatalf("ranks = %s", raw)
	}
	at := time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)
	step, total := int64(20), int64(100)
	p := progressDTO(&approw.JobProgress{UpdatedAt: at})
	p2 := progressDTO(&approw.JobProgress{UpdatedAt: at})
	p2.Step, p2.Total = &step, &total
	for _, tc := range []struct {
		got  *dto.AppJobProgress
		want string
	}{
		{p, `{"step":null,"total":null,"eta_seconds":null,"message":{"en":"","zh":""},"metrics":[],"updated_at":"2026-12-02T08:00:00Z"}`},
		{p2, `{"step":20,"total":100,"eta_seconds":null,"message":{"en":"","zh":""},"metrics":[],"updated_at":"2026-12-02T08:00:00Z"}`},
	} {
		if raw, _ := json.Marshal(tc.got); string(raw) != tc.want {
			t.Fatalf("progress = %s\nwant       %s", raw, tc.want)
		}
	}
	opts, _ := r.svc.JobOptions(t.Context(), inst.ID, "burn")
	raw, _ = json.Marshal(opts)
	for _, want := range []string{`"model_params":[]`, `"wait":{"max_timeout_seconds":86400,"default_timeout_seconds":3600,"max_per_instance":32,"max_platform":1000,`, `"cancel_grace_seconds":30`, `"missing_models":[]`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("options lack %s: %s", want, raw)
		}
	}
	req, _ := json.Marshal(dto.AppJobRunCreateRequest{Job: "burn", Wait: &dto.AppJobRunWait{TimeoutSeconds: 600}})
	if !strings.Contains(string(req), `"wait":{"timeout_seconds":600}`) {
		t.Fatalf("request = %s", req)
	}
}

// A run that waits for its cards across an upgrade of its app keeps the
// version it was created from: the upgrade keeps that version (an
// unfinished run's), and when its cards come free the run is claimed and
// sent with the image of that version, not the new one. Once that version
// is no longer kept, a waiting run ends APP_JOB_CONTENT_CHANGED at its
// claim.
func TestAWaitingRunSurvivesAnUpgradeWithItsVersion(t *testing.T) {
	r, inst, _ := burnRig(t)
	first, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"NOTE": "x"}, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := r.svc.CreateJobRun(t.Context(), inst.ID, waitRequest(3600, r.a.UUID, 0), 0)
	if err != nil || waiting.State != proto.AppJobWaiting {
		t.Fatalf("waiting run = %+v %v", waiting, err)
	}
	time.Sleep(2 * time.Millisecond)
	doomed, err := r.svc.CreateJobRun(t.Context(), inst.ID, waitRequest(3600, r.a.UUID, 0), 0)
	if err != nil || doomed.State != proto.AppJobWaiting {
		t.Fatalf("second waiting run = %+v %v", doomed, err)
	}
	changed := strings.ReplaceAll(fixture(t, "burn"), "example/burn:1", "example/burn:2") // the image and its source
	if _, problems, err := r.svc.Import(t.Context(), dto.AppImportRequest{Compose: changed, Grants: grantsFor(t, changed, true)}); err != nil || len(problems) > 0 {
		t.Fatalf("upgrade: %v %v", problems, err)
	}
	if _, err := r.st.AppVersionByDigest("burn", contentDigest(fixture(t, "burn"))); err != nil {
		t.Fatalf("the waiting run's version is not kept: %v", err)
	}
	if got, _ := r.svc.JobRun(t.Context(), waiting.ID); got.State != proto.AppJobWaiting || got.WaitReason == nil || got.WaitReason.Code != messages.ErrorAppJobCardBusy {
		t.Fatalf("after the upgrade the waiting run = %+v", got)
	}
	if _, err := r.st.EndAppJobRun(first.ID, proto.AppJobSucceeded, "", ""); err != nil {
		t.Fatal(err)
	}
	r.svc.passWaiting(time.Now())
	if got, _ := r.svc.JobRun(t.Context(), waiting.ID); got.State != proto.AppJobPending || got.ContentDigest != contentDigest(fixture(t, "burn")) {
		t.Fatalf("the claimed run = %+v", got)
	}
	bodies, err := r.svc.NodeJobRuns(r.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(bodies, func(b proto.AppJobRun) bool { return b.ID == waiting.ID })
	if i < 0 || bodies[i].Done || bodies[i].Image != "example/burn:1" {
		t.Fatalf("the claimed run is not sent with its version: %+v", bodies)
	}
	if err := r.st.DB().Exec("DELETE FROM app_versions WHERE app = 'burn' AND digest = ?", contentDigest(fixture(t, "burn"))).Error; err != nil {
		t.Fatal(err)
	}
	r.svc.passWaiting(time.Now())
	if got, _ := r.svc.JobRun(t.Context(), doomed.ID); got.State != proto.AppJobFailed || got.Failure == nil || got.Failure.Code != proto.ErrorAppJobContentChanged {
		t.Fatalf("a waiting run whose version is gone = %+v", got)
	}
}

// The form's dictionary says where a waiting run may go: a node short of
// idle cards takes one (wait_eligible) though it cannot take a run now; a
// node whose agent runs no jobs takes neither. No cap is reached here.
func TestJobOptionsSayWhereARunMayWait(t *testing.T) {
	r, inst, _ := burnRig(t)
	if _, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"NOTE": "x"}, r.a.UUID, 0, 1, 2), 0); err != nil {
		t.Fatal(err)
	}
	opts, err := r.svc.JobOptions(t.Context(), inst.ID, "burn")
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range opts.Nodes {
		switch node.NodeUUID {
		case r.a.UUID:
			if node.Eligible || node.Reason != jobNodeCards || !node.WaitEligible {
				t.Fatalf("a node short of idle cards = %+v", node)
			}
		case r.b.UUID:
			if node.Eligible || node.WaitEligible {
				t.Fatalf("a node that runs no jobs = %+v", node)
			}
		}
	}
	if opts.Wait.Full == nil || len(opts.Wait.Full) != 0 {
		t.Fatalf("full = %#v", opts.Wait.Full)
	}
}

// A running run carries its job's estimate; once it ended, its last
// progress stays but without the estimate.
func TestAnEndedRunKeepsItsProgressWithoutTheEstimate(t *testing.T) {
	r, inst, _ := burnRig(t)
	run, err := r.svc.CreateJobRun(t.Context(), inst.ID, runRequest(map[string]string{"NOTE": "x"}, r.a.UUID, 0), 0)
	if err != nil {
		t.Fatal(err)
	}
	st := proto.AppJobRunStatus{ID: run.ID, State: proto.AppJobRunning, ProgressFile: []byte(`{"schema":1,"step":3,"total":10,"eta_seconds":70}`)}
	if err := r.st.ApplyAppJobRunStatuses([]approw.JobRunReport{{NodeID: r.a.ID, Status: st}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := r.svc.JobRun(t.Context(), run.ID); got.ProgressDetail == nil || got.ProgressDetail.ETASeconds == nil || *got.ProgressDetail.ETASeconds != 70 {
		t.Fatalf("running = %+v", got.ProgressDetail)
	}
	r.report(t, r.a, run.ID, proto.AppJobSucceeded, exit(0))
	got, _ := r.svc.JobRun(t.Context(), run.ID)
	if got.ProgressDetail == nil || got.ProgressDetail.Step == nil || *got.ProgressDetail.Step != 3 || got.ProgressDetail.ETASeconds != nil ||
		got.Ranks[0].ProgressDetail == nil || got.Ranks[0].ProgressDetail.ETASeconds != nil {
		t.Fatalf("ended = %+v", got.ProgressDetail)
	}
}
