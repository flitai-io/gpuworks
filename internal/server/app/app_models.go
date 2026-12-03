package app

import (
	"context"
	"encoding/json"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// appModelRegistrar is the apps service's apps.ModelRegistrar: the
// console's register-path flow (api.RegisterLocalModelDir) for a directory
// an app wrote.
type appModelRegistrar struct {
	st   *store.Store
	call func(context.Context, string, string, any) (json.RawMessage, error)
}

func (r appModelRegistrar) RegisterAppModel(ctx context.Context, m apps.ModelRegistration) (uint, error) {
	model, err := api.RegisterLocalModelDir(ctx, r.st, r.call, api.LocalModelDir{
		NodeUUID: m.NodeUUID, HostPath: m.HostPath, Within: m.Within, StorageID: m.StorageID, Shared: m.Shared,
		RelPath: m.RelPath, Name: m.Name, SourceID: m.SourceID, Description: m.Description,
	})
	var refused *api.LocalModelRefusedError
	switch {
	case errors.As(err, &refused):
		return 0, &apps.ModelRejectedError{Reason: "invalid", Detail: refused.Detail}
	case errors.Is(err, api.ErrLocalModelUnavailable):
		return 0, &apps.ModelRejectedError{Reason: "unavailable", Detail: err.Error()}
	case err != nil:
		return 0, err
	}
	return model.ID, nil
}
