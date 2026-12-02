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

// Job runs (approw.JobRun): the runs of apps' jobs, their ranks (one per
// node), the cards each rank holds and the parameters each run was given. A
// run holds its cards through its own rows (app_job_run_cards, held while
// it has not ended); the ledger reads them beside the instances
// (JobRunCardsForNode, JobRunCardsByNode), and an instance is never created
// on a held card (refuseJobRunCards). See ADR 0113 and ADR 0114.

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
		Image: r.Image, ContentDigest: r.ContentDigest, MasterPort: r.MasterPort,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
		ExitCode: copyInt(r.ExitCode), FailedRank: copyInt(r.FailedRank),
		StartedAt: utcTime(r.StartedAt), FinishedAt: utcTime(r.FinishedAt),
	}
	return out
}

func rankFromRow(k AppJobRunRank) approw.JobRank {
	return approw.JobRank{
		Rank: k.NodeRank, NodeID: k.NodeID, State: k.State, ExitCode: copyInt(k.ExitCode),
		Code: k.Code, Message: k.Message, StartedAt: utcTime(k.StartedAt), FinishedAt: utcTime(k.FinishedAt),
	}
}

func copyInt(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func utcTime(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	at := p.UTC()
	return &at
}

// fillJobRuns loads the parameters, ranks and cards of runs in three reads
// by run ID (each table's primary key starts with it).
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
	ranks, err := jobRunRanks(db, ids)
	if err != nil {
		return nil, err
	}
	var cards []AppJobRunCard
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank, gpu_index").Find(&cards).Error; err != nil {
		return nil, err
	}
	byRunParams := map[string][]approw.JobParam{}
	for _, p := range params {
		byRunParams[p.RunID] = append(byRunParams[p.RunID], approw.JobParam{Name: p.Name, Value: p.Value})
	}
	type rankKey struct {
		run  string
		rank int
	}
	byRank := map[rankKey][]AppJobRunCard{}
	for _, c := range cards {
		k := rankKey{c.RunID, c.NodeRank}
		byRank[k] = append(byRank[k], c)
	}
	for _, r := range rows {
		run := jobRunFromRow(r)
		run.Params = byRunParams[r.ID]
		for _, rank := range ranks[r.ID] {
			for _, c := range byRank[rankKey{r.ID, rank.Rank}] {
				rank.GPUIndexes = append(rank.GPUIndexes, c.GPUIndex)
				if c.Held {
					rank.Cards = append(rank.Cards, approw.JobCard{Index: c.GPUIndex, Ident: c.Ident})
				}
			}
			run.Ranks = append(run.Ranks, rank)
		}
		if len(run.Ranks) > 0 {
			run.GPUIndexes, run.Cards = run.Ranks[0].GPUIndexes, run.Ranks[0].Cards
		}
		out = append(out, run)
	}
	return out, nil
}

// jobRunRanks reads the ranks of runs, without their cards, in rank order:
// one read by the primary key.
func jobRunRanks(db *gorm.DB, ids []string) (map[string][]approw.JobRank, error) {
	var rows []AppJobRunRank
	if err := db.Where("run_id IN ?", ids).Order("run_id, node_rank").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[string][]approw.JobRank, len(ids))
	for _, k := range rows {
		out[k.RunID] = append(out[k.RunID], rankFromRow(k))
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
		if !proto.InstanceClaimsCards(in.State, in.Phase) {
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

// newRanks are the ranks a new run asks for: in.Ranks, or the one rank of
// in.NodeID and in.Cards.
func newRanks(in approw.NewJobRun) []approw.NewJobRank {
	if len(in.Ranks) > 0 {
		return in.Ranks
	}
	return []approw.NewJobRank{{NodeID: in.NodeID, Cards: in.Cards}}
}

// claimRankCards checks the cards one rank asks for, as read inside the
// transaction, and returns their rows.
func claimRankCards(tx *gorm.DB, runID string, rank int, want approw.NewJobRank) ([]AppJobRunCard, error) {
	if len(want.Cards) == 0 {
		return nil, nil
	}
	node, err := nodeJobCards(tx, want.NodeID)
	if err != nil {
		return nil, err
	}
	byIndex := make(map[int]approw.NodeCard, len(node))
	for _, c := range node {
		byIndex[c.Index] = c
	}
	out := make([]AppJobRunCard, 0, len(want.Cards))
	for _, c := range want.Cards {
		card, ok := byIndex[c.Index]
		switch {
		case !ok:
			return nil, &approw.CardClaimError{Index: c.Index, Reason: "missing", Rank: rank, NodeID: want.NodeID}
		case card.Busy != "":
			return nil, &approw.CardClaimError{Index: c.Index, Reason: card.Busy, Rank: rank, NodeID: want.NodeID}
		}
		out = append(out, AppJobRunCard{RunID: runID, NodeRank: rank, GPUIndex: c.Index, NodeID: want.NodeID, Ident: card.Ident, Held: true})
	}
	return out, nil
}

// CreateAppJobRun stores a run with its ranks and claims every rank's cards
// in one transaction: all of them, or none. Each card must be one of its
// rank's node's, able to take work, used by nothing outside the platform,
// claimed by no instance (awake or asleep) and held by no other run, as
// read inside the transaction (a *approw.CardClaimError names the first
// that is not, with its rank). Two runs asking for one card at once cannot
// both commit: the writer runs one transaction at a time, and the partial
// unique index on held cards refuses a second holder whatever the code
// above does. A master port another run that has not ended holds on rank
// 0's node is refused the same way (approw.ErrMasterPortTaken). The
// instance must exist (ErrNotFound). The same transaction deletes the
// instance's finished runs beyond approw.MaxFinishedJobRuns, which it
// returns so their containers can go.
func (s *Store) CreateAppJobRun(in approw.NewJobRun) (approw.JobRunCreated, error) {
	now := time.Now().UTC()
	ranks := newRanks(in)
	row := AppJobRun{
		ID: in.ID, InstanceID: in.InstanceID, App: in.App, Job: in.Job, State: proto.AppJobPending,
		NodeID: ranks[0].NodeID, GPUCount: in.GPUCount, MasterPort: in.MasterPort,
		Image: truncate(in.Image, 512), ContentDigest: in.ContentDigest,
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
		if in.MasterPort > 0 {
			ports, err := jobMasterPorts(tx, row.NodeID)
			if err != nil {
				return err
			}
			if ports[in.MasterPort] {
				return approw.ErrMasterPortTaken
			}
		}
		var cards []AppJobRunCard
		for rank, want := range ranks {
			claimed, err := claimRankCards(tx, in.ID, rank, want)
			if err != nil {
				return err
			}
			cards = append(cards, claimed...)
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		for rank, want := range ranks {
			k := AppJobRunRank{RunID: in.ID, NodeRank: rank, NodeID: want.NodeID, State: proto.AppJobPending, UpdatedAt: now}
			if err := tx.Create(&k).Error; err != nil {
				return err
			}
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

// jobMasterPorts are the master ports runs that have not ended hold on a
// node: one read of the partial index idx_app_job_runs_master_port.
func jobMasterPorts(db *gorm.DB, nodeID uint) (map[int]bool, error) {
	var ports []int
	err := db.Model(&AppJobRun{}).Where("node_id = ? AND master_port > 0 AND finished_at IS NULL", nodeID).Pluck("master_port", &ports).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int]bool, len(ports))
	for _, p := range ports {
		out[p] = true
	}
	return out, nil
}

// AppJobMasterPorts are the ports of a node that runs which have not ended
// hold for their ranks' rendezvous: what a new instance's ports and a new
// run's master port stay clear of.
func (s *Store) AppJobMasterPorts(nodeID uint) (map[int]bool, error) {
	return jobMasterPorts(s.db, nodeID)
}

// prunedRuns are runs about to be deleted with the nodes of their ranks.
func prunedRuns(tx *gorm.DB, rows []AppJobRun) ([]approw.PrunedJobRun, []string, error) {
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	ranks, err := jobRunRanks(tx, ids)
	if err != nil {
		return nil, nil, err
	}
	out := make([]approw.PrunedJobRun, 0, len(rows))
	for _, r := range rows {
		p := approw.PrunedJobRun{ID: r.ID, NodeID: r.NodeID}
		for _, k := range ranks[r.ID] {
			p.NodeIDs = append(p.NodeIDs, k.NodeID)
		}
		if len(p.NodeIDs) == 0 {
			p.NodeIDs = []uint{r.NodeID}
		}
		out = append(out, p)
	}
	return out, ids, nil
}

// pruneFinishedJobRuns deletes an instance's finished runs beyond the newest
// approw.MaxFinishedJobRuns, with their parameters, ranks and cards. It
// walks the instance's runs newest first through idx_app_job_runs_instance.
func pruneFinishedJobRuns(tx *gorm.DB, instanceID string) ([]approw.PrunedJobRun, error) {
	var old []AppJobRun
	err := tx.Select("ID", "NodeID").Where("instance_id = ? AND finished_at IS NOT NULL", instanceID).
		Order("created_at DESC, id DESC").Offset(approw.MaxFinishedJobRuns).Limit(-1).Find(&old).Error
	if err != nil || len(old) == 0 {
		return nil, err
	}
	out, ids, err := prunedRuns(tx, old)
	if err != nil {
		return nil, err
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
	if err := tx.Where("run_id IN ?", ids).Delete(&AppJobRunRank{}).Error; err != nil {
		return err
	}
	return tx.Where("id IN ?", ids).Delete(&AppJobRun{}).Error
}

// AppJobRunByID returns one run with its parameters, ranks and cards, or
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

// AppJobRunsForNode returns every run with a rank on a node, ended ones too
// (the node keeps their containers), in ID order: one walk of
// idx_app_job_run_ranks_node, then the runs by primary key. The node's
// desired state. Parameters, ranks and cards are loaded for the runs that
// have not ended only; an ended run is sent by ID.
func (s *Store) AppJobRunsForNode(nodeID uint) ([]approw.JobRun, error) {
	var ids []string
	if err := s.db.Model(&AppJobRunRank{}).Where("node_id = ?", nodeID).Order("run_id").Pluck("run_id", &ids).Error; err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []approw.JobRun{}, nil
	}
	var rows []AppJobRun
	if err := s.db.Where("id IN ?", ids).Order("id").Find(&rows).Error; err != nil {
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

// ActiveAppJobRuns returns the runs that have not ended with their ranks
// (no parameters or cards), through the state index and the ranks' primary
// key: what the sweep of lost nodes and slow starts reads, once a minute.
func (s *Store) ActiveAppJobRuns() ([]approw.JobRun, error) {
	var rows []AppJobRun
	if err := s.reader().Where("state IN ?", appJobActiveStates).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.ID)
	}
	var ranks map[string][]approw.JobRank
	if len(ids) > 0 {
		var err error
		if ranks, err = jobRunRanks(s.reader(), ids); err != nil {
			return nil, err
		}
	}
	out := make([]approw.JobRun, 0, len(rows))
	for _, r := range rows {
		run := jobRunFromRow(r)
		run.Ranks = ranks[r.ID]
		out = append(out, run)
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
