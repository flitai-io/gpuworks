package store

// ModelSnapshot is an opaque immutable selection receipt; model_snapshot is
// serialized only as this type and never queried by JSON fields.
type Placement struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	GPUID    string `json:"gpu_id"`
	GPUName  string `json:"gpu_name"`
	Rank     int    `json:"rank"`
}
type ModelSnapshot struct {
	ID                string      `json:"id"`
	Label             string      `json:"label"`
	Model             string      `json:"model"`
	Source            string      `json:"source"`
	Revision          string      `json:"revision"`
	Quantization      string      `json:"quantization"`
	StorageDtype      string      `json:"storage_dtype"`
	ComputeDtype      string      `json:"compute_dtype"`
	DeploymentID      string      `json:"deployment_id"`
	InstanceEpoch     string      `json:"instance_epoch"`
	ContextWindow     int         `json:"context_window"`
	MaxOutputTokens   int         `json:"max_output_tokens"`
	Placements        []Placement `json:"placements"`
	Ready             bool        `json:"ready"`
	UnavailableReason string      `json:"unavailable_reason"`
}
