package dto

import (
	"encoding/json"
	"time"
)

// The platform API's members for the built-in inference side (docs/
// reference/app-platform-api.md "Deployments", "Benchmarks", "Directory";
// ADR 0154): an app instance deploys platform models and manages the
// deployments it created (deployments), benchmarks deployments
// (benchmarks), and reads the directory of the platform's models and
// deployments (read). The requests are the console's; the answers are
// compact objects an app can keep stable.

// AppPlatformCaller is who a platform API request is from: the instance
// (its ID and name) and the account it acts for (0 for none). It travels
// between the platform API and the handlers it reaches; it is never on the
// wire.
type AppPlatformCaller struct {
	InstanceID string `json:"-"`
	Name       string `json:"-"`
	UserID     uint   `json:"-"`
}

// AppPlatformUser is the account an app acted for (X-GPUWorks-On-Behalf-Of).
type AppPlatformUser struct {
	ID       uint   `json:"id"`
	Username string `json:"username"`
}

// AppPlatformDeployment is a deployment an instance created: its state as
// the console shows it (State, one of the deployment list's states), Ready
// when it is running with at least one replica ready, and GatewayModel, the
// model name to call it by through the gateway (its served name).
// ConsolePath is its page in the console.
type AppPlatformDeployment struct {
	ID            uint             `json:"id"`
	Name          string           `json:"name"`
	ServedName    string           `json:"served_name"`
	GatewayModel  string           `json:"gateway_model"`
	ModelID       uint             `json:"model_id"`
	ModelName     string           `json:"model_name"`
	State         string           `json:"state"`
	DesiredState  string           `json:"desired_state"`
	Ready         bool             `json:"ready"`
	Replicas      int              `json:"replicas"`
	ReadyReplicas int              `json:"ready_replicas"`
	ConsolePath   string           `json:"console_path"`
	CreatedVia    string           `json:"created_via"`
	CreatedBy     *AppPlatformUser `json:"created_by"`
	CreatedAt     time.Time        `json:"created_at"`
}

// AppPlatformBenchmarkRequest starts a benchmark of a deployment: the
// console's create-benchmark body for a managed target (target_kind
// "instance"), without what only an administrator's session may choose
// (an external URL and key, a request priority class).
type AppPlatformBenchmarkRequest struct {
	Name            string          `json:"name"`
	DeploymentID    uint            `json:"deployment_id"`
	InstanceUUID    string          `json:"instance_uuid,omitempty"`
	LoadOrigin      string          `json:"load_origin,omitempty"`
	Dataset         json.RawMessage `json:"dataset,omitempty"`
	Mode            string          `json:"mode,omitempty"`
	Search          json.RawMessage `json:"search,omitempty"`
	KeepDetail      bool            `json:"keep_detail,omitempty"`
	DetailCapMB     int             `json:"detail_cap_mb,omitempty"`
	TokenizerRef    string          `json:"tokenizer_ref,omitempty"`
	TokenizerSource string          `json:"tokenizer_source,omitempty"`
	AllowConflict   bool            `json:"allow_conflict,omitempty"`
}

// AppPlatformBenchmark is a benchmark run an instance started: its state
// (done, failed and canceled are final), the failure of a failed run, and
// BestPoint, the measured point the run's verdict picks (nil until one
// is measured). Points counts the measured points; ConsolePath is the
// run's page with every point and the report.
type AppPlatformBenchmark struct {
	ID           uint                       `json:"id"`
	Name         string                     `json:"name"`
	DeploymentID uint                       `json:"deployment_id"`
	State        string                     `json:"state"`
	Failure      *ProductMessage            `json:"failure"`
	Error        string                     `json:"error"`
	Mode         string                     `json:"mode"`
	Points       int                        `json:"points"`
	BestPoint    *AppPlatformBenchmarkPoint `json:"best_point"`
	ConsolePath  string                     `json:"console_path"`
	CreatedVia   string                     `json:"created_via"`
	CreatedBy    *AppPlatformUser           `json:"created_by"`
	CreatedAt    time.Time                  `json:"created_at"`
	StartedAt    *time.Time                 `json:"started_at"`
	EndedAt      *time.Time                 `json:"ended_at"`
}

// AppPlatformBenchmarkPoint is one measured point: its load (concurrency,
// or an open-loop request rate), requests that succeeded and failed,
// throughputs (requests/s, output and total tokens/s) and latencies in
// milliseconds (time to first token, time per output token, end to end).
type AppPlatformBenchmarkPoint struct {
	Seq         int     `json:"seq"`
	Concurrency int     `json:"concurrency"`
	RequestRate float64 `json:"request_rate"`
	Success     int     `json:"success"`
	Errors      int     `json:"errors"`
	RequestTput float64 `json:"request_tput"`
	OutputTput  float64 `json:"output_tput"`
	TotalTput   float64 `json:"total_tput"`
	P50TTFT     float64 `json:"p50_ttft"`
	P99TTFT     float64 `json:"p99_ttft"`
	P50TPOT     float64 `json:"p50_tpot"`
	P99TPOT     float64 `json:"p99_tpot"`
	P50Latency  float64 `json:"p50_latency"`
	P99Latency  float64 `json:"p99_latency"`
}

// AppPlatformDirectoryModel is a platform model as an app references it:
// Nodes are the nodes holding its files ready to deploy.
type AppPlatformDirectoryModel struct {
	ID       uint                  `json:"id"`
	Name     string                `json:"name"`
	SourceID string                `json:"source_id"`
	Nodes    []AppPlatformNodeName `json:"nodes"`
}

// AppPlatformNodeName names a node.
type AppPlatformNodeName struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

// AppPlatformDirectoryDeployment is a deployment as an app references it.
type AppPlatformDirectoryDeployment struct {
	ID         uint   `json:"id"`
	Name       string `json:"name"`
	ServedName string `json:"served_name"`
	ModelID    uint   `json:"model_id"`
	State      string `json:"state"`
	Ready      bool   `json:"ready"`
}

// AppPlatformDirectory is one bounded listing of the directory: Items are
// at most the limit asked for, Total counts every match and Truncated says
// some were left out.
type AppPlatformDirectory[T any] struct {
	Items     []T  `json:"items"`
	Total     int  `json:"total"`
	Truncated bool `json:"truncated"`
}
