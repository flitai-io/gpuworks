package store

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Job runs (approw.JobRun): the runs of apps' jobs, the cards each holds and
// the parameters each was given. A run holds its cards through its own rows
// (app_job_run_cards, held while it has not ended); the ledger reads them
// beside the instances (JobRunCardsForNode, JobRunCardsByNode), and an
// instance is never created on a held card (refuseJobRunCards). See ADR 0096.

// appJobActiveStates are the states of a run that has not ended.
var appJobActiveStates = []string{proto.AppJobPending, proto.AppJobPulling, proto.AppJobRunning, proto.AppJobCanceling}

// Column bounds of a job run's observation and parameters.
const (
	appJobMessageMax    = 512
	appJobParamValueMax = 1024
)

func jobRunFromRow(r AppJobRun) approw.JobRun {
	out := approw.JobRun{
		ID: r.ID, InstanceID: r.InstanceID, App: r.App, Job: r.Job, State: r.State,
		Code: r.Code, Message: r.Message, NodeID: r.NodeID, GPUCount: r.GPUCount,
		Image: r.Image, ContentDigest: r.ContentDigest,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
	}
	if r.ExitCode != nil {
		code := *r.ExitCode
		out.ExitCode = &code
	}
	if r.StartedAt != nil {
		at := r.StartedAt.UTC()
		out.StartedAt = &at
	}
	if r.FinishedAt != nil {
		at := r.FinishedAt.UTC()
		out.FinishedAt = &at
	}
	return out
}

// fillJobRuns loads the parameters and cards of runs in two reads by run ID
// (both tables' primary keys start with it).
func fillJobRuns(db *gorm.DB, rows []AppJobRun) ([]approw.JobRun, error) {
	out := make([]approw.JobRun, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	var params []AppJobRunParam
	if err := db.Where("run_id IN ?", ids).Order("run_id, name").Find(&params).Error; err != nil {
		return nil, err
	}
	var cards []AppJobRunCard
	if err := db.Where("run_id IN ?", ids).Order("run_id, gpu_index").Find(&cards).Error; err != nil {
		return nil, err
	}
	byRunParams := map[string][]approw.JobParam{}
	for _, p := range params {
		byRunParams[p.RunID] = append(byRunParams[p.RunID], approw.JobParam{Name: p.Name, Value: p.Value})
	}
	byRunCards := map[string][]AppJobRunCard{}
	for _, c := range cards {
		byRunCards[c.RunID] = append(byRunCards[c.RunID], c)
	}
	for _, r := range rows {
		run := jobRunFromRow(r)
		run.Params = byRunParams[r.ID]
		for _, c := range byRunCards[r.ID] {
			run.GPUIndexes = append(run.GPUIndexes, c.GPUIndex)
			if c.Held {
				run.Cards = append(run.Cards, approw.JobCard{Index: c.GPUIndex, Ident: c.Ident})
			}
		}
		out = append(out, run)
	}
	return out, nil
}

// nodeJobCards is every card of a node as job placement sees it, in index
// order: three node-scoped reads (its cards, the claims of its instances,
// the cards its runs hold). A card that is not the node's own is left out.
func nodeJobCards(db *gorm.DB, nodeID uint) ([]approw.NodeCard, error) {
	var gpus []GPU
	if err := db.Where("node_id = ?", nodeID).Find(&gpus).Error; err != nil {
		return nil, err
	}
	var insts []Instance
	if err := db.Select("GPUIndexes", "State", "Phase").Where("node_id = ?", nodeID).Find(&insts).Error; err != nil {
		return nil, err
	}
	var held []int
	if err := db.Model(&AppJobRunCard{}).Where("node_id = ? AND held", nodeID).Pluck("gpu_index", &held).Error; err != nil {
		return nil, err
	}
	claimed := map[int]bool{}
	for _, in := range insts {
		if !HoldsCardClaim(in.State, in.Phase) {
			continue
		}
		for _, index := range decodeIndexes(in.GPUIndexes) {
			claimed[index] = true
		}
	}
	byJob := map[int]bool{}
	for _, index := range held {
		byJob[index] = true
	}
	out := make([]approw.NodeCard, 0, len(gpus))
	for _, g := range gpus {
		if g.Index < 0 || !accelerator.CardUsable(g.Ownership) {
			continue
		}
		card := approw.NodeCard{Index: g.Index, Ident: g.Ident, Name: g.Name, MemoryBytes: g.MemoryTotal}
		switch {
		case g.HeldOutsidePlatform():
			card.Busy = approw.CardBusyForeign
		case !g.CanTakeWork():
			card.Busy = approw.CardBusyUnusable
		case claimed[g.Index]:
			card.Busy = approw.CardBusyInstance
		case byJob[g.Index]:
			card.Busy = approw.CardBusyJob
		}
		out = append(out, card)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Index < out[j].Index })
	return out, nil
}

// AppJobNodeCards is the node's cards as job placement sees them (which are
// idle, why the others are not), for the form that starts a run. The claim
// itself checks again in its transaction (CreateAppJobRun).
func (s *Store) AppJobNodeCards(nodeID uint) ([]approw.NodeCard, error) {
	return nodeJobCards(s.reader(), nodeID)
}

// CreateAppJobRun stores a run and claims its cards in one transaction: each
// card must be one of the node's, able to take work, used by nothing outside
// the platform, claimed by no instance (awake or asleep) and held by no other
// run, as read inside the transaction (a *approw.CardClaimError names the
// first that is not). Two runs asking for one card at once cannot both
// commit: the writer runs one transaction at a time, and the partial unique
// index on held cards refuses a second holder whatever the code above does.
// The instance must exist (ErrNotFound). The same transaction deletes the
// instance's finished runs beyond approw.MaxFinishedJobRuns, which it
// returns so their containers can go.
func (s *Store) CreateAppJobRun(in approw.NewJobRun) (approw.JobRunCreated, error) {
	now := time.Now().UTC()
	row := AppJobRun{
		ID: in.ID, InstanceID: in.InstanceID, App: in.App, Job: in.Job, State: proto.AppJobPending,
		NodeID: in.NodeID, GPUCount: in.GPUCount, Image: truncate(in.Image, 512), ContentDigest: in.ContentDigest,
		CreatedAt: now, UpdatedAt: now,
	}
	var out approw.JobRunCreated
	err := s.db.Transaction(func(tx *gorm.DB) error {
		out = approw.JobRunCreated{}
		var n int64
		if err := tx.Model(&AppInstance{}).Where("id = ?", in.InstanceID).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return errAppRowNotFound
		}
		cards := make([]AppJobRunCard, 0, len(in.Cards))
		if len(in.Cards) > 0 {
			node, err := nodeJobCards(tx, in.NodeID)
			if err != nil {
				return err
			}
			byIndex := make(map[int]approw.NodeCard, len(node))
			for _, c := range node {
				byIndex[c.Index] = c
			}
			for _, want := range in.Cards {
				card, ok := byIndex[want.Index]
				switch {
				case !ok:
					return &approw.CardClaimError{Index: want.Index, Reason: "missing"}
				case card.Busy != "":
					return &approw.CardClaimError{Index: want.Index, Reason: card.Busy}
				}
				cards = append(cards, AppJobRunCard{RunID: in.ID, GPUIndex: want.Index, NodeID: in.NodeID, Ident: card.Ident, Held: true})
			}
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		for _, p := range in.Params {
			param := AppJobRunParam{RunID: in.ID, Name: p.Name, Value: p.Value}
			if err := tx.Create(&param).Error; err != nil {
				return err
			}
		}
		for i := range cards {
			if err := tx.Create(&cards[i]).Error; err != nil {
				return err
			}
		}
		pruned, err := pruneFinishedJobRuns(tx, in.InstanceID)
		if err != nil {
			return err
		}
		out.Pruned = pruned
		return nil
	})
	if err != nil {
		return approw.JobRunCreated{}, err
	}
	run, err := s.AppJobRunByID(in.ID)
	if err != nil {
		return approw.JobRunCreated{}, err
	}
	out.Run = run
	s.publishApp(approw.JobRunKey(in.ID), approw.ChangeJobRunCreated)
	for _, p := range out.Pruned {
		s.publishApp(approw.JobRunKey(p.ID), approw.ChangeJobRunDeleted)
	}
	return out, nil
}

// pruneFinishedJobRuns deletes an instance's finished runs beyond the newest
// approw.MaxFinishedJobRuns, with their parameters and cards. It walks the
// instance's runs newest first through idx_app_job_runs_instance.
func pruneFinishedJobRuns(tx *gorm.DB, instanceID string) ([]approw.PrunedJobRun, error) {
	var old []AppJobRun
	err := tx.Select("ID", "NodeID").Where("instance_id = ? AND finished_at IS NOT NULL", instanceID).
		Order("created_at DESC, id DESC").Offset(approw.MaxFinishedJobRuns).Limit(-1).Find(&old).Error
	if err != nil || len(old) == 0 {
		return nil, err
	}
	out := make([]approw.PrunedJobRun, 0, len(old))
	ids := make([]string, 0, len(old))
	for _, r := range old {
		ids = append(ids, r.ID)
		out = append(out, approw.PrunedJobRun{ID: r.ID, NodeID: r.NodeID})
	}
	if err := deleteJobRunRows(tx, ids); err != nil {
		return nil, err
	}
	return out, nil
}

func deleteJobRunRows(tx *gorm.DB, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if err := tx.Where("run_id IN ?", ids).Delete(&AppJobRunParam{}).Error; err != nil {
		return err
	}
	if err := tx.Where("run_id IN ?", ids).Delete(&AppJobRunCard{}).Error; err != nil {
		return err
	}
	return tx.Where("id IN ?", ids).Delete(&AppJobRun{}).Error
}

// AppJobRunByID returns one run with its parameters and cards, or
// ErrNotFound.
func (s *Store) AppJobRunByID(id string) (approw.JobRun, error) {
	var row AppJobRun
	if err := s.db.Where("id = ?", id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return approw.JobRun{}, errAppRowNotFound
		}
		return approw.JobRun{}, err
	}
	runs, err := fillJobRuns(s.db, []AppJobRun{row})
	if err != nil {
		return approw.JobRun{}, err
	}
	return runs[0], nil
}

// AppJobRunsForInstance returns up to limit runs of an instance, newest
// first, starting after the run before (its creation time and ID; "" for
// the newest): one walk of idx_app_job_runs_instance, no sort.
func (s *Store) AppJobRunsForInstance(instanceID string, limit int, before string) ([]approw.JobRun, error) {
	q := s.reader().Where("instance_id = ?", instanceID)
	if before != "" {
		var anchor AppJobRun
		if err := s.reader().Select("ID", "InstanceID", "CreatedAt").Where("id = ?", before).First(&anchor).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errAppRowNotFound
			}
			return nil, err
		}
		if anchor.InstanceID != instanceID {
			return nil, errAppRowNotFound
		}
		q = q.Where("(created_at < ? OR (created_at = ? AND id < ?))", anchor.CreatedAt, anchor.CreatedAt, anchor.ID)
	}
	var rows []AppJobRun
	if err := q.Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}
	return fillJobRuns(s.reader(), rows)
}

// AppJobRunsForNode returns every run placed on a node, ended ones too (the
// node keeps their containers), in ID order through idx_app_job_runs_node:
// the node's desired state. Parameters and cards are loaded for the runs
// that have not ended only; an ended run is sent by ID.
func (s *Store) AppJobRunsForNode(nodeID uint) ([]approw.JobRun, error) {
	var rows []AppJobRun
	if err := s.db.Where("node_id = ?", nodeID).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var active []AppJobRun
	for _, r := range rows {
		if !proto.AppJobRunFinal(r.State) {
			active = append(active, r)
		}
	}
	filled, err := fillJobRuns(s.db, active)
	if err != nil {
		return nil, err
	}
	byID := make(map[string]approw.JobRun, len(filled))
	for _, run := range filled {
		byID[run.ID] = run
	}
	out := make([]approw.JobRun, 0, len(rows))
	for _, r := range rows {
		if run, ok := byID[r.ID]; ok {
			out = append(out, run)
			continue
		}
		out = append(out, jobRunFromRow(r))
	}
	return out, nil
}

// ActiveAppJobRuns returns the runs that have not ended, lean (no
// parameters or cards), through the state index: what the sweep of lost
// nodes reads, once a minute.
func (s *Store) ActiveAppJobRuns() ([]approw.JobRun, error) {
	var rows []AppJobRun
	if err := s.reader().Where("state IN ?", appJobActiveStates).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]approw.JobRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, jobRunFromRow(r))
	}
	return out, nil
}

// JobRunCardsForNode is the cards job runs hold on one node, by device
// index, with the run that holds each: one read of the partial index of
// held cards. The ledger charges each as a whole card.
func (s *Store) JobRunCardsForNode(nodeID uint) (map[int]string, error) {
	var rows []AppJobRunCard
	if err := s.reader().Select("RunID", "GPUIndex").Where("node_id = ? AND held", nodeID).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int]string, len(rows))
	for _, r := range rows {
		out[r.GPUIndex] = r.RunID
	}
	return out, nil
}

// JobRunCardsByNode is JobRunCardsForNode for every node at once, for the
// fleet's single pass: one read of the held cards, which only runs that
// have not ended have.
func (s *Store) JobRunCardsByNode() (map[uint]map[int]string, error) {
	var rows []AppJobRunCard
	if err := s.reader().Select("RunID", "NodeID", "GPUIndex").Where("held").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[uint]map[int]string{}
	for _, r := range rows {
		if out[r.NodeID] == nil {
			out[r.NodeID] = map[int]string{}
		}
		out[r.NodeID][r.GPUIndex] = r.RunID
	}
	return out, nil
}

// decodeIndexes reads an instance's JSON card indexes; a malformed value
// reads as none.
func decodeIndexes(raw string) []int {
	var out []int
	if raw == "" || json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}
