package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// The result files of job runs (entities_app_results.go): checked with
// appspec.ParseResult when a rank's final report brings one, stored in the
// transaction that ends the rank, read back with the run.

// reportedResult is what a final report says of the rank's result file:
// the file when it is valid, why it is not otherwise; nil when the report
// brings neither (the job wrote none, or an agent that sends none).
func reportedResult(st proto.AppJobRunStatus) *approw.JobRankResult {
	if st.ResultError == "" && st.ResultFile == nil {
		return nil
	}
	out := &approw.JobRankResult{Consistent: true}
	if st.ResultError != "" {
		reason := appspec.ResultUnreadable
		if st.ResultError == proto.AppJobResultTooLarge {
			reason = appspec.ResultTooLarge
		}
		out.Problem = &appspec.ResultProblem{Reason: reason}
		return out
	}
	res, problem := appspec.ParseResult(st.ResultFile)
	if problem != nil {
		out.Problem = problem
		return out
	}
	out.Result = &res
	if st.ExitCode != nil {
		out.Consistent = appspec.VerdictConsistent(res.Verdict, *st.ExitCode)
	}
	return out
}

// storeRankResult writes rank's result rows, replacing any it had.
func storeRankResult(tx *gorm.DB, runID string, r int, nodeID uint, res *approw.JobRankResult, now time.Time) error {
	for _, model := range []any{&AppJobRunResult{}, &AppJobRunCheck{}, &AppJobRunCheckValue{}} {
		if err := tx.Where("run_id = ? AND node_rank = ?", runID, r).Delete(model).Error; err != nil {
			return err
		}
	}
	row := AppJobRunResult{RunID: runID, NodeRank: r, NodeID: nodeID, Consistent: res.Consistent, CreatedAt: now}
	if res.Problem != nil {
		row.Problem, row.ProblemPath = res.Problem.Reason, truncate(res.Problem.Path, appspec.ResultMaxString)
		return tx.Create(&row).Error
	}
	file := res.Result
	row.Verdict = file.Verdict
	if h := file.Headline; h != nil {
		value := h.Value
		row.HeadlineLabelEN, row.HeadlineLabelZH, row.HeadlineValue, row.HeadlineUnit = h.Label.EN, h.Label.ZH, &value, h.Unit
	}
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	for seq, c := range file.Checks {
		check := AppJobRunCheck{RunID: runID, NodeRank: r, Seq: seq, NodeID: nodeID, CheckID: c.ID, Status: c.Status,
			EntityKind: c.Kind, GPUIndex: copyInt(c.GPUIndex), Code: c.Code, TitleEN: c.Title.EN, TitleZH: c.Title.ZH, CreatedAt: now}
		if err := tx.Create(&check).Error; err != nil {
			return err
		}
		var values []AppJobRunCheckValue
		for i, p := range c.Params {
			values = append(values, AppJobRunCheckValue{RunID: runID, NodeRank: r, CheckSeq: seq, Kind: checkValueParam, Seq: i, Name: p.Key, Text: p.Value})
		}
		for i, m := range c.Metrics {
			number := m.Value
			values = append(values, AppJobRunCheckValue{RunID: runID, NodeRank: r, CheckSeq: seq, Kind: checkValueMetric, Seq: i, Name: m.Name, Number: &number, Unit: m.Unit})
		}
		if len(values) > 0 {
			if err := tx.Create(&values).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// jobRunResults reads the results of runs by run ID, in rank order: one
// read by the primary key, and, when full, one more each for their checks
// and the checks' values.
func jobRunResults(db *gorm.DB, ids []string, full bool) (map[string][]approw.JobRankResult, error) {
	out := map[string][]approw.JobRankResult{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []AppJobRunResult
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank").Find(&rows).Error; err != nil {
		return nil, err
	}
	checks := map[checkKey][]appspec.ResultCheck{}
	if full && len(rows) > 0 {
		var err error
		if checks, err = readChecks(db, ids); err != nil {
			return nil, err
		}
	}
	for _, r := range rows {
		res := approw.JobRankResult{Rank: r.NodeRank, NodeID: r.NodeID, Consistent: r.Consistent, CreatedAt: r.CreatedAt.UTC()}
		if r.Problem != "" {
			res.Problem = &appspec.ResultProblem{Reason: r.Problem, Path: r.ProblemPath}
		} else {
			file := &appspec.JobResult{Verdict: r.Verdict, Checks: checks[checkKey{r.RunID, r.NodeRank}]}
			if r.HeadlineValue != nil {
				file.Headline = &appspec.ResultHeadline{Label: appspec.Text{EN: r.HeadlineLabelEN, ZH: r.HeadlineLabelZH}, Value: *r.HeadlineValue, Unit: r.HeadlineUnit}
			}
			res.Result = file
		}
		out[r.RunID] = append(out[r.RunID], res)
	}
	return out, nil
}

// checkKey names one rank's checks.
type checkKey struct {
	run  string
	rank int
}

// readChecks reads the checks of runs with their values, by run and rank.
func readChecks(db *gorm.DB, ids []string) (map[checkKey][]appspec.ResultCheck, error) {
	var rows []AppJobRunCheck
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank, seq").Find(&rows).Error; err != nil {
		return nil, err
	}
	var values []AppJobRunCheckValue
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank, check_seq, kind, seq").Find(&values).Error; err != nil {
		return nil, err
	}
	out := map[checkKey][]appspec.ResultCheck{}
	index := map[[3]any]*appspec.ResultCheck{}
	for _, r := range rows {
		k := checkKey{r.RunID, r.NodeRank}
		out[k] = append(out[k], checkFromRow(r))
	}
	for k, list := range out {
		for i := range list {
			index[[3]any{k.run, k.rank, i}] = &list[i]
		}
	}
	for _, v := range values {
		c, ok := index[[3]any{v.RunID, v.NodeRank, v.CheckSeq}]
		if !ok {
			continue
		}
		addCheckValue(c, v)
	}
	return out, nil
}

func checkFromRow(r AppJobRunCheck) appspec.ResultCheck {
	return appspec.ResultCheck{ID: r.CheckID, Status: r.Status, Kind: r.EntityKind, GPUIndex: copyInt(r.GPUIndex), Code: r.Code,
		Title: appspec.Text{EN: r.TitleEN, ZH: r.TitleZH}}
}

func addCheckValue(c *appspec.ResultCheck, v AppJobRunCheckValue) {
	switch v.Kind {
	case checkValueParam:
		c.Params = append(c.Params, appspec.ResultParam{Key: v.Name, Value: v.Text})
	case checkValueMetric:
		if v.Number != nil {
			c.Metrics = append(c.Metrics, appspec.ResultMetric{Name: v.Name, Value: *v.Number, Unit: v.Unit})
		}
	}
}

// attachResults reads the results of runs and sets them on each.
func attachResults(db *gorm.DB, runs []approw.JobRun, full bool) error {
	ids := make([]string, 0, len(runs))
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	results, err := jobRunResults(db, ids, full)
	if err != nil {
		return err
	}
	for i := range runs {
		runs[i].Results = results[runs[i].ID]
	}
	return nil
}

// Bounds of the node read model.
const (
	DefaultNodeGPUChecks = 500
	MaxNodeGPUChecks     = 2000
)

// AppNodeGPUChecks is the node read model of results: for each card of a
// node, the checks of the newest run that reported any about it, read from
// the newest limit checks about the node's cards (DefaultNodeGPUChecks when
// 0, at most MaxNodeGPUChecks): one walk of idx_app_job_run_checks_node,
// then the runs, and the values of the checks kept, by primary key.
func (s *Store) AppNodeGPUChecks(nodeID uint, limit int) ([]approw.NodeGPUCheck, error) {
	if limit <= 0 {
		limit = DefaultNodeGPUChecks
	}
	limit = min(limit, MaxNodeGPUChecks)
	db := s.reader()
	var rows []AppJobRunCheck
	if err := db.Where("node_id = ? AND gpu_index IS NOT NULL", nodeID).
		Order("created_at DESC, run_id DESC, node_rank, seq").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	newest := map[int]string{} // card -> the run whose checks are kept
	var kept []AppJobRunCheck
	var runIDs []string
	for _, r := range rows {
		run, seen := newest[*r.GPUIndex]
		if !seen {
			newest[*r.GPUIndex], run = r.RunID, r.RunID
			runIDs = append(runIDs, r.RunID)
		}
		if run == r.RunID {
			kept = append(kept, r)
		}
	}
	if len(kept) == 0 {
		return []approw.NodeGPUCheck{}, nil
	}
	var runs []AppJobRun
	if err := db.Select("ID", "InstanceID", "App", "Job").Where("id IN ?", runIDs).Find(&runs).Error; err != nil {
		return nil, err
	}
	byRun := map[string]AppJobRun{}
	for _, r := range runs {
		byRun[r.ID] = r
	}
	var values []AppJobRunCheckValue
	if err := db.Where("run_id IN ?", runIDs).Order("run_id, node_rank, check_seq, kind, seq").Find(&values).Error; err != nil {
		return nil, err
	}
	byCheck := map[[3]any][]AppJobRunCheckValue{}
	for _, v := range values {
		k := [3]any{v.RunID, v.NodeRank, v.CheckSeq}
		byCheck[k] = append(byCheck[k], v)
	}
	out := make([]approw.NodeGPUCheck, 0, len(kept))
	for _, r := range kept {
		run := byRun[r.RunID]
		check := checkFromRow(r)
		for _, v := range byCheck[[3]any{r.RunID, r.NodeRank, r.Seq}] {
			addCheckValue(&check, v)
		}
		out = append(out, approw.NodeGPUCheck{RunID: r.RunID, InstanceID: run.InstanceID, App: run.App, Job: run.Job,
			GPUIndex: *r.GPUIndex, RecordedAt: r.CreatedAt.UTC(), Check: check})
	}
	return out, nil
}
