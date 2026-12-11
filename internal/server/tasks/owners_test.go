package tasks

import (
	"context"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// fakeStoreRows answers the owners' task reads from fixed rows, applying
// the window's halves the way the store does (in progress at any age,
// ended since Since) and recording the windows it was asked.
type fakeStoreRows struct {
	benchmarks []taskrow.Benchmark
	files      []taskrow.ModelFileOp
	images     []taskrow.ImageTransfer
	tests      []taskrow.NetworkTest
	inference  []taskrow.Inference
	windows    []taskrow.Window
	nodeUUIDs  []string
}

func keepRow(w taskrow.Window, state string, at time.Time) bool {
	if slices.Contains(w.ActiveStates, state) {
		return true
	}
	return slices.Contains(w.EndedStates, state) && !at.Before(w.Since)
}

func (f *fakeStoreRows) BenchmarkTasksAcrossTenants(w taskrow.Window, nodeUUID string) ([]taskrow.Benchmark, error) {
	f.windows, f.nodeUUIDs = append(f.windows, w), append(f.nodeUUIDs, nodeUUID)
	var out []taskrow.Benchmark
	for _, r := range f.benchmarks {
		if keepRow(w, r.State, r.CreatedAt) && (nodeUUID == "" || r.LoadOrigin == nodeUUID) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStoreRows) ModelFileTasks(w taskrow.Window) ([]taskrow.ModelFileOp, error) {
	f.windows = append(f.windows, w)
	var out []taskrow.ModelFileOp
	for _, r := range f.files {
		if keepRow(w, r.State, r.UpdatedAt) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStoreRows) ImageTransferTasks(w taskrow.Window) ([]taskrow.ImageTransfer, error) {
	f.windows = append(f.windows, w)
	var out []taskrow.ImageTransfer
	for _, r := range f.images {
		if keepRow(w, r.State, r.UpdatedAt) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStoreRows) NetworkTestTasks(w taskrow.Window) ([]taskrow.NetworkTest, error) {
	f.windows = append(f.windows, w)
	var out []taskrow.NetworkTest
	for _, r := range f.tests {
		if keepRow(w, r.Status, r.StartedAt) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStoreRows) NodeInferenceOccupantsAcrossTenants(uint) ([]taskrow.Inference, error) {
	return f.inference, nil
}

func (f *fakeStoreRows) TaskNodeRefs(ids []uint) (map[uint]taskrow.NodeRef, error) {
	out := map[uint]taskrow.NodeRef{}
	for _, id := range ids {
		out[id] = taskrow.NodeRef{UUID: "uuid-" + string(rune('a'+id)), Name: "node"}
	}
	return out, nil
}

func byID(rows []Row) map[string]dto.Task {
	out := map[string]dto.Task{}
	for _, r := range rows {
		out[r.Task.ID] = r.Task
	}
	return out
}

func listAll(t *testing.T, p Provider, admin bool) map[string]dto.Task {
	t.Helper()
	rows, err := p.List(context.Background(), Query{Caller: Caller{UserID: 1, Admin: admin}, Since: t0.Add(-7 * 24 * time.Hour), Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	return byID(rows)
}

func outcome(t dto.Task) string {
	if t.Outcome == nil {
		return ""
	}
	return *t.Outcome
}

func TestBenchmarkProviderWordsEachState(t *testing.T) {
	end := t0.Add(time.Minute)
	store := &fakeStoreRows{benchmarks: []taskrow.Benchmark{
		{ID: 3, Name: "qwen sweep", State: "running", DeploymentID: 4, Deployment: "qwen", LoadOrigin: "n-1", CreatedAt: t0,
			Progress: `{"state":"running","point_index":2,"point_total":5}`},
		{ID: 2, Name: "", Model: "llama", State: "done", LoadOrigin: "server", CreatedAt: t0.Add(-time.Hour), EndedAt: &end},
		{ID: 1, Name: "broken", State: "failed", Error: "dataset missing", CreatedAt: t0.Add(-2 * time.Hour), EndedAt: &end,
			Progress: `{"state":"failed","code":"benchmark_dataset_load_failed","params":{"dataset":"multiturn"}}`},
	}}
	got := listAll(t, BenchmarkProvider{Store: store}, false)
	running, done, failed := got["3"], got["2"], got["1"]
	if running.Phase != dto.TaskPhaseRunning || running.Link != "/evaluations/3" || running.Parent == nil || running.Parent.Name != "qwen" ||
		running.Progress == nil || running.Progress.Done != 2 || running.Progress.Total != 5 || running.NodeUUID != "n-1" ||
		!slices.Equal(running.Actions, []string{"open", "cancel"}) {
		t.Fatalf("running = %+v", running)
	}
	if done.Phase != dto.TaskPhaseEnded || outcome(done) != dto.TaskOutcomeSucceeded || done.Title != "llama" || done.NodeUUID != "" ||
		done.EndedAt == nil || !slices.Equal(done.Actions, []string{"open", "delete"}) {
		t.Fatalf("done = %+v", done)
	}
	if outcome(failed) != dto.TaskOutcomeFailed || failed.Failure == nil || failed.Failure.Code != "BENCHMARK_DATASET_LOAD_FAILED" ||
		failed.Failure.Params["dataset"] != "multiturn" || failed.Failure.Message != "dataset missing" || failed.StateLabel.ZH != "失败" {
		t.Fatalf("failed = %+v", failed)
	}
	// Evaluation runs are everyone's: a user's window is not narrowed to them.
	if w := store.windows[0]; w.UserID != 0 {
		t.Fatalf("window = %+v", w)
	}
}

func TestModelFileProviderListsTransfersAndFailures(t *testing.T) {
	store := &fakeStoreRows{files: []taskrow.ModelFileOp{
		{ID: 5, ModelID: 9, Model: "Qwen3-8B", NodeID: 2, State: "downloading", Acquisition: "download", SizeBytes: 100, DoneBytes: 40, CreatedAt: t0, UpdatedAt: t0},
		{ID: 4, ModelID: 9, Model: "Qwen3-8B", NodeID: 3, State: "failed", Acquisition: "peer", Code: "PEER_TRANSFER_FAILED", Message: "peer gone", CreatedAt: t0, UpdatedAt: t0},
		{ID: 3, ModelID: 9, Model: "Qwen3-8B", NodeID: 3, State: "canceled", CreatedAt: t0, UpdatedAt: t0.Add(-time.Hour)},
	}}
	p := ModelFileProvider{Store: store}
	if p.Visible(Caller{UserID: 2}) || !p.Visible(Caller{Admin: true}) || p.Category() != dto.TaskCategorySystem {
		t.Fatal("model transfers are the platform's, for administrators")
	}
	got := listAll(t, p, true)
	if d := got["5"]; d.Phase != dto.TaskPhaseRunning || d.Title != "Qwen3-8B · download" || d.Progress.Unit != "bytes" || d.Progress.Done != 40 || d.Link != "/models?detail=9" {
		t.Fatalf("downloading = %+v", d)
	}
	if f := got["4"]; outcome(f) != dto.TaskOutcomeFailed || f.Failure.Code != "PEER_TRANSFER_FAILED" || f.Progress != nil {
		t.Fatalf("failed = %+v", f)
	}
	if c := got["3"]; outcome(c) != dto.TaskOutcomeCanceled || c.Failure != nil {
		t.Fatalf("canceled = %+v", c)
	}
	// A present file is presence, not a task: the provider never asks for it.
	w := store.windows[0]
	if slices.Contains(w.EndedStates, "present") || slices.Contains(w.ActiveStates, "present") {
		t.Fatalf("window asks for present files: %+v", w)
	}
}

func TestImageTransferProvider(t *testing.T) {
	store := &fakeStoreRows{images: []taskrow.ImageTransfer{
		{ID: 11, ImageVersionID: 7, SeriesID: 2, Ref: "vllm/vllm-openai:v0.11", NodeID: 1, State: "pulling", SizeBytes: 10, DoneBytes: 5, CreatedAt: t0, UpdatedAt: t0},
		{ID: 10, ImageVersionID: 7, SeriesID: 2, Ref: "vllm/vllm-openai:v0.11", NodeID: 2, State: "failed", Code: "IMAGE_PULL_FAILED", Message: "denied", CreatedAt: t0, UpdatedAt: t0},
	}}
	got := listAll(t, ImageTransferProvider{Store: store}, true)
	if p := got["11"]; p.Phase != dto.TaskPhaseRunning || p.Parent.ID != "7" || p.Link != "/images?series=2&version=7" || !slices.Equal(p.Actions, []string{"open", "cancel"}) {
		t.Fatalf("pulling = %+v", p)
	}
	if f := got["10"]; outcome(f) != dto.TaskOutcomeFailed || f.Failure.Code != "IMAGE_PULL_FAILED" || !slices.Equal(f.Actions, []string{"open"}) {
		t.Fatalf("failed = %+v", f)
	}
}

func TestNetworkTestProviderVerdict(t *testing.T) {
	end := t0.Add(time.Minute)
	store := &fakeStoreRows{tests: []taskrow.NetworkTest{
		{ID: 3, NetworkID: 0, Status: "running", PairCount: 6, PassedCount: 2, StartedAt: t0},
		{ID: 2, NetworkID: 4, Network: "ib0", Status: "done", PairCount: 6, PassedCount: 6, StartedAt: t0.Add(-time.Hour), FinishedAt: &end},
		{ID: 1, NetworkID: 4, Network: "ib0", Status: "done", PairCount: 6, PassedCount: 4, StartedAt: t0.Add(-2 * time.Hour), FinishedAt: &end},
	}}
	got := listAll(t, NetworkTestProvider{Store: store}, true)
	if r := got["3"]; r.Phase != dto.TaskPhaseRunning || r.Title != "management" || r.Link != "/networks?network=0&tab=test" || r.Result != nil {
		t.Fatalf("running = %+v", r)
	}
	if ok := got["2"]; ok.Result == nil || ok.Result.Verdict != "pass" || ok.Result.Headline.Value != 6 {
		t.Fatalf("passed = %+v", ok)
	}
	if bad := got["1"]; bad.Result == nil || bad.Result.Verdict != "fail" || outcome(bad) != dto.TaskOutcomeSucceeded {
		t.Fatalf("failed pairs = %+v", bad)
	}
}

func TestInferenceOccupants(t *testing.T) {
	started := t0
	store := &fakeStoreRows{inference: []taskrow.Inference{{UUID: "0123456789abcdef", DeploymentID: 4, Deployment: "qwen", State: "running", GPUIndexes: []int{0, 1}, Port: 30001, StartedAt: &started}}}
	got, err := InferenceOccupants{Store: store}.NodeOccupants(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "qwen · 01234567" || got[0].Link != "/deployments?deployment=4" || !slices.Equal(got[0].Cards, []int{0, 1}) || !slices.Equal(got[0].Ports, []int{30001}) {
		t.Fatalf("occupants = %+v", got)
	}
}

func TestQueryWindowCursorModes(t *testing.T) {
	c := &Cursor{At: t0, Kind: "batch", ID: "b1"}
	q := Query{Cursor: c, Limit: 10}
	for kind, want := range map[string]taskrow.BoundMode{"batch": taskrow.BoundTuple, "benchmark_run": taskrow.BoundAtOrBefore, "app_job_run": taskrow.BoundBefore} {
		if w := q.Window(kind, nil, nil, func(string) string { return "" }); w.Mode != want || w.Limit != 11 {
			t.Errorf("%s: mode %v limit %d, want %v 11", kind, w.Mode, w.Limit, want)
		}
	}
	if w := (Query{Caller: Caller{UserID: 7}}).Window("batch", nil, nil, nil); w.UserID != 7 {
		t.Fatalf("a user's window names the user: %+v", w)
	}
	if w := (Query{Caller: Caller{UserID: 7, Admin: true}}).Window("batch", nil, nil, nil); w.UserID != 0 {
		t.Fatalf("an administrator's window names no user: %+v", w)
	}
}
