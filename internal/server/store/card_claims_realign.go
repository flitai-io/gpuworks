package store

import "gorm.io/gorm"

// Card claims and bound cards name a card by identity and count it by device
// index, like an instance (instance_gpu_binding.go), so they follow a card a
// probe renumbered.

// cardMove is one row's card changing its device index.
type cardMove struct{ from, to int }

// cardMoves is what brings cards (index to identity, the rows of one set whose
// indexes must stay distinct) to the indexes indexOfIdent gives them. A card
// the probe does not list keeps its index, unless another card takes it: it
// then parks on a negative index, which names no card, until it comes back.
func cardMoves(cards map[int]string, indexOfIdent map[string]int) []cardMove {
	taken := map[int]bool{}
	for _, ident := range cards {
		if index, ok := indexOfIdent[ident]; ok {
			taken[index] = true
		}
	}
	var moves []cardMove
	for from, ident := range cards {
		to, listed := indexOfIdent[ident]
		switch {
		case listed && to != from:
			moves = append(moves, cardMove{from, to})
		case !listed && taken[from]:
			moves = append(moves, cardMove{from, -1 - from})
		}
	}
	return moves
}

// applyCardMoves writes moves on the rows rows selects, through indexes no
// card has, so that two cards swapping never meet on one.
func applyCardMoves(moves []cardMove, rows func() *gorm.DB) error {
	const parked = -1 << 20
	for _, m := range moves {
		if err := rows().Where("gpu_index = ?", m.from).Update("gpu_index", parked-m.from).Error; err != nil {
			return err
		}
	}
	for _, m := range moves {
		if err := rows().Where("gpu_index = ?", parked-m.from).Update("gpu_index", m.to).Error; err != nil {
			return err
		}
	}
	return nil
}

// realignComputeContainerCards moves the held and bound cards of the compute
// containers on node nodeID to the indexes its probe now reports.
func realignComputeContainerCards(tx *gorm.DB, nodeID uint, indexOfIdent map[string]int) error {
	var ids []string
	if err := acrossTenants(tx).db.Model(&ComputeContainer{}).Where("node_id = ?", nodeID).Pluck("id", &ids).Error; err != nil || len(ids) == 0 {
		return err
	}
	var claims []CardClaim
	if err := heldClaims(tx).Where("node_id = ?", nodeID).Find(&claims).Error; err != nil {
		return err
	}
	held := map[int]string{}
	for _, c := range claims {
		held[c.GPUIndex] = c.Ident
	}
	if err := applyCardMoves(cardMoves(held, indexOfIdent), func() *gorm.DB {
		return heldClaims(tx).Where("node_id = ?", nodeID)
	}); err != nil {
		return err
	}
	var bound []ComputeContainerBoundCard
	if err := inChunks(ids, func(chunk []string) error {
		var rows []ComputeContainerBoundCard
		err := computeContainerChildren(acrossTenants(tx).db, chunk).Find(&rows).Error
		bound = append(bound, rows...)
		return err
	}); err != nil {
		return err
	}
	perComputeContainer := map[string]map[int]string{}
	for _, b := range bound {
		if perComputeContainer[b.ComputeContainerID] == nil {
			perComputeContainer[b.ComputeContainerID] = map[int]string{}
		}
		perComputeContainer[b.ComputeContainerID][b.GPUIndex] = b.Ident
	}
	for id, cards := range perComputeContainer {
		if err := applyCardMoves(cardMoves(cards, indexOfIdent), func() *gorm.DB {
			return computeContainerChildren(acrossTenants(tx).db, []string{id}).Model(&ComputeContainerBoundCard{})
		}); err != nil {
			return err
		}
	}
	return nil
}
