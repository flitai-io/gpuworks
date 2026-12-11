package store

import (
	"reflect"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// The task windows of the owners whose rows are plain store rows: what each
// filter keeps, what names a page resolves and how a row is worded.

func tcSetTime(t *testing.T, st *Store, table, column string, id any, at time.Time) {
	t.Helper()
	if err := st.DB().Exec("UPDATE "+table+" SET "+column+" = ? WHERE id = ?", at, id).Error; err != nil {
		t.Fatal(err)
	}
}

func tcWindow(since time.Time, active, ended []string) taskrow.Window {
	return taskrow.Window{ActiveStates: active, EndedStates: ended, Since: since}
}

func tcSameStrings(t *testing.T, what string, got, want []string) {
	t.Helper()
	tcCheck(t, what, got, want)
}

// Batches: a user keeps their own, a node keeps none (batches run on no
// node), Text matches the ID and its wildcards literally.
func TestTaskWindowBatchesFilterByUserNodeAndText(t *testing.T) {
	st := newTestStore(t)
	base := tcBase()
	for _, r := range []struct {
		id     string
		user   uint
		status string
		age    time.Duration
	}{
		{"batch_a%b", 1, "in_progress", time.Hour},
		{"batch_axb", 2, "completed", 2 * time.Hour},
		{"batch_c_d", 1, "failed", 3 * time.Hour},
		{"batch_cxd", 1, "completed", 5 * time.Hour},
		{"batch_old", 1, "completed", 10 * 24 * time.Hour},
		{`batch_e\f`, 3, "cancelled", 4 * time.Hour},
	} {
		b := newBatchRow(r.id, r.user, base.Add(-r.age))
		b.Status = r.status
		if err := st.InTenant(DefaultTenantID).CreateBatch(b, nil); err != nil {
			t.Fatal(err)
		}
	}
	ended := []string{"completed", "failed", "cancelled"}
	w := tcWindow(base.Add(-7*24*time.Hour), []string{"in_progress"}, ended)
	ids := func(w taskrow.Window) []string {
		t.Helper()
		rows, err := st.BatchTasksAcrossTenants(w)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := tcIDs(rows, nil, func(b Batch) string { return b.ID })
		return out
	}
	tcSameStrings(t, "an administrator's window", ids(w), []string{"batch_a%b", "batch_axb", "batch_c_d", `batch_e\f`, "batch_cxd"})
	w.UserID = 1
	tcSameStrings(t, "user 1's", ids(w), []string{"batch_a%b", "batch_c_d", "batch_cxd"})
	w.UserID = 2
	tcSameStrings(t, "user 2's", ids(w), []string{"batch_axb"})
	w.UserID = 99
	tcSameStrings(t, "a user without batches", ids(w), nil)
	w.UserID = 0
	w.NodeID = 3
	tcSameStrings(t, "a node's", ids(w), nil)
	w.NodeID = 0
	for text, want := range map[string][]string{
		"%":        {"batch_a%b"},
		"a%b":      {"batch_a%b"},
		"c_d":      {"batch_c_d"},
		`\`:        {`batch_e\f`},
		"batch_a":  {"batch_a%b", "batch_axb"},
		"batch_cx": {"batch_cxd"},
	} {
		w.Text = text
		tcSameStrings(t, "text "+strconv.Quote(text), ids(w), want)
	}
	w.Text, w.UserID = "batch_", 1
	tcSameStrings(t, "text and user together", ids(w), []string{"batch_a%b", "batch_c_d", "batch_cxd"})
}

// Benchmark runs: a node keeps the runs whose load comes from it (the
// provider passes its UUID), Text matches the name or the model, the
// deployment's name is read for the page, and the latest report is kept
// only for runs in progress or failed.
func TestTaskWindowBenchmarkRunsFilterAndName(t *testing.T) {
	st := newTestStore(t)
	base := tcBase()
	dep := &Deployment{TenantID: DefaultTenantID, Name: "qwen-chat"}
	tcCreate(t, st, dep)
	report := string(mustJSON(proto.BenchmarkStatus{PointIndex: 2, PointTotal: 5}))
	mk := func(name, model, origin, state, errText string, age time.Duration, deployment uint) uint {
		t.Helper()
		run, err := st.InTenant(DefaultTenantID).CreateBenchmarkRun(&BenchmarkRun{TenantID: DefaultTenantID, Name: name, Model: model, LoadOrigin: origin, State: state, Error: errText,
			Progress: report, DeploymentID: deployment, CreatedAt: base.Add(-age), UpdatedAt: base.Add(-age)}, BenchmarkConflictStart)
		if err != nil {
			t.Fatal(err)
		}
		return run.ID
	}
	running := mk("alpha", "m_1", "node-uuid-1", "running", "", time.Hour, dep.ID)
	done := mk("beta", "q%1", "server", "done", "", 2*time.Hour, 0)
	failed := mk("gamma", "m2", "node-uuid-1", "failed", "boom", 3*time.Hour, dep.ID)
	pending := mk("", "mx", "", "pending", "", 30*time.Minute, 0)
	old := mk("delta", "m3", "server", "done", "", 9*24*time.Hour, 0)
	w := tcWindow(base.Add(-7*24*time.Hour), []string{"pending", "running"}, []string{"done", "failed", "canceled"})
	read := func(w taskrow.Window, node string) []taskrow.Benchmark {
		t.Helper()
		rows, err := st.BenchmarkTasksAcrossTenants(w, node)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	ids := func(rows []taskrow.Benchmark) []uint {
		out := make([]uint, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	all := read(w, "")
	if got, want := ids(all), []uint{pending, running, done, failed}; !reflect.DeepEqual(got, want) {
		t.Fatalf("window = %v, want %v (r%d is older than the window)", got, want, old)
	}
	byID := map[uint]taskrow.Benchmark{}
	for _, r := range all {
		byID[r.ID] = r
	}
	if r := byID[running]; r.Deployment != "qwen-chat" || r.DeploymentID != dep.ID || r.Name != "alpha" || r.Model != "m_1" || r.LoadOrigin != "node-uuid-1" ||
		!r.CreatedAt.Equal(base.Add(-time.Hour)) {
		t.Errorf("running run = %+v", r)
	}
	if r := byID[failed]; r.Error != "boom" || r.Deployment != "qwen-chat" {
		t.Errorf("failed run = %+v", r)
	}
	// The report: kept for pending, running and failed, left out of a done
	// run's row.
	for id, wantReport := range map[uint]bool{running: true, failed: true, pending: true, done: false} {
		if got := byID[id].Progress != ""; got != wantReport {
			t.Errorf("run %d progress %q, kept = %v, want %v", id, byID[id].Progress, got, wantReport)
		}
	}
	if p := byID[running].Progress; p != report {
		t.Errorf("progress = %q, want the stored report %q", p, report)
	}
	if got := ids(read(w, "node-uuid-1")); !reflect.DeepEqual(got, []uint{running, failed}) {
		t.Errorf("node-uuid-1's = %v", got)
	}
	if got := ids(read(w, "node-uuid-2")); len(got) != 0 {
		t.Errorf("another node's = %v", got)
	}
	// The window's own NodeID is not what a benchmark filters by.
	w.NodeID = 42
	if got := ids(read(w, "")); len(got) != 4 {
		t.Errorf("a window node id changed the runs: %v", got)
	}
	w.NodeID = 0
	for text, want := range map[string][]uint{
		"%":     {done},
		"_":     {running},
		"alp":   {running},
		"mx":    {pending},
		"m_1":   {running},
		"q%1":   {done},
		"gamma": {failed},
		"zzz":   nil,
	} {
		w.Text = text
		if got := ids(read(w, "")); !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
			t.Errorf("text %q = %v, want %v", text, got, want)
		}
	}
}

// Model files: only the fetches in progress and those that failed or were
// canceled are tasks (a present file is presence), ordered by their last
// change; a shared row with no node reads on the node that writes it; the
// done bytes are the larger of the two counters; names are the model's.
func TestTaskWindowModelFilesNameTheirModelsAndNodes(t *testing.T) {
	st := newTestStore(t)
	base := tcBase()
	for _, m := range []Model{
		{ID: 1, Source: "huggingface", SourceID: "Qwen/Qwen7B", Name: "Qwen 7B"},
		{ID: 2, Source: "huggingface", SourceID: "org/raw_name"},
		{ID: 3, Source: "local", SourceID: "local/100%model", Name: "100%model"},
	} {
		tcCreate(t, st, &m)
	}
	put := func(f ModelFile, age time.Duration) uint {
		t.Helper()
		got, err := st.UpsertModelFile(&f)
		if err != nil {
			t.Fatal(err)
		}
		tcSetTime(t, st, "model_files", "updated_at", got.ID, base.Add(-age))
		return got.ID
	}
	downloading := put(ModelFile{ModelID: 1, NodeID: 10, Path: "m/1", State: proto.MFDownloading, Acquisition: "download", SizeBytes: 100, Downloaded: 40, TransferredBytes: 60}, time.Minute)
	syncingShared := put(ModelFile{ModelID: 2, StorageID: 5, WriterNodeID: 11, Path: "m/2", State: proto.MFSyncing, Acquisition: "peer", SizeBytes: 50, Downloaded: 70}, 2*time.Minute)
	failed := put(ModelFile{ModelID: 3, NodeID: 10, Path: "m/3", State: proto.MFFailed, TransferErrorCode: "MODEL_DOWNLOAD_FAILED", Message: "no route"}, time.Hour)
	_ = put(ModelFile{ModelID: 1, NodeID: 12, Path: "m/1b", State: proto.MFPresent}, time.Minute)
	canceled := put(ModelFile{ModelID: 2, NodeID: 10, Path: "m/2b", State: proto.MFCanceled}, 2*time.Hour)
	_ = put(ModelFile{ModelID: 3, NodeID: 11, Path: "m/3b", State: proto.MFCanceled}, 10*24*time.Hour)
	disk := put(ModelFile{ModelID: 1, NodeID: 11, Path: "m/1c", State: proto.MFInsufficientDisk, Message: "full"}, 3*time.Hour)
	pending := put(ModelFile{ModelID: 3, NodeID: 13, Path: "m/3c", State: proto.MFPending}, 30*24*time.Hour)

	w := tcWindow(base.Add(-7*24*time.Hour), ModelFileOpActive, ModelFileOpEnded)
	read := func(w taskrow.Window) []taskrow.ModelFileOp {
		t.Helper()
		rows, err := st.ModelFileTasks(w)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	ids := func(rows []taskrow.ModelFileOp) []uint {
		out := make([]uint, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	rows := read(w)
	if got, want := ids(rows), []uint{downloading, syncingShared, pending, failed, canceled, disk}; !reflect.DeepEqual(got, want) {
		t.Fatalf("window = %v, want %v", got, want)
	}
	byID := map[uint]taskrow.ModelFileOp{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if r := byID[downloading]; r.Model != "Qwen 7B" || r.ModelID != 1 || r.NodeID != 10 || r.DoneBytes != 60 || r.SizeBytes != 100 || r.Acquisition != "download" ||
		!r.UpdatedAt.Equal(base.Add(-time.Minute)) {
		t.Errorf("downloading = %+v", r)
	}
	if r := byID[syncingShared]; r.Model != "org/raw_name" || r.NodeID != 11 || r.StorageID != 5 || r.DoneBytes != 70 {
		t.Errorf("a shared row = %+v (a nameless model reads by its source, the node is its writer)", r)
	}
	if r := byID[failed]; r.Code != "MODEL_DOWNLOAD_FAILED" || r.Message != "no route" || r.Model != "100%model" {
		t.Errorf("failed = %+v", r)
	}
	// Node: its own rows, and the shared rows it writes.
	w.NodeID = 11
	if got, want := ids(read(w)), []uint{syncingShared, disk}; !reflect.DeepEqual(got, want) {
		t.Errorf("node 11 = %v, want %v", got, want)
	}
	w.NodeID = 10
	if got, want := ids(read(w)), []uint{downloading, failed, canceled}; !reflect.DeepEqual(got, want) {
		t.Errorf("node 10 = %v, want %v", got, want)
	}
	w.NodeID = 0
	// Text: the model's name or its source, wildcards literal.
	for text, want := range map[string][]uint{
		"%":      {pending, failed},
		"_":      {syncingShared, canceled},
		"qwen":   {downloading, disk},
		"7B":     {downloading, disk},
		"raw_n":  {syncingShared, canceled},
		"raw_x":  nil,
		"100%mo": {pending, failed},
	} {
		w.Text = text
		if got := ids(read(w)); !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
			t.Errorf("text %q = %v, want %v", text, got, want)
		}
	}
}

// Image transfers: a node keeps its rows, Text matches the image's
// reference, and each row names its image and series.
func TestTaskWindowImageTransfersNameTheirImages(t *testing.T) {
	st := newTestStore(t)
	base := tcBase()
	for _, im := range []Image{
		{ID: 1, SeriesID: 7, ImageRef: "reg.example/team/cuda_vllm:1"},
		{ID: 2, SeriesID: 8, ImageRef: "reg.example/team/cudaxvllm:1"},
		{ID: 3, SeriesID: 9, ImageRef: "reg.example/100%/sglang:2"},
	} {
		tcCreate(t, st, &im)
	}
	node := func(id, version, nodeID uint, state string, age time.Duration, size, done int64) {
		t.Helper()
		at := base.Add(-age)
		tcCreate(t, st, &ImageNode{ID: id, ImageVersionID: version, NodeID: nodeID, State: state, SizeBytes: size, TransferredBytes: done,
			Source: "peer", TransferErrorCode: "IMAGE_PULL_FAILED", Message: "m", CreatedAt: at.Add(-time.Minute), UpdatedAt: at})
	}
	node(1, 1, 10, ImageStatePulling, time.Minute, 1000, 250)
	node(2, 2, 11, ImageStateSyncing, 40*24*time.Hour, 0, 0)
	node(3, 3, 10, ImageStateFailed, time.Hour, 0, 0)
	node(4, 1, 11, ImageStatePresent, time.Minute, 0, 0)
	node(5, 2, 10, ImageStateFailed, 9*24*time.Hour, 0, 0)
	node(6, 1, 12, ImageStateAbsent, time.Minute, 0, 0)
	w := tcWindow(base.Add(-7*24*time.Hour), ImageTransferActive, ImageTransferEnded)
	read := func(w taskrow.Window) []taskrow.ImageTransfer {
		t.Helper()
		rows, err := st.ImageTransferTasks(w)
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}
	ids := func(rows []taskrow.ImageTransfer) []uint {
		out := make([]uint, 0, len(rows))
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	rows := read(w)
	if got, want := ids(rows), []uint{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("window = %v, want %v", got, want)
	}
	if r := rows[0]; r.Ref != "reg.example/team/cuda_vllm:1" || r.SeriesID != 7 || r.ImageVersionID != 1 || r.NodeID != 10 || r.SizeBytes != 1000 || r.DoneBytes != 250 ||
		r.Source != "peer" || r.State != ImageStatePulling || !r.UpdatedAt.Equal(base.Add(-time.Minute)) {
		t.Errorf("pulling = %+v", r)
	}
	if r := rows[2]; r.Code != "IMAGE_PULL_FAILED" || r.Message != "m" || r.State != ImageStateFailed {
		t.Errorf("failed = %+v", r)
	}
	w.NodeID = 10
	if got, want := ids(read(w)), []uint{1, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("node 10 = %v, want %v", got, want)
	}
	w.NodeID = 0
	for text, want := range map[string][]uint{"%": {3}, "_": {1}, "cuda": {1, 2}, "cuda_v": {1}, "sglang:2": {3}, "none": nil} {
		w.Text = text
		if got := ids(read(w)); !reflect.DeepEqual(got, want) && !(len(got) == 0 && len(want) == 0) {
			t.Errorf("text %q = %v, want %v", text, got, want)
		}
	}
}

// Network tests: the network's name is read for the page (the management
// network, 0, has none), a run still running after the stale limit reads
// as interrupted, a node filter reads none, and Text is not a filter.
func TestTaskWindowNetworkTestsNameTheirNetworks(t *testing.T) {
	st := newTestStore(t)
	base := tcBase()
	net := &Network{Name: "rdma-a", Type: "host_rdma"}
	tcCreate(t, st, net)
	started, err := st.StartNetworkTestRun(&NetworkTestRun{NetworkID: net.ID, Kind: "tcp"})
	if err != nil {
		t.Fatal(err)
	}
	tcSetTime(t, st, "network_test_runs", "started_at", started.ID, base.Add(-10*time.Minute))
	mgmt, err := st.StartNetworkTestRun(&NetworkTestRun{Kind: "rdma_tool"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.FinishNetworkTestRun(mgmt.ID, "[]", 6, 4); err != nil {
		t.Fatal(err)
	}
	tcSetTime(t, st, "network_test_runs", "started_at", mgmt.ID, base.Add(-time.Hour))
	// A run the server lost by restarting: still "running" long after the
	// stale limit.
	tcCreate(t, st, &NetworkTestRun{ID: 50, NetworkID: net.ID, Status: NetworkTestRunning, Kind: "tcp", StartedAt: base.Add(-3 * time.Hour)})
	tcCreate(t, st, &NetworkTestRun{ID: 51, NetworkID: net.ID, Status: NetworkTestInterrupted, Kind: "tcp", StartedAt: base.Add(-9 * 24 * time.Hour)})
	w := tcWindow(base.Add(-7*24*time.Hour), []string{NetworkTestRunning}, []string{NetworkTestDone, NetworkTestInterrupted})
	rows, err := st.NetworkTestTasks(w)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("rows = %+v", rows)
	}
	byID := map[uint]taskrow.NetworkTest{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	if r := byID[started.ID]; r.Network != "rdma-a" || r.NetworkID != net.ID || r.Status != NetworkTestRunning || r.Kind != "tcp" || r.FinishedAt != nil ||
		!r.StartedAt.Equal(base.Add(-10*time.Minute)) {
		t.Errorf("running test = %+v", r)
	}
	if r := byID[mgmt.ID]; r.Network != "" || r.NetworkID != 0 || r.Status != NetworkTestDone || r.PairCount != 6 || r.PassedCount != 4 || r.FinishedAt == nil || r.Kind != "rdma_tool" {
		t.Errorf("management test = %+v", r)
	}
	if r := byID[50]; r.Status != NetworkTestInterrupted {
		t.Errorf("a test running for 3 hours reads %q, want it interrupted", r.Status)
	}
	// The read does not rewrite what the row says.
	var stored NetworkTestRun
	if err := st.DB().First(&stored, 50).Error; err != nil || stored.Status != NetworkTestRunning {
		t.Errorf("stored row = %+v %v", stored, err)
	}
	w.NodeID = 3
	if rows, err := st.NetworkTestTasks(w); err != nil || len(rows) != 0 {
		t.Errorf("a node's = %v %v", rows, err)
	}
	w.NodeID, w.Text = 0, "no-such-network"
	if rows, err := st.NetworkTestTasks(w); err != nil || len(rows) != 3 {
		t.Errorf("text is not a filter of network tests: %v %v", rows, err)
	}
}
