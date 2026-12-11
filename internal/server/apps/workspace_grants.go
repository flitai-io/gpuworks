package apps

import (
	"context"
	"errors"
	"strconv"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Storage mount grants (ADR 0153): platform.workspaces lets an app mount
// its own data and platform models into its workspaces; a storage beyond
// that is mounted only within a path an administrator allowed the app,
// set at import or with the app's other permissions.

func storageGrantInvalid(id uint, reason string) error {
	return messages.NewProductError(messages.ErrorAppStorageGrantInvalid,
		"storage mount grant "+strconv.FormatUint(uint64(id), 10)+" cannot be given ("+reason+")",
		map[string]any{"storage_id": id, "reason": reason})
}

// SetStorageMountGrants replaces the storage paths app's workspaces may
// mount. Each must name a storage that exists and a clean relative path
// (empty for the whole storage); the app must declare
// platform.workspaces, unless the list is empty.
func (s *Service) SetStorageMountGrants(ctx context.Context, name string, grants []dto.AppStorageMountGrant) ([]dto.AppStorageMountGrant, error) {
	wst, err := s.workspaceStore()
	if err != nil {
		return nil, err
	}
	app, spec, err := s.installed(name)
	if err != nil {
		return nil, err
	}
	rows, err := checkStorageGrants(s.store, spec, grants)
	if err != nil {
		return nil, err
	}
	if err := wst.SetAppStorageMountGrants(app.Name, rows); err != nil {
		return nil, err
	}
	return s.storageMountsDTO(app.Name), nil
}

// checkStorageGrants checks grants against the app and the storages.
func checkStorageGrants(st Store, spec *appspec.Spec, grants []dto.AppStorageMountGrant) ([]approw.StorageMountGrant, error) {
	out := make([]approw.StorageMountGrant, 0, len(grants))
	seen := map[string]bool{}
	for _, g := range grants {
		if !spec.Declares(appspec.CapPlatformWorkspaces) {
			return nil, storageGrantInvalid(g.StorageID, "capability")
		}
		rel, ok := cleanRel(g.PathPrefix)
		if !ok {
			return nil, storageGrantInvalid(g.StorageID, "path")
		}
		if _, err := st.AppStorage(g.StorageID); err != nil {
			if errors.Is(err, approw.ErrNotFound) || g.StorageID == 0 {
				return nil, storageGrantInvalid(g.StorageID, "storage")
			}
			return nil, err
		}
		key := strconv.FormatUint(uint64(g.StorageID), 10) + "\x00" + rel
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, approw.StorageMountGrant{StorageID: g.StorageID, PathPrefix: rel, ReadOnly: g.ReadOnly})
	}
	return out, nil
}

// storageMountsDTO are app's storage mount grants on the wire ([] for
// none, and on a store without workspaces).
func (s *Service) storageMountsDTO(app string) []dto.AppStorageMountGrant {
	out := []dto.AppStorageMountGrant{}
	wst, err := s.workspaceStore()
	if err != nil {
		return out
	}
	rows, err := wst.AppStorageMountGrants(app)
	if err != nil {
		s.log.Warn("read storage mount grants", "app", app, "err", err)
		return out
	}
	for _, g := range rows {
		out = append(out, dto.AppStorageMountGrant{StorageID: g.StorageID, PathPrefix: g.PathPrefix, ReadOnly: g.ReadOnly})
	}
	return out
}
