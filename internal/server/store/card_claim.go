package store

import (
	"encoding/json"
	"errors"

	"gorm.io/gorm"
)

// ErrCardHeldByJobRun: an instance was to be created on a card a job run
// holds. The placement that chose the card read the ledger before the run
// claimed it; the next placement sees the claim.
var ErrCardHeldByJobRun = errors.New("a job run holds one of the instance's cards")

// refuseJobRunCards fails the creation of an instance on a card a job run
// holds, inside the transaction that creates it: a job run's claim checks
// the instances in its own transaction, so the two never both commit on
// one card. One indexed read of the node's held cards
// (idx_app_job_run_cards_held), none for an instance without cards.
func refuseJobRunCards(tx *gorm.DB, nodeID uint, gpuIndexes string) error {
	if gpuIndexes == "" || nodeID == 0 {
		return nil
	}
	var indexes []int
	if json.Unmarshal([]byte(gpuIndexes), &indexes) != nil || len(indexes) == 0 {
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
