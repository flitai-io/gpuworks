package extapi

const (
	PathHostModels      = "/host/v1/models"
	PathHostDeployment  = "/host/v1/deployments/"
	HostChatSuffix      = "/chat/completions"
	HeaderHostInstance  = "Gwx-Instance"
	HeaderInstanceEpoch = "X-Gpuworks-Instance-Epoch"
)

// HostModel describes an operator-authorized Chat Completions target.
// InstanceEpoch identifies its launch and can be used only with DeploymentID.
type HostModel struct {
	ID                string               `json:"id"`
	Label             string               `json:"label"`
	Model             string               `json:"model"`
	Source            string               `json:"source"`
	Revision          string               `json:"revision"`
	Quantization      string               `json:"quantization"`
	StorageDtype      string               `json:"storage_dtype"`
	ComputeDtype      string               `json:"compute_dtype"`
	DeploymentID      string               `json:"deployment_id"`
	InstanceEpoch     string               `json:"instance_epoch"`
	ContextWindow     int                  `json:"context_window"`
	MaxOutputTokens   int                  `json:"max_output_tokens"`
	Placements        []HostModelPlacement `json:"placements,omitempty"`
	Ready             bool                 `json:"ready"`
	UnavailableReason string               `json:"unavailable_reason,omitempty"`
}

type HostModels struct {
	Models []HostModel `json:"models"`
}

// HostModelBinding is the exact replica selected by a plugin.
type HostModelBinding struct {
	Instance     string
	DeploymentID uint
	Epoch        string
}

// HostModelPlacement names the serving node and card of a model replica.
type HostModelPlacement struct {
	NodeID   string `json:"node_id"`
	NodeName string `json:"node_name"`
	GPUID    string `json:"gpu_id"`
	GPUName  string `json:"gpu_name"`
	Rank     int    `json:"rank"`
}
