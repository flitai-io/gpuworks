package appspec

// Permissions (docs/reference/app-format.md "Permissions"): what an app file
// asks of the platform, read from the file as a closed list of capabilities.
// A risky capability is granted by an administrator, item by item, when the
// app is imported; an informational one is listed so the administrator sees
// what the app does, and needs no approval. Lint, the import preview and the
// import itself all read the list from Capabilities, never from the file
// directly, so the three cannot disagree.

// Capability names.
const (
	// CapConsoleOrigin: the resident service declares web.base_path: true.
	// Granted, its pages are served below the console's own origin (entry
	// mode path); not granted, the app gets an entry port of its own.
	CapConsoleOrigin = "console_origin"
	// CapGateway: a service reaches the deployed models through the
	// platform's gateway (x-gpuworks.gateway).
	CapGateway = "gateway"
	// CapCalls: the resident service calls other apps' APIs
	// (x-gpuworks.calls).
	CapCalls = "calls"
	// CapSandbox: the resident service starts containers through the
	// restricted Docker API (x-gpuworks.sandbox).
	CapSandbox = "sandbox"
	// CapPlatformJobs: the resident service starts and manages its own job
	// runs through the platform API (x-gpuworks.platform: [jobs]).
	CapPlatformJobs = "platform.jobs"
	// CapPrivileged: a service runs as a privileged container
	// (privileged: true).
	CapPrivileged = "privileged"
	// CapPlatformModels: a service registers directories of its data as
	// platform models through the platform API (x-gpuworks.platform:
	// [models]).
	CapPlatformModels = "platform.models"
	// CapRDMA: a job's container gets the node's RDMA devices, an unlimited
	// locked-memory limit and IPC_LOCK (x-gpuworks.job.rdma: true).
	CapRDMA = "rdma"
	// CapPlatformWorkspaces: a service creates and manages long-lived
	// workspace containers of its own instance through the platform API
	// (x-gpuworks.platform: [workspaces]).
	CapPlatformWorkspaces = "platform.workspaces"
	// CapPlatformDeployments: a service creates inference deployments of
	// platform models and stops, starts and deletes the ones it created,
	// through the platform API (x-gpuworks.platform: [deployments]).
	CapPlatformDeployments = "platform.deployments"
	// CapPlatformBenchmarks: a service starts performance benchmarks
	// against deployments and reads and cancels the ones it started
	// (x-gpuworks.platform: [benchmarks]).
	CapPlatformBenchmarks = "platform.benchmarks"
	// CapPlatformRead: a service reads the directory of the platform's
	// models and deployments (ids, names, states), every one an
	// administrator sees (x-gpuworks.platform: [read]).
	CapPlatformRead = "platform.read"

	// CapData: the app keeps data on a storage (x-gpuworks.data).
	CapData = "data"
	// CapGPUs: the app has jobs, whose runs hold cards exclusively.
	CapGPUs = "gpus"
	// CapMultiNode: a job may span several nodes (x-gpuworks.job.nodes).
	CapMultiNode = "multi_node"
	// CapHostNetwork: a job runs on the node's network: it asks for it
	// (x-gpuworks.job.network: host) or declares gateway, calls or platform,
	// whose node-local endpoint only the node's network reaches.
	CapHostNetwork = "host_network"
	// CapAPI: the resident service offers APIs to other apps
	// (x-gpuworks.api).
	CapAPI = "api"
	// CapPages: the resident service declares pages others open with
	// parameters (x-gpuworks.web.pages).
	CapPages = "pages"
)

// capabilityOrder is every capability in the order they are listed: the
// risky ones first.
var capabilityOrder = []struct {
	name  string
	risky bool
}{
	{CapConsoleOrigin, true}, {CapGateway, true}, {CapCalls, true}, {CapSandbox, true},
	{CapPlatformJobs, true}, {CapPrivileged, true}, {CapPlatformModels, true}, {CapRDMA, true}, {CapPlatformWorkspaces, true},
	{CapPlatformDeployments, true}, {CapPlatformBenchmarks, true}, {CapPlatformRead, true},
	{CapData, false}, {CapGPUs, false}, {CapMultiNode, false}, {CapHostNetwork, false},
	{CapAPI, false}, {CapPages, false},
}

// Capability is one thing an app file asks of the platform. Risky ones need
// an administrator's grant.
type Capability struct {
	Name  string
	Risky bool
}

// CapabilityNames lists every capability, risky ones first.
func CapabilityNames() []string {
	out := make([]string, 0, len(capabilityOrder))
	for _, c := range capabilityOrder {
		out = append(out, c.name)
	}
	return out
}

// KnownCapability reports whether name is a capability.
func KnownCapability(name string) bool {
	for _, c := range capabilityOrder {
		if c.name == name {
			return true
		}
	}
	return false
}

// RiskyCapability reports whether name is a capability that needs an
// administrator's grant.
func RiskyCapability(name string) bool {
	for _, c := range capabilityOrder {
		if c.name == name {
			return c.risky
		}
	}
	return false
}

// Capabilities are what the app declares, in the order of CapabilityNames.
func (s *Spec) Capabilities() []Capability {
	declared := s.declared()
	out := make([]Capability, 0, len(declared))
	for _, c := range capabilityOrder {
		if declared[c.name] {
			out = append(out, Capability{Name: c.name, Risky: c.risky})
		}
	}
	return out
}

// Declares reports whether the app declares capability name.
func (s *Spec) Declares(name string) bool { return s.declared()[name] }

// RiskyCapabilities are the names of the risky capabilities the app
// declares.
func (s *Spec) RiskyCapabilities() []string {
	var out []string
	for _, c := range s.Capabilities() {
		if c.Risky {
			out = append(out, c.Name)
		}
	}
	return out
}

func (s *Spec) declared() map[string]bool {
	out := map[string]bool{}
	if s.Data != nil {
		out[CapData] = true
	}
	for i := range s.Services {
		svc := &s.Services[i]
		if svc.Gateway {
			out[CapGateway] = true
		}
		if svc.Privileged {
			out[CapPrivileged] = true
		}
		// A job's endpoint counts as the resident service's would.
		if svc.Calls {
			out[CapCalls] = true
		}
		if svc.PlatformJobs() {
			out[CapPlatformJobs] = true
		}
		if svc.PlatformModels() {
			out[CapPlatformModels] = true
		}
		if svc.PlatformWorkspaces() {
			out[CapPlatformWorkspaces] = true
		}
		for member, capability := range platformInferenceCapabilities {
			if svc.UsesPlatform(member) {
				out[capability] = true
			}
		}
		if job := svc.Job; job != nil {
			out[CapGPUs] = true
			if job.MultiNode() {
				out[CapMultiNode] = true
			}
			if svc.JobHostNetwork() {
				out[CapHostNetwork] = true
			}
			if job.RDMA {
				out[CapRDMA] = true
			}
			continue
		}
		if svc.Web != nil && svc.Web.BasePath {
			out[CapConsoleOrigin] = true
		}
		if svc.Web != nil && len(svc.Web.Pages) > 0 {
			out[CapPages] = true
		}
		if svc.Sandbox == SandboxDocker {
			out[CapSandbox] = true
		}
		if len(svc.APIs) > 0 {
			out[CapAPI] = true
		}
	}
	return out
}
