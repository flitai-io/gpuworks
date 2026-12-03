package deployment

import (
	"encoding/json"
	"fmt"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// ValidateRequestedMountFields rejects misspelled mount fields before a
// launch can ignore them. An unchanged edit draft can carry an old row back.
func ValidateRequestedMountFields(overrides map[string]any, previous *store.Deployment, prefix string) error {
	field, use := misplacedMountField(overrides)
	if field == "" || (previous != nil && SameJSON(overrides, previous.ContainerOverrides)) {
		return nil
	}
	field, use = prefix+field, prefix+use
	return productError(messages.ErrorRequestFieldMisplaced,
		fmt.Sprintf("%s is not a supported mount field. Use %s and specify an absolute host path for node-mounted storage", field, use),
		map[string]any{"field": field, "use": use})
}

func misplacedMountField(overrides map[string]any) (field, use string) {
	const mounts = "container_overrides.extra_mounts"
	if _, stated := overrides["mounts"]; stated {
		return "container_overrides.mounts", mounts
	}
	raw := overrides["extra_mounts"]
	if raw == nil {
		return "", ""
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return "", ""
	}
	var rows []struct {
		Storage json.RawMessage `json:"storage"`
	}
	if err := json.Unmarshal(encoded, &rows); err != nil {
		return "", ""
	}
	for i, row := range rows {
		if len(row.Storage) > 0 {
			path := fmt.Sprintf("%s[%d]", mounts, i)
			return path + ".storage", path + ".host_path"
		}
	}
	return "", ""
}
