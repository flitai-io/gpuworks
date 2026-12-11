// Package appspec reads the app format: a directory holding a standard
// compose file whose x-gpuworks extensions tell the platform what the app
// needs. Without the platform, `docker compose up` runs the app's resident
// service and `docker compose run --rm <job>` runs one of its jobs; on the
// platform, the same file is parsed here, every key outside the accepted
// subset is refused with a reason, and Resolve substitutes the platform's
// values and a job's parameters into what a node runs.
//
// The package is a leaf: YAML in, a Spec or a list of problems out, no I/O
// beyond LoadDir reading the one file. The format is described in
// docs/reference/app-format.md.
package appspec

// SchemaVersion is the format this package reads (x-gpuworks.schema). A file
// of another version is refused, not guessed at.
const SchemaVersion = 2

// Compose file names LoadDir looks for, in docker compose's order.
const (
	ComposeFile    = "compose.yaml"
	ComposeFileAlt = "compose.yml"
)

// SandboxDocker asks for the restricted Docker API endpoint.
const SandboxDocker = "docker"

// Data preferences (x-gpuworks.data.prefer).
const (
	DataPreferShared = "shared"
	DataPreferLocal  = "local"
)

// NetworkHost is the only network a job may ask for.
const NetworkHost = "host"

// Text is a string in the languages the console speaks.
type Text struct {
	EN string
	ZH string
}

// Spec is one parsed, valid app.
type Spec struct {
	Name        string
	Schema      int
	Title       Text
	Description Text
	// Version is the app's semantic version (x-gpuworks.version), "" when
	// the file names none.
	Version string
	// Requires is what the app needs of the platform (x-gpuworks.requires).
	Requires Requires
	// ImageSources are further references to the same images (ADR 0038).
	ImageSources []string
	// Data is where the app keeps its data; nil when it binds no data
	// directory.
	Data *Data
	// Services in declaration order.
	Services []Service
}

// Resident is the app's long-running service; nil for an app made of jobs
// only.
func (s *Spec) Resident() *Service {
	for i := range s.Services {
		if s.Services[i].Job == nil {
			return &s.Services[i]
		}
	}
	return nil
}

// Jobs are the app's run-to-completion services, in declaration order.
func (s *Spec) Jobs() []*Service {
	var out []*Service
	for i := range s.Services {
		if s.Services[i].Job != nil {
			out = append(out, &s.Services[i])
		}
	}
	return out
}

// Service returns the service named name.
func (s *Spec) Service(name string) (*Service, bool) {
	for i := range s.Services {
		if s.Services[i].Name == name {
			return &s.Services[i], true
		}
	}
	return nil, false
}

// Data declares that the app keeps data on a storage: a directory shared by
// every instance of the app (GPUWORKS_APP_DATA) and one per instance
// (GPUWORKS_INSTANCE_DATA), bound into containers by the services' volumes.
type Data struct {
	Prefer     string
	AllowLocal bool
	// Downgrade is DowngradeAllowed (the default) or DowngradeRefused: a
	// version that refuses it cannot be replaced by a lower version unless
	// an administrator forces it, since its data may not read backwards.
	Downgrade string
	// SharedAcrossVersions says instances of different versions of the app
	// may share the app's data directory (GPUWORKS_APP_DATA), so one
	// instance can be moved to another version alone.
	SharedAcrossVersions bool
}

// RefusesDowngrade reports whether the app's data refuses a lower version.
func (s *Spec) RefusesDowngrade() bool {
	return s.Data != nil && s.Data.Downgrade == DowngradeRefused
}

// VersionsShareData reports whether instances of different versions of
// this app may run side by side: it keeps no data, or declares that the
// data is shared across versions.
func (s *Spec) VersionsShareData() bool {
	return s.Data == nil || s.Data.SharedAcrossVersions
}

// Service is one compose service of the app.
type Service struct {
	Name  string
	Image string
	// Entrypoint and Command are templates over the variables, as written
	// (list form) or split the way compose splits a string.
	Entrypoint  []string
	Command     []string
	Environment []EnvVar
	Volumes     []Volume
	// ShmBytes is the size of the container's /dev/shm (shm_size); 0 leaves
	// the runtime's default.
	ShmBytes int64
	// Web is set when the service serves a web interface (resident only).
	Web     *Web
	Gateway bool
	// APIs are the HTTP APIs the service offers to other apps through the
	// platform (x-gpuworks.api; resident only, needs Web), in declaration
	// order. Only requests below one of their paths are forwarded.
	APIs []API
	// Calls says the service calls other apps' APIs through the platform
	// (x-gpuworks.calls): it is given ${GPUWORKS_APPS_URL} and
	// ${GPUWORKS_APPS_TOKEN} (a job's run, scoped to the run).
	Calls bool
	// Sandbox is SandboxDocker or empty (resident only).
	Sandbox string
	// Platform are the platform APIs the service uses
	// (x-gpuworks.platform): PlatformJobs, PlatformModels and
	// PlatformWorkspaces. It is given
	// ${GPUWORKS_PLATFORM_URL} and ${GPUWORKS_PLATFORM_TOKEN}; a job's run
	// gets them scoped to the run.
	Platform []string
	// Privileged: the service runs as a privileged container (privileged:
	// true), which the administrator must grant (CapPrivileged).
	Privileged bool
	// Job is set exactly when the service is a job: it has compose profiles
	// and x-gpuworks.job.
	Job *Job
	// IgnoredOnPlatform are the YAML paths of keys the format accepts so that
	// plain compose runs the app, but the platform does not use (ports,
	// build, device reservations).
	IgnoredOnPlatform []string
}

// EnvVar is one environment variable; Value is a template.
type EnvVar struct {
	Name  string
	Value string
}

// Volume binds a platform data directory into the container. Base is
// VarAppData or VarInstanceData, Sub the clean path below it ("" for the
// directory itself), Default the source compose uses without the platform.
// Label says what the directory is for (x-gpuworks.volume_labels); nil when
// the file says nothing.
type Volume struct {
	Base     string
	Sub      string
	Default  string
	Target   string
	ReadOnly bool
	Label    *Text
}

// Web declares that the service serves a web interface.
type Web struct {
	// HealthPath is probed with HTTP GET; empty means a TCP accept is healthy.
	HealthPath string
	// Views are the interfaces the app serves, the first the default; empty
	// for an app with a single one.
	Views []WebView
	// BasePath says the interface works below a sub-path of the entry; it
	// may read that path from ${GPUWORKS_BASE_PATH:-/}.
	BasePath bool
	// Pages are the pages the console (and other apps, through it) can open
	// with parameters, in declaration order.
	Pages []Page
}

// WebView is one interface of a web app: a same-origin absolute Path, named
// by Key (stable, remembered by the console) and Label.
type WebView struct {
	Key   string
	Path  string
	Label Text
}

// Job describes a run-to-completion service: what the platform must give it
// and the parameters a run takes.
type Job struct {
	Title       Text
	Description Text
	GPUs        GPURequest
	// Network is "" or NetworkHost.
	Network string
	// Nodes is how many nodes a run may span; {1, 1} when the job does not
	// say. A job that may span several nodes needs the host network and is
	// given the rank variables.
	Nodes  NodeRange
	Params []Param
	// ResultPage is the key of the page of the resident service's
	// web.pages that shows one run of the job ("": none). The page takes
	// exactly one required string parameter, which the platform fills with
	// the run's ID (GPUWORKS_JOB_RUN_ID inside the job).
	ResultPage string
	// CancelGraceSeconds is how long a canceled run has between SIGTERM and
	// SIGKILL (DefaultCancelGrace when the job does not say).
	CancelGraceSeconds int
	// RDMA asks for the node's RDMA devices without full privilege: the
	// verbs devices, an unlimited locked-memory limit and IPC_LOCK, as a
	// rank of a multi-node run gets on a host RDMA network.
	RDMA bool
}

// Bounds of x-gpuworks.job.cancel_grace_seconds.
const (
	DefaultCancelGrace = 30
	MaxCancelGrace     = 3600
)

// ModelParams are the job's parameters of type model, in declaration order.
func (j *Job) ModelParams() []Param {
	var out []Param
	for _, p := range j.Params {
		if p.Type == ParamModel {
			out = append(out, p)
		}
	}
	return out
}

// GPURequest is how many GPUs a job needs. Min 0 is a CPU-only job. GPUs
// are always held exclusively: shared GPUs are not supported. Vendors, when
// set, are the accelerator vendors (accelerator.KnownVendors) whose cards
// the job runs on; MinMemoryGiB, when above 0, is the least memory each card
// it is given must have.
type GPURequest struct {
	Min          int
	Exclusive    bool
	Vendors      []string
	MinMemoryGiB int
}

// AcceptsVendor reports whether the job runs on cards of vendor: every
// vendor when it names none.
func (g GPURequest) AcceptsVendor(vendor string) bool {
	if len(g.Vendors) == 0 {
		return true
	}
	for _, v := range g.Vendors {
		if v == vendor {
			return true
		}
	}
	return false
}

// MinMemoryBytes is MinMemoryGiB in bytes (0: no minimum).
func (g GPURequest) MinMemoryBytes() int64 { return int64(g.MinMemoryGiB) << 30 }

// Platform APIs a service may use (x-gpuworks.platform): PlatformJobs lets
// it start and manage its own instance's job runs, PlatformModels register
// directories of its data as platform models.
const (
	PlatformJobs   = "jobs"
	PlatformModels = "models"
	// PlatformWorkspaces lets it create and manage its own instance's
	// workspaces (long-lived containers, ADR 0153).
	PlatformWorkspaces = "workspaces"
	// PlatformDeployments lets it deploy platform models and manage the
	// deployments it created; PlatformBenchmarks run performance benchmarks
	// against deployments; PlatformRead read the directory of the
	// platform's models and deployments (ADR 0154).
	PlatformDeployments = "deployments"
	PlatformBenchmarks  = "benchmarks"
	PlatformRead        = "read"
)

// PlatformMembers lists the platform APIs in their order.
var PlatformMembers = []string{PlatformJobs, PlatformModels, PlatformWorkspaces, PlatformDeployments, PlatformBenchmarks, PlatformRead}

// platformInferenceCapabilities is the capability each platform member of
// the built-in inference side needs.
var platformInferenceCapabilities = map[string]string{
	PlatformDeployments: CapPlatformDeployments,
	PlatformBenchmarks:  CapPlatformBenchmarks,
	PlatformRead:        CapPlatformRead,
}

// PlatformCapability is the capability platform member member needs; empty
// for a name that is not a member.
func PlatformCapability(member string) string {
	switch member {
	case PlatformJobs:
		return CapPlatformJobs
	case PlatformModels:
		return CapPlatformModels
	case PlatformWorkspaces:
		return CapPlatformWorkspaces
	}
	return platformInferenceCapabilities[member]
}

// PlatformWorkspaces reports whether the service uses the platform's
// workspace API.
func (svc *Service) PlatformWorkspaces() bool { return svc.UsesPlatform(PlatformWorkspaces) }

// PlatformJobs reports whether the service uses the platform's job API.
func (svc *Service) PlatformJobs() bool { return svc.UsesPlatform(PlatformJobs) }

// PlatformModels reports whether the service uses the platform's model API.
func (svc *Service) PlatformModels() bool { return svc.UsesPlatform(PlatformModels) }

// UsesPlatform reports whether the service lists platform API member.
func (svc *Service) UsesPlatform(member string) bool {
	for _, p := range svc.Platform {
		if p == member {
			return true
		}
	}
	return false
}

// Endpoint reports whether the service needs the node-local endpoint: the
// gateway, calls and the platform API are reached through it.
func (svc *Service) Endpoint() bool { return svc.Gateway || svc.Calls || len(svc.Platform) > 0 }

// JobHostNetwork reports whether the service is a job whose runs the
// platform runs on the node's network: one that asks for it (network: host)
// and one that needs the node-local endpoint, which listens on the node's
// loopback (http://127.0.0.1:<port>), out of a bridged container's reach.
func (svc *Service) JobHostNetwork() bool {
	return svc.Job != nil && (svc.Job.Network == NetworkHost || svc.Endpoint())
}

// ParamType is the type of a job parameter's value.
type ParamType string

// Parameter types.
const (
	ParamString ParamType = "string"
	ParamInt    ParamType = "int"
	ParamNumber ParamType = "number"
	ParamBool   ParamType = "bool"
	ParamEnum   ParamType = "enum"
	// ParamModel takes a platform model's ID (jobs only): the run mounts
	// the model's directory read-only at ModelMountPath and is given the
	// parameter's derived variables (ModelPathVariable, ModelNameVariable).
	ParamModel ParamType = "model"
)

// ModelMountRoot is where a job's model parameters are mounted: one
// directory per parameter, named after it.
const ModelMountRoot = "/gpuworks/models"

// ModelMountPath is where the model of parameter name is mounted.
func ModelMountPath(name string) string { return ModelMountRoot + "/" + name }

// ModelPathVariable is the variable of a model parameter name that holds
// the path its model is mounted at.
func ModelPathVariable(name string) string { return name + "_PATH" }

// ModelNameVariable is the variable of a model parameter name that holds
// its model's name.
func ModelNameVariable(name string) string { return name + "_NAME" }

// Param is one parameter of a job, passed to it through the variable of
// the same name.
type Param struct {
	Name        string
	Type        ParamType
	Default     *string
	Required    bool
	Title       Text
	Description Text
	Min, Max    *float64
	Options     []string
}

// Param returns the job's parameter named name.
func (j *Job) Param(name string) (*Param, bool) {
	for i := range j.Params {
		if j.Params[i].Name == name {
			return &j.Params[i], true
		}
	}
	return nil, false
}

// Defaults are the declared defaults of the job's parameters, by name;
// parameters without a default are absent.
func (j *Job) Defaults() map[string]string {
	out := map[string]string{}
	for _, p := range j.Params {
		if p.Default != nil {
			out[p.Name] = *p.Default
		}
	}
	return out
}
