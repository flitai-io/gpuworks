package store

import (
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// networkRows are the prefixes of r as rows of compute container id.
func networkRows(id string, r ccrow.Reach) []ComputeContainerNetwork {
	var rows []ComputeContainerNetwork
	for list, prefixes := range map[string][]string{computeContainerAllow: r.Allow, computeContainerDeny: r.Deny} {
		for pos, prefix := range prefixes {
			rows = append(rows, ComputeContainerNetwork{ComputeContainerID: id, List: list, Pos: pos, Prefix: prefix})
		}
	}
	return rows
}

func (t *TenantStore) createNetworks(tx *gorm.DB, id string, r ccrow.Reach) error {
	rows := networkRows(id, r)
	if len(rows) == 0 {
		return nil
	}
	return t.mark(tx).Create(&rows).Error
}

// setComputeContainerReach is the write of
// AuditedTenantComputeContainers.SetComputeContainerReach.
func (t *TenantStore) setComputeContainerReach(by *Audit, id string, r ccrow.Reach) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
		row.NetworkMode = r.Mode
		if err := t.saveComputeContainer(tx, row); err != nil {
			return unchanged, err
		}
		if err := computeContainerChildren(t.mark(tx), []string{id}).Delete(&ComputeContainerNetwork{}).Error; err != nil {
			return unchanged, err
		}
		return bodyChanged, t.createNetworks(tx, id, r)
	})
}
