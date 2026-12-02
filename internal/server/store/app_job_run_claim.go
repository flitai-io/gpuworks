package store

import (
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Creating a run claims its cards (ADR 0113, ADR 0114): every rank's, in one
// transaction, named or picked by a rule from the cards idle as read inside
// that transaction, so no other claim can come between the read and the
// write.

// newRanks are the ranks a new run asks for: in.Ranks, or the one rank of
// in.NodeID and in.Cards.
func newRanks(in approw.NewJobRun) []approw.NewJobRank {
	if len(in.Ranks) > 0 {
		return in.Ranks
	}
	return []approw.NewJobRank{{NodeID: in.NodeID, Cards: in.Cards}}
}

// cardUsable says why a card the job cannot use is left out or refused
// (approw.CardVendor, approw.CardMemory), "" when it can use it.
func cardUsable(card approw.NodeCard, want approw.NewJobRank) string {
	switch {
	case len(want.Vendors) > 0 && !slices.Contains(want.Vendors, card.Vendor):
		return approw.CardVendor
	case want.MinMemoryBytes > 0 && card.MemoryBytes < want.MinMemoryBytes:
		return approw.CardMemory
	}
	return ""
}

// rankCards are the cards one rank takes, as read inside the transaction:
// the ones it names, each of them idle and usable by the job, or the ones
// its rule picks among the idle, usable cards in index order.
func rankCards(tx *gorm.DB, rank int, want approw.NewJobRank) ([]approw.NodeCard, error) {
	if len(want.Cards) == 0 && want.Rule == nil {
		return nil, nil
	}
	node, err := nodeJobCards(tx, want.NodeID)
	if err != nil {
		return nil, err
	}
	if want.Rule != nil {
		var idle []approw.NodeCard
		for _, c := range node {
			if c.Busy == "" && cardUsable(c, want) == "" {
				idle = append(idle, c)
			}
		}
		need := want.Rule.Min
		if want.Rule.Kind == approw.CardRuleCount {
			need = want.Rule.Count
		}
		if len(idle) < need {
			return nil, &approw.CardsShortError{Rank: rank, NodeID: want.NodeID, Want: need, Idle: len(idle)}
		}
		if want.Rule.Kind == approw.CardRuleCount {
			idle = idle[:need]
		}
		return idle, nil
	}
	byIndex := make(map[int]approw.NodeCard, len(node))
	for _, c := range node {
		byIndex[c.Index] = c
	}
	out := make([]approw.NodeCard, 0, len(want.Cards))
	for _, c := range want.Cards {
		card, ok := byIndex[c.Index]
		reason := ""
		switch {
		case !ok:
			reason = approw.CardMissing
		case card.Busy != "":
			reason = card.Busy
		default:
			reason = cardUsable(card, want)
		}
		if reason != "" {
			return nil, &approw.CardClaimError{Index: c.Index, Reason: reason, Rank: rank, NodeID: want.NodeID}
		}
		out = append(out, card)
	}
	return out, nil
}

// claimRanks resolves every rank's cards and checks that the ranks hold as
// many each: a rule with Equalize trims them all to the smallest rank's
// count (lowest indexes kept); otherwise a rank with another count than
// rank 0's is refused (*approw.RankCardsMismatchError).
func claimRanks(tx *gorm.DB, runID string, ranks []approw.NewJobRank) ([]AppJobRunCard, int, error) {
	picked := make([][]approw.NodeCard, len(ranks))
	equalize := false
	for rank, want := range ranks {
		cards, err := rankCards(tx, rank, want)
		if err != nil {
			return nil, 0, err
		}
		picked[rank] = cards
		equalize = equalize || (want.Rule != nil && want.Rule.Equalize)
	}
	count := len(picked[0])
	for _, cards := range picked {
		count = min(count, len(cards))
	}
	var out []AppJobRunCard
	for rank, cards := range picked {
		switch {
		case equalize:
			cards = cards[:count]
		case len(cards) != len(picked[0]):
			return nil, 0, &approw.RankCardsMismatchError{Rank: rank, Given: len(cards), Want: len(picked[0])}
		}
		for _, c := range cards {
			out = append(out, AppJobRunCard{RunID: runID, NodeRank: rank, GPUIndex: c.Index, NodeID: ranks[rank].NodeID, Ident: c.Ident, Held: true})
		}
	}
	if equalize {
		return out, count, nil
	}
	return out, len(picked[0]), nil
}

// CreateAppJobRun stores a run with its ranks and claims every rank's cards
// in one transaction: all of them, or none. Each card must be one of its
// rank's node's, able to take work, used by nothing outside the platform,
// claimed by no instance (awake or asleep), held by no other run and usable
// by the job (its vendor, its memory), as read inside the transaction (a
// *approw.CardClaimError names the first that is not, with its rank); a
// rank's rule picks from the cards that are (*approw.CardsShortError when
// too few are). Two runs asking for one card at once cannot both commit:
// the writer runs one transaction at a time, and the partial unique index
// on held cards refuses a second holder whatever the code above does. A
// master port another run that has not ended holds on rank 0's node is
// refused the same way (approw.ErrMasterPortTaken). The instance must exist
// (ErrNotFound). The same transaction applies the instance's retention
// (pruneJobRuns), whose deleted runs it returns so their containers can go.
func (s *Store) CreateAppJobRun(in approw.NewJobRun) (approw.JobRunCreated, error) {
	now := time.Now().UTC()
	ranks := newRanks(in)
	via := in.CreatedVia
	if via == "" {
		via = approw.CreatedViaConsole
	}
	row := AppJobRun{
		ID: in.ID, InstanceID: in.InstanceID, App: in.App, Job: in.Job, State: proto.AppJobPending,
		NodeID: ranks[0].NodeID, GPUCount: in.GPUCount, MasterPort: in.MasterPort,
		CreatedVia: via, CreatedBy: in.CreatedBy, GroupName: in.Group,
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
		cards, perRank, err := claimRanks(tx, in.ID, ranks)
		if err != nil {
			return err
		}
		row.GPUCount = perRank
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
		pruned, err := pruneJobRuns(tx, in.InstanceID)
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
