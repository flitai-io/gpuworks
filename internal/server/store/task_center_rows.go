package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// Each owner's task window (task_center.go). Names a page shows (a run's
// deployment, a file's model, a transfer's image, a test's network) are
// read for the whole page in one query each, never per row.

var (
	jobRunTaskCols    = taskCols{time: "created_at", id: "id", state: "state", loc: time.UTC}
	batchTaskCols     = taskCols{time: "created_at", id: "id", state: "status", loc: time.UTC}
	benchmarkTaskCols = taskCols{time: "created_at", id: "id", state: "state", loc: time.UTC, numericID: true}
	netTestTaskCols   = taskCols{time: "started_at", id: "id", state: "status", loc: time.UTC, numericID: true}
	modelFileTaskCols = taskCols{time: "updated_at", id: "id", state: "state", loc: time.UTC, numericID: true, endedByState: true}
	imageNodeTaskCols = taskCols{time: "updated_at", id: "id", state: "state", loc: time.UTC, numericID: true, endedByState: true}
)

// AppJobRunTasks is the window's job runs with their ranks and cards (no
// parameters). NodeID keeps the runs with a rank on that node; Text those
// whose app or job contains it.
func (s *Store) AppJobRunTasks(w taskrow.Window) ([]approw.JobRun, error) {
	base := func() *gorm.DB {
		q := s.reader().Model(&AppJobRun{})
		if w.NodeID != 0 {
			q = q.Where("id IN (SELECT run_id FROM app_job_run_ranks WHERE node_id = ?)", w.NodeID)
		}
		if w.Text != "" {
			p := likeText(w.Text)
			q = q.Where(`(app LIKE ? ESCAPE '\' OR job LIKE ? ESCAPE '\')`, p, p)
		}
		if w.Group != "" {
			q = q.Where("group_name = ?", w.Group)
		}
		return q
	}
	rows, err := taskHalves[AppJobRun](base, jobRunTaskCols, w)
	if err != nil {
		return nil, err
	}
	runs, err := fillJobRunPlaces(s.reader(), rows)
	if err != nil {
		return nil, err
	}
	return runs, attachResults(s.reader(), runs, false)
}

// AppInstanceNames is the names of the app instances of ids, one read by
// primary key; an unknown id is absent.
func (s *Store) AppInstanceNames(ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []AppInstance
	if err := s.reader().Select("id", "name").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		out[r.ID] = r.Name
	}
	return out, nil
}

// fillJobRunPlaces loads the ranks and cards of runs (not their
// parameters): two reads by run ID.
func fillJobRunPlaces(db *gorm.DB, rows []AppJobRun) ([]approw.JobRun, error) {
	out := make([]approw.JobRun, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	ranks, err := jobRunRanks(db, ids)
	if err != nil {
		return nil, err
	}
	var cards []AppJobRunCard
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank, gpu_index").Find(&cards).Error; err != nil {
		return nil, err
	}
	type rankKey struct {
		run  string
		rank int
	}
	byRank := map[rankKey][]int{}
	for _, c := range cards {
		k := rankKey{c.RunID, c.NodeRank}
		byRank[k] = append(byRank[k], c.GPUIndex)
	}
	for _, r := range rows {
		run := jobRunFromRow(r)
		for _, rank := range ranks[r.ID] {
			rank.GPUIndexes = byRank[rankKey{r.ID, rank.Rank}]
			run.Ranks = append(run.Ranks, rank)
		}
		if len(run.Ranks) > 0 {
			run.GPUIndexes = run.Ranks[0].GPUIndexes
		}
		out = append(out, run)
	}
	return out, nil
}

// AppJobRunList is one page of the cluster's job runs, newest first, after
// the run before (its ID; "" for the first page), with their parameters,
// ranks and cards: GET /api/v1/app-job-runs. A filter left empty keeps
// every value. With no instance it walks idx_app_job_runs_created, with one
// idx_app_job_runs_instance (idx_app_job_runs_group for one group); a node
// keeps the runs with a rank there.
func (s *Store) AppJobRunList(f approw.JobRunFilter) ([]approw.JobRun, error) {
	q := s.reader().Model(&AppJobRun{})
	if len(f.Instances) > 0 {
		q = q.Where("instance_id IN ?", f.Instances)
	}
	if len(f.Apps) > 0 {
		q = q.Where("app IN ?", f.Apps)
	}
	if len(f.Jobs) > 0 {
		q = q.Where("job IN ?", f.Jobs)
	}
	if len(f.States) > 0 {
		// +state: the time index orders the page; the state index would
		// read every run of those states and sort them.
		q = q.Where("+state IN ?", f.States)
	}
	if f.Group != "" {
		// With one instance idx_app_job_runs_group orders the page; across
		// instances the time index does and the group is checked on it.
		q = q.Where("group_name = ?", f.Group)
	}
	if f.NodeID != 0 {
		q = q.Where("id IN (SELECT run_id FROM app_job_run_ranks WHERE node_id = ?)", f.NodeID)
	}
	if f.Before != "" {
		var anchor AppJobRun
		err := s.reader().Select("ID", "CreatedAt").Where("id = ?", f.Before).Limit(1).Find(&anchor).Error
		if err != nil {
			return nil, err
		}
		if anchor.ID == "" {
			return nil, errAppRowNotFound
		}
		q = q.Where("(created_at, id) < (?, ?)", anchor.CreatedAt, anchor.ID)
	}
	limit := f.Limit
	if limit <= 0 || limit > 201 {
		limit = 201
	}
	var rows []AppJobRun
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	runs, err := fillJobRuns(s.reader(), rows)
	if err != nil {
		return nil, err
	}
	return runs, attachResults(s.reader(), runs, f.FullResults)
}

// CountActiveAppJobRuns counts the job runs that have not ended by state,
// through the state index: the dashboard's tasks.
func (s *Store) CountActiveAppJobRuns() (map[string]int, error) {
	var rows []struct {
		State string
		N     int
	}
	err := s.reader().Model(&AppJobRun{}).Where("state IN ?", appJobActiveStates).
		Select("state, COUNT(*) AS n").Group("state").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.State] = r.N
	}
	return out, nil
}

// BatchTasksAcrossTenants is the window's batches; UserID keeps one user's. Text keeps
// the batches whose ID contains it. Batches run on no node: a node filter
// reads none.
func (s *Store) BatchTasksAcrossTenants(w taskrow.Window) ([]Batch, error) {
	if w.NodeID != 0 {
		return nil, nil
	}
	base := func() *gorm.DB {
		q := acrossTenants(s.reader()).db.Model(&Batch{})
		if w.UserID != 0 {
			q = q.Where("user_id = ?", w.UserID)
		}
		if w.Text != "" {
			q = q.Where(`id LIKE ? ESCAPE '\'`, likeText(w.Text))
		}
		return q
	}
	return taskHalves[Batch](base, batchTaskCols, w)
}

// BenchmarkTasksAcrossTenants is the window's benchmark runs, with the names of their
// deployments. Text keeps the runs whose name or model contains it; a node
// keeps the runs whose load comes from it. A run's latest report is read
// only for runs in progress or failed (their progress and failure code).
func (s *Store) BenchmarkTasksAcrossTenants(w taskrow.Window, nodeUUID string) ([]taskrow.Benchmark, error) {
	base := func() *gorm.DB {
		q := acrossTenants(s.reader()).db.Model(&BenchmarkRun{}).Select("id, name, state, deployment_id, model, load_origin, error, created_at, started_at, ended_at, " +
			"CASE WHEN state IN ('', 'pending', 'running', 'failed') THEN progress ELSE '' END AS progress")
		if nodeUUID != "" {
			q = q.Where("load_origin = ?", nodeUUID)
		}
		if w.Text != "" {
			p := likeText(w.Text)
			q = q.Where(`(name LIKE ? ESCAPE '\' OR model LIKE ? ESCAPE '\')`, p, p)
		}
		return q
	}
	rows, err := taskHalves[BenchmarkRun](base, benchmarkTaskCols, w)
	if err != nil {
		return nil, err
	}
	var depIDs []uint
	for _, r := range rows {
		if r.DeploymentID != 0 {
			depIDs = append(depIDs, r.DeploymentID)
		}
	}
	names := map[uint]string{}
	if len(depIDs) > 0 {
		var deps []Deployment
		if err := acrossTenants(s.reader()).db.Select("id", "name").Where("id IN ?", depIDs).Find(&deps).Error; err != nil {
			return nil, err
		}
		for _, d := range deps {
			names[d.ID] = d.Name
		}
	}
	out := make([]taskrow.Benchmark, 0, len(rows))
	for _, r := range rows {
		out = append(out, taskrow.Benchmark{
			ID: r.ID, Name: r.Name, State: r.State, DeploymentID: r.DeploymentID, Deployment: names[r.DeploymentID],
			Model: r.Model, LoadOrigin: r.LoadOrigin, Error: r.Error, Progress: r.Progress,
			CreatedAt: r.CreatedAt, StartedAt: r.StartedAt, EndedAt: r.EndedAt,
		})
	}
	return out, nil
}

// modelFileOpStates are the states of a model file being fetched, synced
// or copied, and of one whose fetch failed or was canceled.
var (
	ModelFileOpActive = []string{proto.MFPending, proto.MFDownloading, proto.MFSyncing}
	ModelFileOpEnded  = []string{proto.MFFailed, proto.MFCanceled, proto.MFInsufficientDisk}
)

// ModelFileTasks is the window's model file operations, ordered by their
// last change (a model file records no end), with their models' names.
// Text keeps the files of models whose name contains it.
func (s *Store) ModelFileTasks(w taskrow.Window) ([]taskrow.ModelFileOp, error) {
	base := func() *gorm.DB {
		q := s.reader().Model(&ModelFile{}).Select("id, model_id, storage_id, node_id, writer_node_id, state, acquisition, transfer_error_code, message, size_bytes, downloaded, transferred_bytes, created_at, updated_at")
		if w.NodeID != 0 {
			q = q.Where("(node_id = ? OR (node_id = 0 AND writer_node_id = ?))", w.NodeID, w.NodeID)
		}
		if w.Text != "" {
			q = q.Where(`model_id IN (SELECT id FROM models WHERE name LIKE ? ESCAPE '\' OR source_id LIKE ? ESCAPE '\')`, likeText(w.Text), likeText(w.Text))
		}
		return q
	}
	rows, err := taskHalves[ModelFile](base, modelFileTaskCols, w)
	if err != nil {
		return nil, err
	}
	var modelIDs []uint
	for _, r := range rows {
		modelIDs = append(modelIDs, r.ModelID)
	}
	names := map[uint]string{}
	if len(modelIDs) > 0 {
		var models []Model
		if err := s.reader().Select("id", "name", "source_id").Where("id IN ?", modelIDs).Find(&models).Error; err != nil {
			return nil, err
		}
		for _, m := range models {
			names[m.ID] = m.DisplayName()
		}
	}
	out := make([]taskrow.ModelFileOp, 0, len(rows))
	for _, r := range rows {
		node := r.NodeID
		if node == 0 {
			node = r.WriterNodeID
		}
		done := r.Downloaded
		if r.TransferredBytes > done {
			done = r.TransferredBytes
		}
		out = append(out, taskrow.ModelFileOp{
			ID: r.ID, ModelID: r.ModelID, Model: names[r.ModelID], NodeID: node, StorageID: r.StorageID,
			State: r.State, Acquisition: r.Acquisition, Code: r.TransferErrorCode, Message: r.Message,
			SizeBytes: r.SizeBytes, DoneBytes: done, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// Image transfer states: pulled or synced now, and failed.
var (
	ImageTransferActive = []string{ImageStatePulling, ImageStateSyncing}
	ImageTransferEnded  = []string{ImageStateFailed}
)

// ImageTransferTasks is the window's image pulls and transfers, ordered by
// their last change, with their images' references and series. Text keeps
// the images whose reference contains it.
func (s *Store) ImageTransferTasks(w taskrow.Window) ([]taskrow.ImageTransfer, error) {
	base := func() *gorm.DB {
		q := s.reader().Model(&ImageNode{}).Select("id, image_version_id, node_id, state, source, transfer_error_code, message, size_bytes, transferred_bytes, created_at, updated_at")
		if w.NodeID != 0 {
			q = q.Where("node_id = ?", w.NodeID)
		}
		if w.Text != "" {
			q = q.Where(`image_version_id IN (SELECT id FROM image_versions WHERE image_ref LIKE ? ESCAPE '\')`, likeText(w.Text))
		}
		return q
	}
	rows, err := taskHalves[ImageNode](base, imageNodeTaskCols, w)
	if err != nil {
		return nil, err
	}
	var versionIDs []uint
	for _, r := range rows {
		versionIDs = append(versionIDs, r.ImageVersionID)
	}
	images := map[uint]Image{}
	if len(versionIDs) > 0 {
		var list []Image
		if err := s.reader().Select("id", "series_id", "image_ref").Where("id IN ?", versionIDs).Find(&list).Error; err != nil {
			return nil, err
		}
		for _, im := range list {
			images[im.ID] = im
		}
	}
	out := make([]taskrow.ImageTransfer, 0, len(rows))
	for _, r := range rows {
		im := images[r.ImageVersionID]
		out = append(out, taskrow.ImageTransfer{
			ID: r.ID, ImageVersionID: r.ImageVersionID, SeriesID: im.SeriesID, Ref: im.ImageRef, NodeID: r.NodeID,
			State: r.State, Source: r.Source, Code: r.TransferErrorCode, Message: r.Message,
			SizeBytes: r.SizeBytes, DoneBytes: r.TransferredBytes, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// NetworkTestTasks is the window's network test runs without their pairs,
// with their networks' names (the management network is 0 and unnamed).
func (s *Store) NetworkTestTasks(w taskrow.Window) ([]taskrow.NetworkTest, error) {
	if w.NodeID != 0 {
		return nil, nil
	}
	base := func() *gorm.DB {
		return s.reader().Model(&NetworkTestRun{}).Select("id, network_id, status, kind, pair_count, passed_count, started_at, finished_at")
	}
	rows, err := taskHalves[NetworkTestRun](base, netTestTaskCols, w)
	if err != nil {
		return nil, err
	}
	var netIDs []uint
	for _, r := range rows {
		if r.NetworkID != 0 {
			netIDs = append(netIDs, r.NetworkID)
		}
	}
	names := map[uint]string{}
	if len(netIDs) > 0 {
		var nets []Network
		if err := s.reader().Select("id", "name").Where("id IN ?", netIDs).Find(&nets).Error; err != nil {
			return nil, err
		}
		for _, n := range nets {
			names[n.ID] = n.Name
		}
	}
	out := make([]taskrow.NetworkTest, 0, len(rows))
	for _, r := range rows {
		status := r.Status
		if status == NetworkTestRunning && time.Since(r.StartedAt) > networkTestStale {
			status = NetworkTestInterrupted
		}
		out = append(out, taskrow.NetworkTest{
			ID: r.ID, NetworkID: r.NetworkID, Network: names[r.NetworkID], Status: status, Kind: r.Kind,
			PairCount: r.PairCount, PassedCount: r.PassedCount, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
		})
	}
	return out, nil
}
