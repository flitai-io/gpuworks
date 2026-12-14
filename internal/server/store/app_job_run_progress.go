package store

import (
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// A rank's latest progress (ADR 0153): the snapshot its job last wrote to
// its progress file, in typed columns of the rank and rows of its metrics.
// No history is kept: a snapshot replaces the one before. The models a
// run's parameters named are rows of their own, read with the ranks.

type rankKey struct {
	run  string
	rank int
}

// rankExtras are the progress metrics and models of some runs' ranks, read
// in one query each by run ID (each table's primary key starts with it).
type rankExtras struct {
	metrics map[rankKey][]appspec.ResultMetric
	models  map[rankKey][]approw.JobModel
}

func jobRankExtras(db *gorm.DB, ids []string) (rankExtras, error) {
	out := rankExtras{metrics: map[rankKey][]appspec.ResultMetric{}, models: map[rankKey][]approw.JobModel{}}
	var metrics []AppJobRunProgressMetric
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank, seq").Find(&metrics).Error; err != nil {
		return out, err
	}
	for _, m := range metrics {
		k := rankKey{m.RunID, m.NodeRank}
		out.metrics[k] = append(out.metrics[k], appspec.ResultMetric{Name: m.Name, Value: m.Value, Unit: m.Unit})
	}
	var models []AppJobRunModel
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank, param").Find(&models).Error; err != nil {
		return out, err
	}
	for _, m := range models {
		k := rankKey{m.RunID, m.NodeRank}
		out.models[k] = append(out.models[k], approw.JobModel{Param: m.Param, ModelID: m.ModelID, Name: m.ModelName, HostPath: m.HostPath, Revision: m.Revision})
	}
	return out, nil
}

// fill gives rank of run id its metrics and models.
func (e rankExtras) fill(id string, rank *approw.JobRank) {
	k := rankKey{id, rank.Rank}
	if rank.Progress != nil {
		rank.Progress.Metrics = e.metrics[k]
	}
	rank.Models = e.models[k]
}

// storeRankProgress replaces a rank's progress with p, inside tx: the
// rank's columns and its metric rows. Strings are within their columns'
// bounds already (appspec.ParseProgress).
func storeRankProgress(tx *gorm.DB, runID string, rank int, p appspec.JobProgress, now time.Time) error {
	updates := map[string]any{
		"progress_step": p.Step, "progress_total": p.Total, "progress_eta_seconds": p.ETASeconds,
		"progress_message_en": p.Message.EN, "progress_message_zh": p.Message.ZH, "progress_at": now,
	}
	if err := tx.Model(&AppJobRunRank{}).Where("run_id = ? AND node_rank = ?", runID, rank).Updates(updates).Error; err != nil {
		return err
	}
	if err := tx.Where("run_id = ? AND node_rank = ?", runID, rank).Delete(&AppJobRunProgressMetric{}).Error; err != nil {
		return err
	}
	for i, m := range p.Metrics {
		row := AppJobRunProgressMetric{RunID: runID, NodeRank: rank, Seq: i, Name: m.Name, Value: m.Value, Unit: m.Unit}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// reportedProgress is a report's progress file as the server takes it: the
// snapshot when the file is valid, nil otherwise (an invalid file changes
// nothing: the last valid snapshot stays).
func reportedProgress(raw []byte) *appspec.JobProgress {
	if raw == nil {
		return nil
	}
	p, problem := appspec.ParseProgress(raw)
	if problem != nil {
		return nil
	}
	return &p
}

// storeRankModels records the models of one new rank.
func storeRankModels(tx *gorm.DB, runID string, rank int, models []approw.JobModel) error {
	for _, m := range models {
		row := AppJobRunModel{RunID: runID, NodeRank: rank, Param: m.Param, ModelID: m.ModelID,
			ModelName: truncate(m.Name, 255), HostPath: truncate(m.HostPath, 512), Revision: truncate(m.Revision, 64)}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}
