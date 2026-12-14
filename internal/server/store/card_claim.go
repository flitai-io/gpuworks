package store

import (
	"encoding/json"
	"errors"

	"gorm.io/gorm"
)

// ErrCardHeldByJobRun: an instance was to be created on a card a job run or
// a workspace holds (the claim table holds both, ADR 0154). The placement
// that chose the card read the ledger before the claim; the next placement
// sees it.
var ErrCardHeldByJobRun = errors.New("a job run or workspace holds one of the instance's cards")

// refuseJobRunCards fails the creation of an instance on a card a job run
// or a workspace holds, inside the transaction that creates it: their
// claims check the instances in their own transactions, so the two never
// both commit on one card. One indexed read of the node's held cards
// (idx_app_job_run_cards_held), none for an instance without cards.
func refuseJobRunCards(tx *gorm.DB, nodeID uint, gpuIndexes string) error {
	if gpuIndexes == "" || nodeID == 0 {
		return nil
	}
	indexes := cardIndexes(gpuIndexes)
	if len(indexes) == 0 {
		return nil
	}
	var n int64
	err := tx.Model(&AppJobRunCard{}).Where("node_id = ? AND held AND gpu_index IN ?", nodeID, indexes).Count(&n).Error
	if err != nil {
		return err
	}
	if n > 0 {
		return ErrCardHeldByJobRun
	}
	return nil
}

// cardIndexes are the card indexes of an instance's gpu_indexes column
// (none when it does not decode).
func cardIndexes(gpuIndexes string) []int {
	var indexes []int
	if json.Unmarshal([]byte(gpuIndexes), &indexes) != nil {
		return nil
	}
	return indexes
}
