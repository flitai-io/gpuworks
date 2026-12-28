package store

import (
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Declared ports and the idle bookkeeping of a compute container. Neither is part of
// its node's body.

func portRow(id string, pos int, p ccrow.Port) *ComputeContainerPort {
	return &ComputeContainerPort{ComputeContainerID: id, Port: p.Port, Pos: pos, Name: p.Name, Protocol: p.Protocol,
		Visibility: p.Visibility, EntryPort: p.EntryPort}
}

func (t *TenantStore) portsOf(tx *gorm.DB, id string) *gorm.DB {
	return computeContainerChildren(t.mark(tx), []string{id}).Model(&ComputeContainerPort{})
}

// addComputeContainerPort is the write of
// AuditedTenantComputeContainers.AddComputeContainerPort.
func (t *TenantStore) addComputeContainerPort(by *Audit, id string, p ccrow.Port) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, _ *ComputeContainer) (computeContainerChange, error) {
		var ports []ComputeContainerPort
		if err := t.portsOf(tx, id).Find(&ports).Error; err != nil {
			return unchanged, err
		}
		pos := 0
		for _, q := range ports {
			if q.Port == p.Port || q.Name == p.Name {
				return unchanged, ccrow.ErrNameTaken
			}
			pos = max(pos, q.Pos+1)
		}
		p.EntryPort = 0
		return rowChanged, t.mark(tx).Create(portRow(id, pos, p)).Error
	})
}

// onePort changes the declared port port of compute container id with change, which
// answers how many rows it wrote; none is ccrow.ErrNotFound.
func (t *TenantStore) onePort(by *Audit, id string, port int, change func(q *gorm.DB) *gorm.DB) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, _ *ComputeContainer) (computeContainerChange, error) {
		result := change(t.portsOf(tx, id).Where("port = ?", port))
		if result.Error == nil && result.RowsAffected == 0 {
			return unchanged, ccrow.ErrNotFound
		}
		return rowChanged, result.Error
	})
}

// removeComputeContainerPort is the write of
// AuditedTenantComputeContainers.RemoveComputeContainerPort.
func (t *TenantStore) removeComputeContainerPort(by *Audit, id string, port int) (ccrow.ComputeContainer, error) {
	return t.onePort(by, id, port, func(q *gorm.DB) *gorm.DB { return q.Delete(&ComputeContainerPort{}) })
}

// setComputeContainerPortVisibility is the write of
// AuditedTenantComputeContainers.SetComputeContainerPortVisibility.
func (t *TenantStore) setComputeContainerPortVisibility(by *Audit, id string, port int, visibility string) (ccrow.ComputeContainer, error) {
	return t.onePort(by, id, port, func(q *gorm.DB) *gorm.DB { return q.Update("visibility", visibility) })
}

// AssignComputeContainerEntryPort gives a declared port the first port of pool
// no compute container's port holds, unless it holds one of pool already, and
// answers it; 0 when every one is taken. It is released when the compute
// container stops.
func (t *TenantStore) AssignComputeContainerEntryPort(id string, port int, pool []int) (int, error) {
	assigned := 0
	_, err := t.changeComputeContainer(nil, id, func(tx *gorm.DB, _ *ComputeContainer) (computeContainerChange, error) {
		var row ComputeContainerPort
		if err := t.portsOf(tx, id).Where("port = ?", port).Limit(1).Find(&row).Error; err != nil {
			return unchanged, err
		}
		if row.Port == 0 {
			return unchanged, ccrow.ErrNotFound
		}
		if slices.Contains(pool, row.EntryPort) {
			assigned = row.EntryPort
			return unchanged, nil
		}
		used, err := entryPortsInUse(tx)
		if err != nil {
			return unchanged, err
		}
		for _, p := range pool {
			if p > 0 && !slices.Contains(used, p) {
				assigned = p
				break
			}
		}
		if assigned == 0 {
			return unchanged, nil
		}
		return rowChanged, t.portsOf(tx, id).Where("port = ?", port).Update("entry_port", assigned).Error
	})
	return assigned, err
}

// keepComputeContainerUntil is the write of
// AuditedTenantComputeContainers.KeepComputeContainerUntil.
func (t *TenantStore) keepComputeContainerUntil(by *Audit, id string, until *time.Time) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
		row.KeepUntil = utcTime(until)
		row.UpdatedAt = time.Now().UTC()
		return rowChanged, t.saveComputeContainer(tx, row)
	})
}
