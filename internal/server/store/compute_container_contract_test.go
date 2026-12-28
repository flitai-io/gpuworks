package store

import "gpuworks.ai/gpuworks/internal/server/computecontainer"

var (
	_ computecontainer.TenantStore  = (*TenantStore)(nil)
	_ computecontainer.TenantWrites = (*AuditedTenantComputeContainers)(nil)
	_ computecontainer.SiteWrites   = (*AuditedComputeContainers)(nil)
)

// platformStore is *Store as the composition root hands it to the service:
// only InTenant is narrowed.
type platformStore struct{ *Store }

func (s platformStore) InTenant(id uint) computecontainer.TenantStore {
	return s.Store.InTenant(TenantID(id))
}

var _ computecontainer.Store = platformStore{}
