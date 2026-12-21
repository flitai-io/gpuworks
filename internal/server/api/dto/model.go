package dto

import (
	"time"

	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
)

// Model is the API view of a model.
type Model struct {
	AndroidHealthCheckable *bool  `json:"android_health_checkable,omitempty"`
	AndroidProfile         string `json:"android_profile,omitempty"`
	ID                     uint   `json:"id"`
	Source                 string `json:"source"`
	SourceID               string `json:"source_id"`
	// SourceIDEditable is set when PATCH /models/{id} may change SourceID: a
	// local or URL model, whose source id is a label chosen at registration.
	SourceIDEditable bool `json:"source_id_editable,omitempty"`
	// SourceURL is the HTTP directory a Source="url" model is served from. It
	// is absent for every other source, which has no directory of its own.
	SourceURL         string                   `json:"source_url,omitempty"`
	Revision          string                   `json:"revision"`
	ArtifactSubfolder string                   `json:"artifact_subfolder,omitempty"`
	Name              string                   `json:"name"`
	Arch              string                   `json:"arch"`
	QuantLabel        string                   `json:"quant_label"`
	WeightGiB         float64                  `json:"weight_gib"`
	Operations        []inferenceapi.Operation `json:"operations"`
	InputModalities   []string                 `json:"input_modalities"`
	README            string                   `json:"readme,omitempty"`
	LogoPath          string                   `json:"logo_path,omitempty"`
	OriginCreatedAt   *time.Time               `json:"origin_created_at,omitempty"`
	OriginUpdatedAt   *time.Time               `json:"origin_updated_at,omitempty"`
	ContextLength     int64                    `json:"context_length,omitempty"`
	Precision         string                   `json:"precision,omitempty"`
	CreatedAt         time.Time                `json:"created_at"`
	// Presence per node (model_files aggregation).
	Nodes []ModelNodePresence `json:"nodes,omitempty"`
	// Storages lists the model's copies in shared storages.
	Storages []ModelStoragePresence `json:"storages,omitempty"`
	// MetadataNotice is set on a registration's answer only, when the
	// management node read no metadata: the site said why
	// (MODEL_REPO_NOT_FOUND, MODEL_REVISION_NOT_FOUND,
	// MODEL_REPO_ACCESS_DENIED), it could not reach any address the rules
	// give it (MODEL_METADATA_UNREACHABLE), or the rules forbid it every
	// address (MODEL_METADATA_FORBIDDEN). The model is registered either way.
	MetadataNotice *ProductMessage `json:"metadata_notice,omitempty"`
}
