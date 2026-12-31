package store

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// The claim of a compute container's cards (ADR 0173 decision 4). It runs inside one
// write transaction, and the store has one writer, so what it reads cannot
// change before it writes; the partial unique index on held claims refuses a
// second holder of a card whatever the code does.
//
// The queue is first come first served per vendor and model: a waiting compute
// container keeps, on its one wait node, as many free cards of the model as it
// asks for (and the cards it names) from every later request.

// The states the partial indexes of migration 341 are over: the condition
// must be written as they state it for a read to use them.
const (
	whereWaiting = "state = '" + proto.ComputeContainerWaiting + "'"
	whereRunning = "state = '" + proto.ComputeContainerRunning + "'"
)

// claimPlan is what a claim would take, worked out by reads alone.
type claimPlan struct {
	want       ccrow.Want
	volume     ComputeContainerVolume
	local      bool
	candidates []ccrow.Candidate
	bound      []ComputeContainerBoundCard
	ahead      int
	// mayKeep: while it waits, row may keep the free cards of a node from
	// others. Not when its owner's earlier requests already keep all that the
	// quota lets them have at once.
	mayKeep bool
	pick
}

// claimFacts is what planning a claim reads: from a claim's own transaction
// or reads, or once for a whole pass over the queue.
type claimFacts interface {
	// refusesOwner is why the owner's account may be given nothing, if so.
	refusesOwner(row *ComputeContainer) error
	// used counts the cards the owner's other compute containers hold.
	used(row *ComputeContainer) (int, error)
	volume(id string) (ComputeContainerVolume, bool, error)
	bound(row *ComputeContainer) ([]ComputeContainerBoundCard, error)
	waiting() (waitingQueue, error)
	cards(row *ComputeContainer, want ccrow.Want, candidates []ccrow.Candidate) cardSource
}

// planClaim works out what claim would take for row. queued says row already
// waits.
func planClaim(facts claimFacts, row *ComputeContainer, claim ccrow.Claim, queued bool) (claimPlan, error) {
	p := claimPlan{want: claim.Want}
	p.want.Indexes = sortedIndexes(p.want.Indexes)
	if len(p.want.Indexes) > 0 {
		p.want.Count = len(p.want.Indexes)
	}
	if queued {
		if err := facts.refusesOwner(row); err != nil {
			return p, err
		}
	}
	limited, used := claim.Quota.MaxCards > 0 && p.want.Count > 0, 0
	if max := claim.Quota.MaxCards; limited {
		var err error
		used, err = facts.used(row)
		if err != nil {
			return p, err
		}
		if used+p.want.Count > max {
			return p, &ccrow.QuotaError{Kind: ccrow.QuotaCards, Used: used, Want: p.want.Count, Limit: max}
		}
	}
	var err error
	if p.volume, p.local, err = facts.volume(row.VolumeID); err != nil {
		return p, err
	}
	p.candidates = claimCandidates(row, claim, p.want, p.volume, p.local)
	// A compute container not stored yet (no binding) has no bound cards to read.
	if row.Binding != 0 {
		if p.bound, err = facts.bound(row); err != nil {
			return p, err
		}
	}
	waiting, err := facts.waiting()
	if err != nil {
		return p, err
	}
	queue := waiting.before(row, p.want, queued)
	p.ahead = queue.ahead
	p.mayKeep = !limited || used+queue.own+p.want.Count <= claim.Quota.MaxCards
	p.pick, err = pickCards(row, p.want, p.candidates, p.bound, queue, facts.cards(row, p.want, p.candidates))
	return p, err
}

// txClaimFacts reads for one claim through db.
type txClaimFacts struct {
	t  *TenantStore
	db *gorm.DB
}

// A lock stops sign-ins for a while, not what the account asked for before; a
// disabled account gets nothing.
func (f txClaimFacts) refusesOwner(row *ComputeContainer) error {
	owner, err := f.t.account(f.db, row.UserID)
	if err != nil {
		return err
	}
	return AccountRefusal(&owner, AccountUseAPIKey, time.Now().UTC())
}

func (f txClaimFacts) used(row *ComputeContainer) (int, error) {
	var ids []string
	if err := f.t.computeContainers(f.t.mark(f.db)).Where("user_id = ? AND id <> ? AND set_module = ''", row.UserID, row.ID).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	used := int64(0)
	if len(ids) > 0 {
		if err := computeContainerChildren(f.t.mark(f.db), ids).Model(&CardClaim{}).Where("held").Count(&used).Error; err != nil {
			return 0, err
		}
	}
	return int(used), nil
}

func (f txClaimFacts) volume(id string) (ComputeContainerVolume, bool, error) {
	return f.t.claimVolume(f.db, id)
}

func (f txClaimFacts) bound(row *ComputeContainer) ([]ComputeContainerBoundCard, error) {
	var bound []ComputeContainerBoundCard
	err := computeContainerChildren(f.t.mark(f.db), []string{row.ID}).Order("gpu_index").Find(&bound).Error
	return bound, err
}

func (f txClaimFacts) waiting() (waitingQueue, error) { return readQueue(f.db) }

func (f txClaimFacts) cards(row *ComputeContainer, want ccrow.Want, candidates []ccrow.Candidate) cardSource {
	return &candidateCards{tx: f.db, self: row.ID, want: want, candidates: candidates, read: map[uint][]freeCard{}, memory: map[uint]int64{}}
}

// claimCards takes the cards claim asks for, for row, on the first candidate
// that has them, or queues row when claim.Wait is set (or queued says row
// already waits). It writes row's new state and card rows; row carries what
// the caller changed besides.
func (t *TenantStore) claimCards(tx *gorm.DB, row *ComputeContainer, claim ccrow.Claim, queued bool) error {
	p, err := planClaim(txClaimFacts{t, tx}, row, claim, queued)
	if err != nil {
		return err
	}
	return t.settleClaim(tx, row, claim, p, queued)
}

// settleClaim writes what p, the plan of claim, came to.
func (t *TenantStore) settleClaim(tx *gorm.DB, row *ComputeContainer, claim ccrow.Claim, p claimPlan, queued bool) error {
	want, on, picked, boundRows, volume, local := p.want, p.on, p.cards, p.bound, p.volume, p.local
	row.WantVendor, row.WantModel, row.WantCount, row.WantNodeID = want.Vendor, want.Model, want.Count, want.NodeID
	row.WantCPUMillis, row.WantMemoryBytes = want.Size.CPUMillis, want.Size.MemoryBytes
	row.UpdatedAt = time.Now().UTC()
	if on == nil {
		return t.queueClaim(tx, row, claim, p, queued)
	}
	rebound := !sameCards(boundRows, picked)
	if rebound && (row.Created || len(boundRows) > 0) {
		row.Binding++
	}
	row.NodeID, row.CPUMillis, row.MemoryBytes, row.ShmBytes = on.NodeID, on.CPUMillis, on.MemoryBytes, on.ShmBytes
	row.State, row.WaitSince, row.WaitDeadline, row.WaitNodeID = proto.ComputeContainerPending, nil, nil, 0
	if err := t.writeClaims(tx, row.ID, on.NodeID, picked, want); err != nil {
		return err
	}
	if rebound {
		if err := computeContainerChildren(t.mark(tx), []string{row.ID}).Delete(&ComputeContainerBoundCard{}).Error; err != nil {
			return err
		}
		for _, c := range picked {
			if err := t.mark(tx).Create(&ComputeContainerBoundCard{ComputeContainerID: row.ID, GPUIndex: c.Index, Ident: c.Ident}).Error; err != nil {
				return err
			}
		}
	}
	if local && volume.NodeID == 0 {
		if err := t.computeContainerVolumes(t.mark(tx)).Where("id = ?", volume.ID).Update("node_id", on.NodeID).Error; err != nil {
			return err
		}
	}
	return t.saveComputeContainer(tx, row)
}

// saveComputeContainer writes every column of row, read in this transaction.
func (t *TenantStore) saveComputeContainer(tx *gorm.DB, row *ComputeContainer) error {
	return t.computeContainers(t.mark(tx)).Where("id = ?", row.ID).Select("*").Omit("id", "tenant_id", "created_at").
		Omit(clause.Associations).Updates(row).Error
}

// claimVolume reads the compute container's volume and whether its storage is
// local to a node.
func (t *TenantStore) claimVolume(tx *gorm.DB, id string) (ComputeContainerVolume, bool, error) {
	var volume ComputeContainerVolume
	if id == "" {
		return volume, false, nil
	}
	err := t.computeContainerVolumes(t.mark(tx)).Where("id = ?", id).First(&volume).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return volume, false, ccrow.ErrVolumeMissing
	}
	if err != nil {
		return volume, false, err
	}
	var storage Storage
	if err := tx.Select("type").Where("id = ?", volume.StorageID).First(&storage).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return volume, false, ccrow.ErrVolumeMissing
		}
		return volume, false, err
	}
	return volume, localStorage(storage), nil
}

// localStorage reports whether a volume on st stays on one node.
func localStorage(st Storage) bool { return !proto.StorageShared(st.Type) }

// claimCandidates drops the candidates the compute container cannot run on: its
// container, once created, and a local volume, once placed, fix its node.
func claimCandidates(row *ComputeContainer, claim ccrow.Claim, want ccrow.Want, volume ComputeContainerVolume, local bool) []ccrow.Candidate {
	var out []ccrow.Candidate
	for _, c := range claim.Candidates {
		switch {
		case want.NodeID != 0 && c.NodeID != want.NodeID:
		case row.Created && row.NodeID != 0 && c.NodeID != row.NodeID:
		case local && volume.NodeID != 0 && c.NodeID != volume.NodeID:
		default:
			out = append(out, c)
		}
	}
	return out
}

// claimQueue is what the earlier waiters of the same kind of card keep.
type claimQueue struct {
	ahead int
	// count and named are, by node, how many cards waiters keep and which
	// they name.
	count map[uint]int
	named map[uint]map[int]bool
	own   int // cards of any kind the earlier requests of the same owner keep
}

// waitingQueue is every waiting compute container, first come first, with the cards
// the ones kept somewhere name.
type waitingQueue struct {
	rows  []ComputeContainer
	named map[string][]int
}

// readQueue reads the queue. It reads across tenants, since cards are shared
// by all of them.
func readQueue(tx *gorm.DB) (waitingQueue, error) {
	q := waitingQueue{named: map[string][]int{}}
	if err := acrossTenants(tx).db.Model(&ComputeContainer{}).Select("id", "user_id", "want_vendor", "want_model", "want_count", "wait_node_id", "wait_since", "set_id").
		Where(whereWaiting).Order("wait_since, id").Find(&q.rows).Error; err != nil {
		return q, err
	}
	var kept []string
	for _, w := range q.rows {
		if w.WaitNodeID != 0 {
			kept = append(kept, w.ID)
		}
	}
	err := inChunks(kept, func(chunk []string) error {
		var named []CardClaim
		if err := computeContainerChildren(acrossTenants(tx).db, chunk).Where("held = ?", false).Find(&named).Error; err != nil {
			return err
		}
		for _, c := range named {
			q.named[c.ComputeContainerID] = append(q.named[c.ComputeContainerID], c.GPUIndex)
		}
		return nil
	})
	return q, err
}

// before is what the waiting compute containers that come before row keep of want's
// kind: every one for a new request, the earlier ones for a waiting one
// (queued). The other members of row's own set are none: they have or wait for
// their cards together.
func (q waitingQueue) before(row *ComputeContainer, want ccrow.Want, queued bool) claimQueue {
	out := claimQueue{count: map[uint]int{}, named: map[uint]map[int]bool{}}
	sets := map[string]bool{}
	for _, w := range q.rows {
		if w.ID == row.ID || (w.SetID != "" && w.SetID == row.SetID) {
			continue
		}
		if queued && row.WaitSince != nil && w.WaitSince != nil &&
			(w.WaitSince.After(*row.WaitSince) || (w.WaitSince.Equal(*row.WaitSince) && w.ID > row.ID)) {
			continue
		}
		if w.UserID == row.UserID && w.WaitNodeID != 0 && w.SetID == "" {
			out.own += w.WantCount
		}
		if !sameKind(w.WantVendor, w.WantModel, want) {
			continue
		}
		if w.SetID == "" || !sets[w.SetID] {
			out.ahead++ // a set is one request
			sets[w.SetID] = true
		}
		node := w.WaitNodeID
		if node == 0 {
			continue
		}
		out.count[node] += w.WantCount
		for _, index := range q.named[w.ID] {
			if out.named[node] == nil {
				out.named[node] = map[int]bool{}
			}
			out.named[node][index] = true
		}
	}
	return out
}

// sameKind reports whether a waiter of vendor and model queues with want.
func sameKind(vendor, model string, want ccrow.Want) bool {
	return strings.EqualFold(vendor, want.Vendor) && strings.EqualFold(model, want.Model)
}

// pick is what a claim finds: the candidate that has the cards, nil when none
// has, and the cards. noMemory: a candidate has the cards, but its memory is
// given to others.
type pick struct {
	on       *ccrow.Candidate
	cards    []ccrow.Card
	noMemory bool
}

// pickCards is the first candidate that has the cards and the memory, the
// compute container's own container's cards on its own node first.
func pickCards(row *ComputeContainer, want ccrow.Want, candidates []ccrow.Candidate, bound []ComputeContainerBoundCard, queue claimQueue, free cardSource) (pick, error) {
	var out pick
	find := func(c *ccrow.Candidate, boundOnly bool) ([]ccrow.Card, bool, error) {
		if want.Count == 0 {
			ok, err := free.exists(c.NodeID)
			return nil, ok, err
		}
		cards, ok, err := free.on(c.NodeID)
		if err != nil || !ok {
			return nil, false, err
		}
		avail := slices.DeleteFunc(slices.Clone(cards), func(card ccrow.Card) bool { return queue.named[c.NodeID][card.Index] })
		// What earlier waiters keep by count, beyond the cards they name.
		kept := max(queue.count[c.NodeID]-len(queue.named[c.NodeID]), 0)
		if len(avail)-kept < want.Count {
			return nil, false, nil
		}
		var picked []ccrow.Card
		if len(want.Indexes) > 0 && c.NodeID == want.NodeID {
			for _, index := range want.Indexes {
				i := slices.IndexFunc(avail, func(card ccrow.Card) bool { return card.Index == index })
				if i < 0 {
					return nil, false, nil
				}
				picked = append(picked, avail[i])
			}
			return picked, true, nil
		}
		if c.NodeID == row.NodeID {
			for _, b := range bound {
				i := slices.IndexFunc(avail, func(card ccrow.Card) bool { return sameCard(b, card) })
				if i >= 0 && len(picked) < want.Count {
					picked = append(picked, avail[i])
					avail = slices.Delete(avail, i, i+1)
				}
			}
		}
		if boundOnly && (len(picked) != want.Count || len(bound) != want.Count) {
			return nil, false, nil
		}
		picked = append(picked, avail[:want.Count-len(picked)]...)
		slices.SortFunc(picked, func(a, b ccrow.Card) int { return a.Index - b.Index })
		return picked, true, nil
	}
	try := func(c *ccrow.Candidate, boundOnly bool) (bool, error) {
		cards, ok, err := find(c, boundOnly)
		if err != nil || !ok {
			return false, err
		}
		given, err := free.memoryGiven(c.NodeID)
		if err != nil {
			return false, err
		}
		if given+c.MemoryBytes > c.NodeMemoryBytes {
			out.noMemory = true
			return false, nil
		}
		out = pick{on: c, cards: cards}
		return true, nil
	}
	if len(bound) > 0 && want.Count == len(bound) {
		for i := range candidates {
			if candidates[i].NodeID != row.NodeID {
				continue
			}
			if ok, err := try(&candidates[i], true); err != nil || ok {
				return out, err
			}
		}
	}
	for i := range candidates {
		if ok, err := try(&candidates[i], false); err != nil || ok {
			return out, err
		}
	}
	return out, nil
}

// cardSource answers what of a candidate node a claim may still take.
type cardSource interface {
	// on is the free cards of node; ok is false when the node has none to
	// speak of.
	on(node uint) (cards []ccrow.Card, ok bool, err error)
	exists(node uint) (bool, error)
	// memoryGiven is the memory the node's other compute containers have.
	memoryGiven(node uint) (int64, error)
}

// candidateCards reads the free cards of a claim's candidates as they are
// tried: the first one asked for alone, which most claims end with, the rest
// by chunks, so that a claim nothing satisfies does not read node by node.
type candidateCards struct {
	tx         *gorm.DB
	self       string
	want       ccrow.Want
	candidates []ccrow.Candidate
	read       map[uint][]freeCard
	asked      int
	memory     map[uint]int64
	weighed    int // times memory was read
}

func (f *candidateCards) exists(node uint) (bool, error) {
	var n int64
	err := f.tx.Model(&Node{}).Where("id = ?", node).Count(&n).Error
	return n > 0, err
}

func (f *candidateCards) on(node uint) ([]ccrow.Card, bool, error) {
	if cards, ok := f.read[node]; ok {
		return cardsOfKind(cards, f.want), true, nil
	}
	f.asked++
	found, err := freeCards(f.tx, chunkFrom(f, node, f.asked, f.read), f.self, f.want.Count)
	if err != nil {
		return nil, false, err
	}
	maps.Copy(f.read, found)
	cards, ok := f.read[node]
	return cardsOfKind(cards, f.want), ok, nil
}

func (f *candidateCards) memoryGiven(node uint) (int64, error) {
	if given, ok := f.memory[node]; ok {
		return given, nil
	}
	f.weighed++
	ids := chunkFrom(f, node, f.weighed, f.memory)
	found, err := memoryGiven(f.tx, onNodes(ids), f.self)
	for _, id := range ids {
		f.memory[id] = found[id]
	}
	return f.memory[node], err
}

// chunkFrom is node alone the first time one asks, then node and the
// candidates after it that are not known yet.
func chunkFrom[V any](f *candidateCards, node uint, asked int, known map[uint]V) []uint {
	ids := []uint{node}
	if asked == 1 {
		return ids
	}
	from := slices.IndexFunc(f.candidates, func(c ccrow.Candidate) bool { return c.NodeID == node })
	for _, c := range f.candidates[from+1:] {
		if _, ok := known[c.NodeID]; !ok && len(ids) < setChunk {
			ids = append(ids, c.NodeID)
		}
	}
	return ids
}

// noCards is the *ccrow.BusyError a claim for row that would not queue ends
// with, found by reads alone so that it costs no transaction. It is nil when
// the claim may succeed or ends otherwise: the transaction decides that.
func (t *TenantStore) noCards(db *gorm.DB, row *ComputeContainer, claim ccrow.Claim) error {
	p, err := planClaim(txClaimFacts{t, db}, row, claim, false)
	if err != nil || p.on != nil {
		return nil //nolint:nilerr // Only an early answer: the transaction meets the same failure and reports it.
	}
	return p.busy()
}

func (p claimPlan) busy() *ccrow.BusyError {
	return &ccrow.BusyError{Ahead: p.ahead, Memory: p.noMemory}
}

// queueClaim refuses a claim no candidate satisfies, or keeps the compute container
// waiting with its one wait node: the one it has while that is still a
// candidate, so what it keeps adds up, else the first; none when it may not
// keep cards from others.
func (t *TenantStore) queueClaim(tx *gorm.DB, row *ComputeContainer, claim ccrow.Claim, p claimPlan, queued bool) error {
	if !queued && claim.Wait == nil {
		return p.busy()
	}
	if row.State != proto.ComputeContainerWaiting {
		var n int64
		if err := acrossTenants(tx).db.Model(&ComputeContainer{}).Where(whereWaiting).Count(&n).Error; err != nil {
			return err
		}
		if n >= ccrow.MaxWaiting {
			return ccrow.ErrQueueFull
		}
		now := time.Now().UTC()
		row.State, row.WaitSince = proto.ComputeContainerWaiting, &now
	}
	if claim.Wait != nil {
		deadline := claim.Wait.UTC()
		row.WaitDeadline = &deadline
	}
	switch {
	case !p.mayKeep || len(p.candidates) == 0:
		row.WaitNodeID = 0
	case !keepsWaitNode(p.candidates, row):
		row.WaitNodeID = p.candidates[0].NodeID
	}
	if err := t.writeClaims(tx, row.ID, 0, nil, p.want); err != nil {
		return err
	}
	return t.saveComputeContainer(tx, row)
}

// keepsWaitNode reports whether the node row waits on is still a candidate.
func keepsWaitNode(candidates []ccrow.Candidate, row *ComputeContainer) bool {
	return slices.ContainsFunc(candidates, func(c ccrow.Candidate) bool { return c.NodeID == row.WaitNodeID })
}

func sameCard(b ComputeContainerBoundCard, c ccrow.Card) bool {
	if b.Ident != "" && c.Ident != "" {
		return b.Ident == c.Ident
	}
	return b.GPUIndex == c.Index
}

func sameCards(bound []ComputeContainerBoundCard, picked []ccrow.Card) bool {
	if len(bound) != len(picked) {
		return false
	}
	for _, c := range picked {
		if !slices.ContainsFunc(bound, func(b ComputeContainerBoundCard) bool { return sameCard(b, c) }) {
			return false
		}
	}
	return true
}

func sortedIndexes(in []int) []int {
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
