package placement

import (
	"encoding/json"
	"fmt"
)

// DecodeStoredDocument reads a stored placement, including the former
// per-host card representation of ordinary replicas.
func DecodeStoredDocument(raw string) (Document, error) {
	var stored struct {
		Document
		NodeCards json.RawMessage `json:"node_cards"`
	}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return Document{}, err
	}
	if stored.PD == nil && len(stored.NodeCards) > 0 {
		if err := ApplyLegacyReplicaCards(stored.Units, stored.NodeCards); err != nil {
			return Document{}, err
		}
	}
	return stored.Document, nil
}

// ApplyLegacyReplicaCards projects the stored node_cards map onto ordinary
// replica ranks. The caller owns units and its followers.
func ApplyLegacyReplicaCards(units []Unit, raw []byte) error {
	var cards map[string]struct {
		GPUs   []int `json:"gpus"`
		Echoed []int `json:"gpu_indexes"`
	}
	if err := json.Unmarshal(raw, &cards); err != nil {
		return fmt.Errorf("placement.node_cards: %w", err)
	}
	for i := range units {
		unit := &units[i]
		if old, ok := cards[unit.NodeUUID]; ok {
			unit.GPUIndexes, unit.EchoedGPUIndexes = old.GPUs, old.Echoed
		}
		for j := range unit.Followers {
			rank := &unit.Followers[j]
			if old, ok := cards[rank.NodeUUID]; ok {
				rank.GPUIndexes, rank.EchoedGPUIndexes = old.GPUs, old.Echoed
			}
		}
	}
	return nil
}

// StoredCardIndexes copies a stored card list, keeping the first valid
// occurrence of each index. A missing list stays nil.
func StoredCardIndexes(indexes []int) []int {
	if indexes == nil {
		return nil
	}
	cards := make([]int, 0, len(indexes))
	seen := make(map[int]bool, len(indexes))
	for _, index := range indexes {
		if index >= 0 && !seen[index] {
			seen[index] = true
			cards = append(cards, index)
		}
	}
	return cards
}
