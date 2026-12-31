package store

import (
	"errors"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// The tenant handle on compute containers (ADR 0173): every statement on the
// tenant's compute containers, volumes, saved images and SSH keys carries the
// tenant, and the compute containers' child tables are read by compute
// container ids this handle (or a listed cross-tenant site) read. What a method
// does not find, another tenant's row included, is ccrow.ErrNotFound.

func tenantComputeContainers(db *gorm.DB, tenant TenantID) *gorm.DB {
	return db.Model(&ComputeContainer{}).Where("tenant_id = ?", tenant)
}

func (t *TenantStore) computeContainers(db *gorm.DB) *gorm.DB {
	return tenantComputeContainers(db, t.id)
}

func (t *TenantStore) computeContainerVolumes(db *gorm.DB) *gorm.DB {
	return db.Model(&ComputeContainerVolume{}).Where("tenant_id = ?", t.id)
}

func (t *TenantStore) savedImages(db *gorm.DB) *gorm.DB {
	return db.Model(&ComputeContainerImage{}).Where("tenant_id = ?", t.id)
}

func (t *TenantStore) sshKeys(db *gorm.DB) *gorm.DB {
	return db.Model(&UserSSHKey{}).Where("tenant_id = ?", t.id)
}

// computeContainerChildren is db on the rows of one child table of the compute
// containers ids, which the caller read.
func computeContainerChildren(db *gorm.DB, ids []string) *gorm.DB {
	return db.Where("compute_container_id IN ?", ids)
}

// quotaOf is db on the quota override of account userID, an account the
// caller read.
func quotaOf(db *gorm.DB, userID uint) *gorm.DB {
	return db.Model(&UserComputeContainerQuota{}).Where("user_id = ?", userID)
}

// row reads compute container id in the tenant.
func (t *TenantStore) computeContainerRow(db *gorm.DB, id string) (ComputeContainer, error) {
	var row ComputeContainer
	err := t.computeContainers(db).Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, ccrow.ErrNotFound
	}
	return row, err
}

// ComputeContainer is compute container id with its rows.
func (t *TenantStore) ComputeContainer(id string) (ccrow.ComputeContainer, error) {
	db := t.reader()
	row, err := t.computeContainerRow(db, id)
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return oneComputeContainer(db, row)
}

func filterComputeContainers(q *gorm.DB, f ccrow.Filter) *gorm.DB {
	if f.UserID != 0 {
		q = q.Where("user_id = ?", f.UserID)
	}
	if len(f.States) > 0 {
		q = q.Where("state IN ?", f.States)
	}
	if f.Search != "" {
		pattern := likeContains(f.Search)
		q = q.Where(`(name LIKE ? ESCAPE '\' OR id LIKE ? ESCAPE '\' OR image LIKE ? ESCAPE '\')`, pattern, pattern, pattern)
	}
	if len(f.NotOf) > 0 {
		q = q.Where("(set_id = '' OR set_module NOT IN ?)", f.NotOf)
	}
	if f.NodeID != 0 {
		q = q.Where("node_id = ?", f.NodeID)
	}
	return q
}

func pageComputeContainers(q *gorm.DB, f ccrow.Filter) *gorm.DB {
	q = q.Order("created_at DESC, id DESC")
	if f.Limit > 0 {
		q = q.Limit(f.Limit).Offset(f.Offset)
	}
	return q
}

// ComputeContainers lists the tenant's compute containers, newest first, and
// how many match f.
func (t *TenantStore) ComputeContainers(f ccrow.Filter) ([]ccrow.ComputeContainer, int64, error) {
	db := t.reader()
	var total int64
	if err := filterComputeContainers(t.computeContainers(db), f).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []ComputeContainer
	if err := pageComputeContainers(filterComputeContainers(t.computeContainers(db), f), f).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out, err := loadComputeContainers(db, rows)
	return out, total, err
}
