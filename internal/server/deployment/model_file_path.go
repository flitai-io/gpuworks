package deployment

import (
	"errors"
	"fmt"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func ModelFilePathProductError(err error) error {
	var reserved *store.ModelDirectoryReservedError
	if errors.As(err, &reserved) {
		return productError(messages.ErrorModelDirectoryReserved, reserved.Error(), map[string]any{"path": reserved.Path})
	}
	var occupied *store.ModelFilePathOccupiedError
	if !errors.As(err, &occupied) {
		return err
	}
	return productError(messages.ErrorModelFilePathOccupied,
		fmt.Sprintf("Path %q in storage #%d overlaps path %q of model #%d in storage #%d. Open that model's details under Models and resolve the overlapping registrations before retrying.", occupied.Path, occupied.StorageID, occupied.ConflictingPath, occupied.ModelID, occupied.ConflictingStorageID),
		map[string]any{"storage_id": occupied.StorageID, "path": occupied.Path, "model_id": occupied.ModelID,
			"conflicting_storage_id": occupied.ConflictingStorageID, "conflicting_path": occupied.ConflictingPath})
}
