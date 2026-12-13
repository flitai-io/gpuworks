package apps

import (
	"context"
	"errors"
	"strconv"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Storage mount grants (ADR 0153): platform.workspaces lets an app mount
// its own data and platform models into its workspaces; a storage beyond
// that is mounted only within a path an administrator allowed the app,
// set at import or with the app's other permissions.

// The fields of a storage mount grant a refusal names (the request's JSON
// names), and why a row is refused (APP_STORAGE_GRANT_INVALID's reason;
// the path reasons are relPath's).
const (
	grantFieldStorage = "storage_id"
	grantFieldPrefix  = "path_prefix"

	grantRequired       = "required"
	grantUnknownStorage = "unknown_storage"
	grantCapability     = "capability"
)

// storageGrantsInvalid refuses storage mount grants: the error names the
// first problem, Problems every one (one per field of a row at fault), each
// APP_STORAGE_GRANT_INVALID with the row (1-based), the field and the
// reason, so a form can show each beside its field.
type storageGrantsInvalid struct {
	*messages.ProductError
	Problems []dto.ProductMessage
}

func (e *storageGrantsInvalid) Unwrap() error { return e.ProductError }

// StorageMountProblems are the refused rows' problems, for the response body.
func (e *storageGrantsInvalid) StorageMountProblems() []dto.ProductMessage { return e.Problems }

// storageGrantProblem is row's (1-based) field refused for reason, with
// the storage it names (unknown_storage) or the bound it passed
// (path_too_long).
func storageGrantProblem(row int, field, reason string, g dto.AppStorageMountGrant) dto.ProductMessage {
	params := map[string]any{"row": row, "field": field, "reason": reason}
	fallback := "storage mount " + strconv.Itoa(row) + ": "
	switch reason {
	case grantRequired:
		fallback += "no storage is chosen"
	case grantUnknownStorage:
		params["storage_id"] = g.StorageID
		fallback += "storage " + strconv.FormatUint(uint64(g.StorageID), 10) + " does not exist"
	case relAbsolute:
		fallback += "the path prefix must be relative to the storage's root, not start with /"
	case relOutside:
		fallback += "the path prefix climbs out of the storage (..)"
	case relTooLong:
		params["max"] = workspacePathMax
		fallback += "the path prefix is longer than " + strconv.Itoa(workspacePathMax) + " bytes"
	case mountReserved:
		fallback += "the path prefix lies in a path the platform keeps for itself (its .gpuworks directory, a model directory)"
	default:
		fallback += "the path prefix holds a character a path cannot (NUL)"
	}
	return dto.ProductMessage{Code: messages.ErrorAppStorageGrantInvalid, Params: params, Message: fallback}
}

// storageGrantsRefused is the refusal of problems (at least one).
func storageGrantsRefused(problems []dto.ProductMessage) error {
	first := problems[0]
	return &storageGrantsInvalid{
		ProductError: messages.NewProductError(messages.ErrorAppStorageGrantInvalid, first.Message, first.Params),
		Problems:     problems,
	}
}

// storageGrantsUndeclared refuses storage mount grants to an app that does
// not declare platform.workspaces: none of them can be given.
func storageGrantsUndeclared(app string) error {
	return messages.NewProductError(messages.ErrorAppStorageGrantInvalid,
		"app "+app+" does not declare platform.workspaces, so its workspaces cannot be granted storage mounts",
		map[string]any{"app": app, "reason": grantCapability})
}

// SetStorageMountGrants replaces the storage paths app's workspaces may
// mount. Each must name a storage that exists and a clean relative path
// outside what the platform keeps (empty for the whole storage less that);
// the app must declare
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

// checkStorageGrants checks grants against the app and the storages: every
// row is checked, and a refusal lists each field at fault (a storage not
// chosen or that does not exist, a path prefix that is not a clean relative
// path or lies in a path the platform keeps: path_reserved). The empty
// prefix grants the storage less what the platform keeps. Rows naming the
// same storage path are kept once.
func checkStorageGrants(st Store, spec *appspec.Spec, grants []dto.AppStorageMountGrant) ([]approw.StorageMountGrant, error) {
	if len(grants) > 0 && !spec.Declares(appspec.CapPlatformWorkspaces) {
		return nil, storageGrantsUndeclared(spec.Name)
	}
	out := make([]approw.StorageMountGrant, 0, len(grants))
	var problems []dto.ProductMessage
	seen := map[string]bool{}
	for i, g := range grants {
		row, ok := i+1, true
		if g.StorageID == 0 {
			problems, ok = append(problems, storageGrantProblem(row, grantFieldStorage, grantRequired, g)), false
		} else if _, err := st.AppStorage(g.StorageID); errors.Is(err, approw.ErrNotFound) {
			problems, ok = append(problems, storageGrantProblem(row, grantFieldStorage, grantUnknownStorage, g)), false
		} else if err != nil {
			return nil, err
		}
		rel, reason := relPath(g.PathPrefix)
		if reason == "" && ok && rel != "" {
			dirs, err := sharedModelDirs(st, g.StorageID)
			if err != nil {
				return nil, err
			}
			if reservedPrefix(rel, dirs) {
				reason = mountReserved
			}
		}
		if reason != "" {
			problems, ok = append(problems, storageGrantProblem(row, grantFieldPrefix, reason, g)), false
		}
		key := strconv.FormatUint(uint64(g.StorageID), 10) + "\x00" + rel
		if !ok || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, approw.StorageMountGrant{StorageID: g.StorageID, PathPrefix: rel, ReadOnly: g.ReadOnly})
	}
	if len(problems) > 0 {
		return nil, storageGrantsRefused(problems)
	}
	return out, nil
}

// sharedModelDirs are the model directories every node sees on storage id
// (a shared storage's): a grant's prefix may not lie in one. A node's own
// model directories on a local storage are checked when a mount is asked
// for on that node.
func sharedModelDirs(st Store, id uint) ([]string, error) {
	wst, ok := st.(WorkspaceStore)
	if !ok {
		return nil, nil
	}
	return wst.AppStorageModelDirs(id, 0)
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

// ungrantedWorkspaces are app's workspaces (not being deleted) with a
// storage mount its grants, as they are now, no longer allow: what an
// administrator who narrowed them is told (dto.AppImportResult). Read once
// per change of the grants; nil when there are none or they cannot be read.
func (s *Service) ungrantedWorkspaces(app string) []dto.AppUngrantedWorkspace {
	wst, err := s.workspaceStore()
	if err != nil {
		return nil
	}
	grants, err := wst.AppStorageMountGrants(app)
	if err != nil {
		s.log.Warn("read storage mount grants", "app", app, "err", err)
		return nil
	}
	insts, err := s.store.ListAppInstances()
	if err != nil {
		s.log.Warn("read app instances", "app", app, "err", err)
		return nil
	}
	rules := newMountRules(wst, grants)
	var out []dto.AppUngrantedWorkspace
	for _, inst := range insts {
		if inst.App != app {
			continue
		}
		rows, err := wst.AppWorkspacesForInstance(inst.ID)
		if err != nil {
			s.log.Warn("read workspaces", "instance", inst.ID, "err", err)
			continue
		}
		for _, ws := range rows {
			if ws.Desired == proto.WorkspaceDesiredDeleted || !hasStorageMount(ws.Mounts) {
				continue
			}
			m, reason, err := rules.refused(ws.NodeID, ws.Mounts)
			if err != nil {
				s.log.Warn("check a workspace's storage mounts", "workspace", ws.ID, "err", err)
				continue
			}
			if reason != "" {
				out = append(out, dto.AppUngrantedWorkspace{ID: ws.ID, Name: ws.Name, InstanceID: inst.ID, InstanceName: inst.Name,
					Target: m.Target, Reason: reason})
			}
		}
	}
	return out
}
