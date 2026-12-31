package store

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// The card ledger (ADR 0173 decision 3): who holds a card whole, and when a
// card is free. Claims, instance creation and the fleet's views all read
// holders through this file, so they cannot disagree.

// CardClaim is a card a compute container's start asked for. A held row is the card's
// one holder: the partial unique index on node_id and gpu_index refuses a
// second. A row not held is a card the start named (ccrow.Want.Indexes); its
// node is the compute container's want_node_id, so it carries none.
//
// Ownership: tenant, from ComputeContainer.
type CardClaim struct {
	ComputeContainerID string `gorm:"primaryKey;size:16"`
	GPUIndex           int    `gorm:"column:gpu_index;primaryKey;autoIncrement:false"`
	Held               bool   `gorm:"primaryKey"`
	NodeID             uint   `gorm:"not null"`
	Ident              string `gorm:"size:128;not null"`
}

// ErrCardClaimed is a new instance on a card a compute container holds. It wraps
// ErrStateChanged: the placement was computed before the claim, and the next
// pass computes another.
var ErrCardClaimed = fmt.Errorf("%w: a compute container holds the card", ErrStateChanged)

// heldClaims is the one query of held cards, every tenant's: cards are shared
// by all of them.
func heldClaims(db *gorm.DB) *gorm.DB {
	return acrossTenants(db).db.Model(&CardClaim{}).Where("held")
}

func heldCardsOfNode(db *gorm.DB, nodeID uint) (map[int]string, error) {
	var rows []CardClaim
	if err := heldClaims(db).Where("node_id = ?", nodeID).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[int]string, len(rows))
	for _, r := range rows {
		out[r.GPUIndex] = r.ComputeContainerID
	}
	return out, nil
}

// CardClaimsForNode are the cards of node that are held whole, by index, with
// the holder's compute container id.
func (s *Store) CardClaimsForNode(nodeID uint) (map[int]string, error) {
	return heldCardsOfNode(s.db, nodeID)
}

// CardClaimsByNode is CardClaimsForNode for the whole fleet in one read of
// the held claims' index.
func (s *Store) CardClaimsByNode() (map[uint]map[int]string, error) {
	var rows []CardClaim
	if err := heldClaims(s.reader()).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := map[uint]map[int]string{}
	for _, r := range rows {
		if out[r.NodeID] == nil {
			out[r.NodeID] = map[int]string{}
		}
		out[r.NodeID][r.GPUIndex] = r.ComputeContainerID
	}
	return out, nil
}

// cardAt is one card of the fleet by where it is.
type cardAt struct {
	node  uint
	index int
}

// crashHold is how long the cards of an instance that failed stay with its
// deployment, which launches it again after a backoff: without it, a compute
// container that waits would take them at every crash.
const crashHold = 5 * time.Minute

// takenCards are the cards an instance claims, awake or asleep, or claimed
// until it failed a moment ago (crashHold), and those a compute container other
// than self holds, on the nodes scope keeps. One read of each.
func takenCards(db *gorm.DB, scope func(*gorm.DB) *gorm.DB, self string) (map[cardAt]bool, error) {
	var insts []Instance
	if err := acrossTenants(db).db.Select("NodeID", "DeploymentID", "State", "Phase", "GPUIndexes", "FailedAt").Scopes(scope).Find(&insts).Error; err != nil {
		return nil, err
	}
	var held []CardClaim
	if err := heldClaims(db).Scopes(scope).Find(&held).Error; err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	reserved, err := activeReservedCardsTx(db, scope, now)
	if err != nil {
		return nil, err
	}
	crashed, err := crashedLately(db, insts, now)
	if err != nil {
		return nil, err
	}
	out := map[cardAt]bool{}
	for _, in := range insts {
		if proto.InstanceClaimsCards(in.State, in.Phase) || crashed(in) {
			for _, index := range storedIndexes(in.GPUIndexes) {
				out[cardAt{in.NodeID, index}] = true
			}
		}
	}
	for _, c := range held {
		if c.ComputeContainerID != self {
			out[cardAt{c.NodeID, c.GPUIndex}] = true
		}
	}
	for _, r := range reserved {
		out[cardAt{r.NodeID, r.GPUIndex}] = true
	}
	return out, nil
}

// crashedLately tells which of insts failed less than crashHold before now while
// their deployment is still to run. Only deployments with such a failure are read.
func crashedLately(db *gorm.DB, insts []Instance, now time.Time) (func(Instance) bool, error) {
	lately := func(in Instance) bool {
		return in.State == proto.InstFailed && in.FailedAt != nil && now.Sub(*in.FailedAt) < crashHold
	}
	var ids []uint
	for _, in := range insts {
		if lately(in) {
			ids = append(ids, in.DeploymentID)
		}
	}
	slices.Sort(ids)
	active := map[uint]bool{}
	err := inChunks(slices.Compact(ids), func(chunk []uint) error {
		var found []uint
		err := acrossTenants(db).db.Model(&Deployment{}).Where("id IN ? AND desired_state = ?", chunk, DeployActive).Pluck("id", &found).Error
		for _, id := range found {
			active[id] = true
		}
		return err
	})
	return func(in Instance) bool { return lately(in) && active[in.DeploymentID] }, err
}

// cardFree reports whether a claim may take card g of node: the card can take
// work, nothing outside the platform uses it and it is not among taken. The
// one rule of "free", for claims and for ranking the fleet.
func cardFree(node *Node, g GPU, taken map[cardAt]bool) bool {
	return g.Index >= 0 && !taken[cardAt{node.ID, g.Index}] && node.CardTakesWork(g) && !g.HeldOutsidePlatform()
}

// freeCard is a card a claim may take, with the kind a claim asks by.
type freeCard struct {
	ccrow.Card
	vendor, model string
}

// freeCards are, for each of the nodes ids that has cards, those a claim by
// compute container self may take. A node with fewer than count cards nothing claims
// answers none without being loaded: that is most nodes of a full site, and a
// card's two columns cost a small part of its node.
func freeCards(tx *gorm.DB, ids []uint, self string, count int) (map[uint][]freeCard, error) {
	taken, err := takenCards(tx, func(q *gorm.DB) *gorm.DB { return q.Where("node_id IN ?", ids) }, self)
	if err != nil {
		return nil, err
	}
	out, enough, err := roomyNodes(tx, ids, taken, count)
	if err != nil || len(enough) == 0 {
		return out, err
	}
	var nodes []Node
	if err := tx.Preload("GPUs").Where("id IN ?", enough).Find(&nodes).Error; err != nil {
		return nil, err
	}
	for i := range nodes {
		node := &nodes[i]
		var cards []freeCard
		for _, g := range node.OwnedGPUs() {
			if cardFree(node, g, taken) {
				cards = append(cards, freeCard{Card: ccrow.Card{Index: g.Index, Ident: accelerator.CardIdent(g.UUID, g.PCIeBDF)},
					vendor: node.VendorOf(g), model: g.Name})
			}
		}
		slices.SortFunc(cards, func(a, b freeCard) int { return a.Index - b.Index })
		out[node.ID] = cards
	}
	return out, nil
}

// cardsOfKind are those of cards that want asks for.
func cardsOfKind(cards []freeCard, want ccrow.Want) []ccrow.Card {
	out := []ccrow.Card{}
	for _, c := range cards {
		if want.Matches(c.vendor, c.model) {
			out = append(out, c.Card)
		}
	}
	return out
}

// roomyNodes answers an empty list for every node of ids that has cards, and
// those of them with at least count cards not among taken: the most a claim of
// count could find free there, before anything else about a card is known.
func roomyNodes(tx *gorm.DB, ids []uint, taken map[cardAt]bool, count int) (map[uint][]freeCard, []uint, error) {
	var cards []GPU
	if err := tx.Select("NodeID", "Index").Where("node_id IN ?", ids).Find(&cards).Error; err != nil {
		return nil, nil, err
	}
	all := map[uint][]freeCard{}
	untaken := map[uint]int{}
	var roomy []uint
	for _, g := range cards {
		all[g.NodeID] = nil
		if g.Index >= 0 && !taken[cardAt{g.NodeID, g.Index}] {
			if untaken[g.NodeID]++; untaken[g.NodeID] == count {
				roomy = append(roomy, g.NodeID)
			}
		}
	}
	return all, roomy, nil
}

func storedIndexes(raw string) []int {
	var out []int
	if json.Unmarshal([]byte(raw), &out) != nil {
		return nil
	}
	return out
}

// refuseHeldCards refuses, in the transaction that inserts it, an instance on a
// card a compute container holds: the placement that chose it read the ledger
// before this transaction, and a claim may have come in between.
func refuseHeldCards(tx *gorm.DB, i *Instance) error {
	indexes := storedIndexes(i.GPUIndexes)
	if len(indexes) == 0 || !proto.InstanceClaimsCards(i.State, i.Phase) {
		return nil
	}
	held, err := heldCardsOfNode(tx, i.NodeID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(indexes, func(index int) bool { _, ok := held[index]; return ok }) {
		return ErrCardClaimed
	}
	return nil
}

// releaseCards gives up the cards compute container id holds; the cards its start
// named stay, for the next start.
func (t *TenantStore) releaseCards(tx *gorm.DB, id string) error {
	return computeContainerChildren(t.mark(tx), []string{id}).Where("held").Delete(&CardClaim{}).Error
}

// writeClaims replaces the card rows of compute container id: the held rows of picked
// on node, and a row not held for each card want names.
func (t *TenantStore) writeClaims(tx *gorm.DB, id string, nodeID uint, picked []ccrow.Card, want ccrow.Want) error {
	if err := computeContainerChildren(t.mark(tx), []string{id}).Delete(&CardClaim{}).Error; err != nil {
		return err
	}
	rows := make([]CardClaim, 0, len(picked)+len(want.Indexes))
	for _, c := range picked {
		rows = append(rows, CardClaim{ComputeContainerID: id, GPUIndex: c.Index, Held: true, NodeID: nodeID, Ident: c.Ident})
	}
	for _, index := range want.Indexes {
		rows = append(rows, CardClaim{ComputeContainerID: id, GPUIndex: index})
	}
	if len(rows) == 0 {
		return nil
	}
	return t.mark(tx).Create(&rows).Error
}

// computeContainerHoldings are the cards every compute container holds, one
// holding a container: from the claim that gives it the cards to the release
// that takes them back, whether its image is still being pulled or it runs.
func computeContainerHoldings(db *gorm.DB) ([]GPUHolding, error) {
	var claims []CardClaim
	if err := heldClaims(db).Order("compute_container_id, gpu_index").Find(&claims).Error; err != nil || len(claims) == 0 {
		return nil, err
	}
	var owners []ComputeContainer
	if err := acrossTenants(db).db.Select("ID", "TenantID", "UserID").
		Where("id IN (?)", heldClaims(db).Select("compute_container_id")).Find(&owners).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]ComputeContainer, len(owners))
	for _, c := range owners {
		byID[c.ID] = c
	}
	var out []GPUHolding
	for i, claim := range claims {
		if i == 0 || claims[i-1].ComputeContainerID != claim.ComputeContainerID {
			owner := byID[claim.ComputeContainerID]
			out = append(out, GPUHolding{NodeID: claim.NodeID, TenantID: owner.TenantID, OwnerAccountID: owner.UserID})
		}
		held := &out[len(out)-1]
		held.Idents = append(held.Idents, claim.Ident)
	}
	return out, nil
}
