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
var appJobActiveStates = []string{proto.AppJobWaiting, proto.AppJobPending, proto.AppJobPulling, proto.AppJobRunning, proto.AppJobCanceling}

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
		CreatedVia: r.CreatedVia, CreatedBy: r.CreatedBy, Group: r.GroupName,
		CreatedAt: r.CreatedAt.UTC(), UpdatedAt: r.UpdatedAt.UTC(),
		ExitCode: copyInt(r.ExitCode), FailedRank: copyInt(r.FailedRank),
		StartedAt: utcTime(r.StartedAt), FinishedAt: utcTime(r.FinishedAt),
		WaitDeadline: utcTime(r.WaitDeadline), CancelGraceSeconds: r.CancelGraceSeconds,
	}
	return out
}

func rankFromRow(k AppJobRunRank) approw.JobRank {
	out := approw.JobRank{
		Rank: k.NodeRank, NodeID: k.NodeID, State: k.State, ExitCode: copyInt(k.ExitCode),
		Code: k.Code, Message: k.Message, StartedAt: utcTime(k.StartedAt), FinishedAt: utcTime(k.FinishedAt),
		EndpointPort: k.EndpointPort,
	}
	if k.Rule != "" {
		out.Rule = &approw.CardRule{Kind: k.Rule, Count: k.RuleCount, Equalize: k.RuleEqualize}
	}
	if k.ProgressAt != nil {
		p := &approw.JobProgress{UpdatedAt: k.ProgressAt.UTC()}
		p.Step, p.Total, p.ETASeconds = copyInt64(k.ProgressStep), copyInt64(k.ProgressTotal), copyInt64(k.ProgressETASeconds)
		p.Message.EN, p.Message.ZH = k.ProgressMessageEN, k.ProgressMessageZH
		out.Progress = p
	}
	return out
}

func copyInt64(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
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
	extras, err := jobRankExtras(db, ids)
	if err != nil {
		return nil, err
	}
	byRunParams := map[string][]approw.JobParam{}
	for _, p := range params {
		byRunParams[p.RunID] = append(byRunParams[p.RunID], approw.JobParam{Name: p.Name, Value: p.Value})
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
			extras.fill(r.ID, &rank)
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
	var held []AppJobRunCard
	if err := db.Select("GPUIndex", "Holder").Where("node_id = ? AND held", nodeID).Find(&held).Error; err != nil {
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
	// A held card's reason names its holder: a job run or a workspace.
	byHolder := map[int]string{}
	for _, c := range held {
		byHolder[c.GPUIndex] = approw.CardBusyJob
		if c.Holder == approw.HolderWorkspace {
			byHolder[c.GPUIndex] = approw.CardBusyWorkspace
		}
	}
	out := make([]approw.NodeCard, 0, len(gpus))
	for _, g := range gpus {
		if g.Index < 0 || !accelerator.CardUsable(g.Ownership) {
			continue
		}
		card := approw.NodeCard{Index: g.Index, Ident: g.Ident, Name: g.Name, MemoryBytes: g.MemoryTotal, Vendor: accelerator.NormalizeVendor(g.Vendor)}
		switch {
		case g.HeldOutsidePlatform():
			card.Busy = approw.CardBusyForeign
		case !g.CanTakeWork():
			card.Busy = approw.CardBusyUnusable
		case claimed[g.Index]:
			card.Busy = approw.CardBusyInstance
		case byHolder[g.Index] != "":
			card.Busy = byHolder[g.Index]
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
	cards, err := nodeJobCards(s.reader(), nodeID)
	if err != nil {
		return nil, err
	}
	// A card a waiting run wants is not idle to a new run.
	return cards, markQueued(s.reader(), nodeID, nil, cards)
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
	if err := attachResults(s.db, runs, true); err != nil {
		return approw.JobRun{}, err
	}
	return runs[0], nil
}

// AppJobRunsForInstance returns up to limit runs of an instance that pass
// filter, newest first, starting after the run before (its creation time
// and ID; "" for the newest): one walk of idx_app_job_runs_instance (of
// idx_app_job_runs_group for one group), no sort. A state filter is checked
// on the rows the walk visits.
func (s *Store) AppJobRunsForInstance(instanceID string, filter approw.JobRunFilter, limit int, before string) ([]approw.JobRun, error) {
	q := s.reader().Where("instance_id = ?", instanceID)
	if filter.Group != "" {
		q = q.Where("group_name = ?", filter.Group)
	}
	if len(filter.States) > 0 {
		q = q.Where("+state IN ?", filter.States) // "+": the instance index orders the walk, not the state index
	}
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
	runs, err := fillJobRuns(s.reader(), rows)
	if err != nil {
		return nil, err
	}
	return runs, attachResults(s.reader(), runs, filter.FullResults)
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

// CardHolder is who holds a card through the claim table: a job run or a
// workspace (approw.CardHolder).
type CardHolder = approw.CardHolder

// Holder kinds of a CardHolder (approw.Holder*), for the readers of the
// ledger.
const (
	CardHolderJobRun    = approw.HolderJobRun
	CardHolderWorkspace = approw.HolderWorkspace
)

// holderOf is a claim row's holder.
func holderOf(r AppJobRunCard) CardHolder {
	kind := r.Holder
	if kind == "" {
		kind = approw.HolderJobRun
	}
	return CardHolder{Kind: kind, ID: r.RunID}
}

// JobRunCardsForNode is the cards job runs and workspaces hold on one node,
// by device index, with the holder of each: one read of the partial index
// of held cards. The ledger charges each as a whole card.
func (s *Store) JobRunCardsForNode(nodeID uint) (map[int]CardHolder, error) {
	var rows []AppJobRunCard
	if err := s.reader().Select("RunID", "GPUIndex", "Holder").Where("node_id = ? AND held", nodeID).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int]CardHolder, len(rows))
	for _, r := range rows {
		out[r.GPUIndex] = holderOf(r)
	}
	return out, nil
}

// JobRunCardsByNode is JobRunCardsForNode for every node at once, for the
// fleet's single pass: one read of the held cards, which only runs that
// have not ended and running workspaces have.
func (s *Store) JobRunCardsByNode() (map[uint]map[int]CardHolder, error) {
	var rows []AppJobRunCard
	if err := s.reader().Select("RunID", "NodeID", "GPUIndex", "Holder").Where("held").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[uint]map[int]CardHolder{}
	for _, r := range rows {
		if out[r.NodeID] == nil {
			out[r.NodeID] = map[int]CardHolder{}
		}
		out[r.NodeID][r.GPUIndex] = holderOf(r)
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
