package tasks

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// The kinds whose owners keep their rules beside the store rather than in a
// service package of their own (benchmark runs: the API and the store;
// model files and image transfers: the store and the controller; network
// tests: the store and the controller). Each reads its owner's rows
// through the store's task methods (StoreRows) and words them with the
// owner's states. App job runs, batches and agent upgrades are provided by
// their own packages (apps, batch, agentupgrade).

// StoreRows is the store's task reads these kinds use; *store.Store
// satisfies it.
type StoreRows interface {
	BenchmarkTasksAcrossTenants(w taskrow.Window, nodeUUID string) ([]taskrow.Benchmark, error)
	ModelFileTasks(w taskrow.Window) ([]taskrow.ModelFileOp, error)
	ImageTransferTasks(w taskrow.Window) ([]taskrow.ImageTransfer, error)
	NetworkTestTasks(w taskrow.Window) ([]taskrow.NetworkTest, error)
	NodeInferenceOccupantsAcrossTenants(nodeID uint) ([]taskrow.Inference, error)
	TaskNodeRefs(ids []uint) (map[uint]taskrow.NodeRef, error)
}

// SortRows orders one provider's rows by At newest first, then by ID
// descending (numerically when numeric), and keeps at most limit+1.
func SortRows(rows []Row, limit int, numeric bool) []Row {
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].At.Equal(rows[j].At) {
			return rows[i].At.After(rows[j].At)
		}
		a, b := rows[i].Task.ID, rows[j].Task.ID
		if numeric {
			x, _ := strconv.ParseUint(a, 10, 64)
			y, _ := strconv.ParseUint(b, 10, 64)
			return x > y
		}
		return a > b
	})
	if len(rows) > limit+1 {
		rows = rows[:limit+1]
	}
	return rows
}

// StateWord is what one of an owner's states is to the task center: its
// phase, its outcome when it is an ended state, and its label.
type StateWord struct {
	Phase, Outcome string
	Label          dto.LabelText
}

// Word is a StateWord labelled en and zh.
func Word(phase, outcome, en, zh string) StateWord {
	return StateWord{Phase: phase, Outcome: outcome, Label: Label(en, zh)}
}

// StateWords is an owner's state table, written beside the owner.
type StateWords map[string]StateWord

// PhaseOf is a state's phase.
func (w StateWords) PhaseOf(state string) string { return w[state].Phase }

// Split is the owner's states in progress and ended.
func (w StateWords) Split() (active, ended []string) {
	for s, v := range w {
		if v.Phase == dto.TaskPhaseEnded {
			ended = append(ended, s)
		} else {
			active = append(active, s)
		}
	}
	slices.Sort(active)
	slices.Sort(ended)
	return active, ended
}

// Apply fills t's phase, outcome and labels from state; an ended task
// ended at end. A state the table lacks reads as running, labelled as is.
func (w StateWords) Apply(t *dto.Task, state string, end *time.Time) {
	v, ok := w[state]
	if !ok {
		v = StateWord{Phase: dto.TaskPhaseRunning, Label: Label(state, state)}
	}
	t.StateRaw, t.StateLabel, t.Phase = state, v.Label, v.Phase
	if v.Phase == dto.TaskPhaseEnded {
		Ended(t, v.Outcome, end)
	}
}

// Benchmark runs ---------------------------------------------------------

var benchmarkStates = StateWords{
	"":         Word(dto.TaskPhasePending, "", "Pending", "等待中"),
	"pending":  Word(dto.TaskPhasePending, "", "Pending", "等待中"),
	"running":  Word(dto.TaskPhaseRunning, "", "Running", "运行中"),
	"done":     Word(dto.TaskPhaseEnded, dto.TaskOutcomeSucceeded, "Done", "已完成"),
	"failed":   Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Failed", "失败"),
	"canceled": Word(dto.TaskPhaseEnded, dto.TaskOutcomeCanceled, "Canceled", "已取消"),
}

// BenchmarkProvider lists evaluation runs. Evaluation runs are not owned
// per user: everyone signed in sees every run, as the evaluations page does.
type BenchmarkProvider struct{ Store StoreRows }

func (BenchmarkProvider) Kind() string         { return "benchmark_run" }
func (BenchmarkProvider) Label() dto.LabelText { return Label("Evaluation run", "评测运行") }
func (BenchmarkProvider) Category() string     { return dto.TaskCategorySubmitted }
func (BenchmarkProvider) Visible(Caller) bool  { return true }
func (p BenchmarkProvider) List(_ context.Context, q Query) ([]Row, error) {
	active, ended := benchmarkStates.Split()
	w := q.Window(p.Kind(), active, ended, benchmarkStates.PhaseOf)
	w.UserID = 0
	nodeUUID := ""
	if q.NodeID != 0 {
		refs, err := p.Store.TaskNodeRefs([]uint{q.NodeID})
		if err != nil {
			return nil, err
		}
		nodeUUID = refs[q.NodeID].UUID
		w.NodeID = 0
	}
	runs, err := p.Store.BenchmarkTasksAcrossTenants(w, nodeUUID)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(runs))
	for _, r := range runs {
		id := strconv.FormatUint(uint64(r.ID), 10)
		t := dto.Task{
			Kind: p.Kind(), KindLabel: p.Label(), ID: id, Title: r.Name,
			Link: "/evaluations/" + id, CreatedAt: r.CreatedAt.UTC(), StartedAt: UTC(r.StartedAt),
		}
		if t.Title == "" {
			t.Title = r.Model
		}
		if r.DeploymentID != 0 {
			t.Parent = &dto.TaskRef{Kind: "deployment", ID: strconv.FormatUint(uint64(r.DeploymentID), 10), Name: r.Deployment}
		}
		benchmarkStates.Apply(&t, r.State, r.EndedAt)
		var status proto.BenchmarkStatus
		if r.Progress != "" && json.Unmarshal([]byte(r.Progress), &status) == nil {
			if t.Phase != dto.TaskPhaseEnded && status.PointTotal > 0 {
				t.Progress = &dto.TaskProgress{Done: int64(status.PointIndex), Total: int64(status.PointTotal), Unit: "points"}
			}
			if r.State == "failed" && status.Code != "" {
				t.Failure = &dto.TaskFailure{Code: proto.NormalizeCode(status.Code), Params: stringParams(status.Params), Message: r.Error}
			}
		}
		if r.State == "failed" && t.Failure == nil && r.Error != "" {
			t.Failure = &dto.TaskFailure{Code: "", Params: map[string]string{}, Message: r.Error}
		}
		t.Actions = []string{dto.TaskActionOpen}
		if t.Phase == dto.TaskPhaseEnded {
			t.Actions = append(t.Actions, dto.TaskActionDelete)
		} else {
			t.Actions = append(t.Actions, dto.TaskActionCancel)
		}
		row := Row{Task: t, At: r.CreatedAt}
		if r.LoadOrigin != "" && r.LoadOrigin != "server" {
			row.Task.NodeUUID = r.LoadOrigin
		}
		rows = append(rows, row)
	}
	return SortRows(rows, q.Limit, true), nil
}

func stringParams(in map[string]any) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = fmt.Sprint(v)
	}
	return out
}

// Model file operations ---------------------------------------------------

var modelFileStates = StateWords{
	proto.MFPending:          Word(dto.TaskPhasePending, "", "Waiting", "等待中"),
	proto.MFDownloading:      Word(dto.TaskPhaseRunning, "", "Downloading", "下载中"),
	proto.MFSyncing:          Word(dto.TaskPhaseRunning, "", "Syncing", "同步中"),
	proto.MFFailed:           Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Failed", "失败"),
	proto.MFInsufficientDisk: Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Not enough disk space", "磁盘空间不足"),
	proto.MFCanceled:         Word(dto.TaskPhaseEnded, dto.TaskOutcomeCanceled, "Canceled", "已取消"),
}

var acquisitionWords = map[string]dto.LabelText{
	"download": Label("download", "下载"),
	"peer":     Label("sync from a node", "节点间同步"),
	"copy":     Label("copy", "复制"),
}

// ModelFileProvider lists model downloads, syncs and copies in progress and
// those that failed or were canceled. A model file records no end: its last
// change orders the list, and a file that is present is presence, not a
// task, so a finished fetch is not listed.
type ModelFileProvider struct{ Store StoreRows }

func (ModelFileProvider) Kind() string          { return "model_file" }
func (ModelFileProvider) Label() dto.LabelText  { return Label("Model transfer", "模型传输") }
func (ModelFileProvider) Category() string      { return dto.TaskCategorySystem }
func (ModelFileProvider) Visible(c Caller) bool { return c.Admin }
func (p ModelFileProvider) List(_ context.Context, q Query) ([]Row, error) {
	active, ended := modelFileStates.Split()
	files, err := p.Store.ModelFileTasks(q.Window(p.Kind(), active, ended, modelFileStates.PhaseOf))
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(files))
	for _, f := range files {
		id := strconv.FormatUint(uint64(f.ID), 10)
		model := strconv.FormatUint(uint64(f.ModelID), 10)
		title := f.Model
		if a, ok := acquisitionWords[f.Acquisition]; ok {
			title = f.Model + " · " + a.EN
		}
		t := dto.Task{
			Kind: p.Kind(), KindLabel: p.Label(), ID: id, Title: title,
			Link:      "/models?" + url.Values{"detail": {model}}.Encode(),
			Parent:    &dto.TaskRef{Kind: "model", ID: model, Name: f.Model},
			CreatedAt: f.CreatedAt.UTC(),
		}
		updated := f.UpdatedAt
		modelFileStates.Apply(&t, f.State, &updated)
		if f.SizeBytes > 0 && t.Phase != dto.TaskPhaseEnded {
			t.Progress = &dto.TaskProgress{Done: f.DoneBytes, Total: f.SizeBytes, Unit: "bytes"}
		}
		if t.Outcome != nil && *t.Outcome == dto.TaskOutcomeFailed {
			t.Failure = &dto.TaskFailure{Code: f.Code, Params: map[string]string{}, Message: f.Message}
		}
		t.Actions = []string{dto.TaskActionOpen}
		rows = append(rows, Row{Task: t, At: f.UpdatedAt, NodeID: f.NodeID})
	}
	return SortRows(rows, q.Limit, true), nil
}

// Image transfers ---------------------------------------------------------

var imageTransferStates = StateWords{
	"pulling": Word(dto.TaskPhaseRunning, "", "Pulling", "拉取中"),
	"syncing": Word(dto.TaskPhaseRunning, "", "Syncing", "同步中"),
	"failed":  Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Failed", "失败"),
}

// ImageTransferProvider lists image pulls and node-to-node transfers in
// progress and those that failed; like model files, an image on a node
// records no end, so its last change orders the list.
type ImageTransferProvider struct{ Store StoreRows }

func (ImageTransferProvider) Kind() string          { return "image_transfer" }
func (ImageTransferProvider) Label() dto.LabelText  { return Label("Image transfer", "镜像传输") }
func (ImageTransferProvider) Category() string      { return dto.TaskCategorySystem }
func (ImageTransferProvider) Visible(c Caller) bool { return c.Admin }
func (p ImageTransferProvider) List(_ context.Context, q Query) ([]Row, error) {
	active, ended := imageTransferStates.Split()
	list, err := p.Store.ImageTransferTasks(q.Window(p.Kind(), active, ended, imageTransferStates.PhaseOf))
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(list))
	for _, x := range list {
		version := strconv.FormatUint(uint64(x.ImageVersionID), 10)
		t := dto.Task{
			Kind: p.Kind(), KindLabel: p.Label(), ID: strconv.FormatUint(uint64(x.ID), 10), Title: x.Ref,
			Link:      "/images?" + url.Values{"series": {strconv.FormatUint(uint64(x.SeriesID), 10)}, "version": {version}}.Encode(),
			Parent:    &dto.TaskRef{Kind: "image", ID: version, Name: x.Ref},
			CreatedAt: x.CreatedAt.UTC(),
		}
		updated := x.UpdatedAt
		imageTransferStates.Apply(&t, x.State, &updated)
		if x.SizeBytes > 0 && t.Phase != dto.TaskPhaseEnded {
			t.Progress = &dto.TaskProgress{Done: x.DoneBytes, Total: x.SizeBytes, Unit: "bytes"}
		}
		t.Actions = []string{dto.TaskActionOpen}
		if t.Phase == dto.TaskPhaseEnded {
			t.Failure = &dto.TaskFailure{Code: x.Code, Params: map[string]string{}, Message: x.Message}
		} else {
			t.Actions = append(t.Actions, dto.TaskActionCancel)
		}
		rows = append(rows, Row{Task: t, At: x.UpdatedAt, NodeID: x.NodeID})
	}
	return SortRows(rows, q.Limit, true), nil
}

// Network tests -----------------------------------------------------------

var networkTestStates = StateWords{
	"running":     Word(dto.TaskPhaseRunning, "", "Running", "测试中"),
	"done":        Word(dto.TaskPhaseEnded, dto.TaskOutcomeSucceeded, "Done", "已完成"),
	"interrupted": Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Interrupted", "已中断"),
}

// NetworkTestProvider lists network tests; a finished test's verdict is
// whether every pair of nodes passed.
type NetworkTestProvider struct{ Store StoreRows }

func (NetworkTestProvider) Kind() string          { return "network_test" }
func (NetworkTestProvider) Label() dto.LabelText  { return Label("Network test", "网络测试") }
func (NetworkTestProvider) Category() string      { return dto.TaskCategorySystem }
func (NetworkTestProvider) Visible(c Caller) bool { return c.Admin }
func (p NetworkTestProvider) List(_ context.Context, q Query) ([]Row, error) {
	active, ended := networkTestStates.Split()
	runs, err := p.Store.NetworkTestTasks(q.Window(p.Kind(), active, ended, networkTestStates.PhaseOf))
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, len(runs))
	for _, r := range runs {
		network := r.Network
		if r.NetworkID == 0 {
			network = "management"
		}
		t := dto.Task{
			Kind: p.Kind(), KindLabel: p.Label(), ID: strconv.FormatUint(uint64(r.ID), 10), Title: network,
			Link:      fmt.Sprintf("/networks?network=%d&tab=test", r.NetworkID),
			Parent:    &dto.TaskRef{Kind: "network", ID: strconv.FormatUint(uint64(r.NetworkID), 10), Name: network},
			CreatedAt: r.StartedAt.UTC(), StartedAt: UTC(&r.StartedAt),
		}
		networkTestStates.Apply(&t, r.Status, r.FinishedAt)
		if r.PairCount > 0 {
			t.Progress = &dto.TaskProgress{Done: int64(r.PassedCount), Total: int64(r.PairCount), Unit: "pairs"}
		}
		if r.Status == "done" && r.PairCount > 0 {
			verdict := "pass"
			if r.PassedCount < r.PairCount {
				verdict = "fail"
			}
			t.Result = &dto.TaskResult{Verdict: verdict, Headline: &dto.TaskResultHeadline{
				Label: Label("Pairs passed", "通过的节点对"), Value: float64(r.PassedCount), Unit: "/" + strconv.Itoa(r.PairCount),
			}}
		}
		t.Actions = []string{dto.TaskActionOpen}
		rows = append(rows, Row{Task: t, At: r.StartedAt})
	}
	return SortRows(rows, q.Limit, true), nil
}

// Inference instances on a node -------------------------------------------

// InferenceOccupants lists the inference instances placed on a node.
type InferenceOccupants struct{ Store StoreRows }

func (InferenceOccupants) OccupantKind() string { return "inference_instance" }

// Visible: inference instances show to everyone who sees the node.
func (InferenceOccupants) Visible(Caller) bool { return true }
func (o InferenceOccupants) NodeOccupants(_ context.Context, nodeID uint) ([]dto.NodeOccupant, error) {
	list, err := o.Store.NodeInferenceOccupantsAcrossTenants(nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]dto.NodeOccupant, 0, len(list))
	for _, in := range list {
		dep := strconv.FormatUint(uint64(in.DeploymentID), 10)
		short := in.UUID
		if len(short) > 8 {
			short = short[:8]
		}
		item := dto.NodeOccupant{
			Kind: "inference_instance", ID: in.UUID, Name: in.Deployment + " · " + short,
			Link:   "/deployments?" + url.Values{"deployment": {dep}}.Encode(),
			Parent: &dto.TaskRef{Kind: "deployment", ID: dep, Name: in.Deployment},
			Cards:  in.GPUIndexes, State: in.State, StateLabel: Label(in.State, in.State), StartedAt: in.StartedAt,
		}
		if in.Port > 0 {
			item.Ports = []int{in.Port}
		}
		out = append(out, item)
	}
	return out, nil
}
