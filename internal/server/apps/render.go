package apps

import (
	"errors"
	"path"
	"strconv"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// DefaultSandboxLimits bound every sandbox container of an app: the agent's
// own defaults, sent explicitly so the desired state says what applies. The
// app format has no field for them; one value serves every app.
var DefaultSandboxLimits = proto.SandboxLimits{
	MemoryBytes:   4 << 30,
	NanoCPUs:      2_000_000_000,
	PidsLimit:     1024,
	MaxContainers: 8,
}

// GatewayURL is where an app reaches the platform's /v1 gateway from inside
// its container: the agent's endpoint on the node's loopback (the container
// shares the node's network).
func GatewayURL(port int) string {
	return "http://" + appspec.PlatformWebHost + ":" + strconv.Itoa(port) + "/v1"
}

// PlatformURL is where an app reaches the platform API for its own
// instance from inside its container (${GPUWORKS_PLATFORM_URL}): the same
// node-local endpoint, below PlatformPathPrefix.
func PlatformURL(port int) string {
	return "http://" + appspec.PlatformWebHost + ":" + strconv.Itoa(port) + PlatformPathPrefix
}

// AppsURL is where an app calls other apps from inside its container
// (${GPUWORKS_APPS_URL}): the same node-local endpoint as the gateway, below
// AppsPathPrefix.
func AppsURL(port int) string {
	return "http://" + appspec.PlatformWebHost + ":" + strconv.Itoa(port) + AppsPathPrefix
}

// BasePath is ${GPUWORKS_BASE_PATH}: in entry mode path the instance's own
// prefix under the console's origin, without the trailing slash
// (/app/<name>); the root / otherwise.
func BasePath(mode, instanceName string) string {
	if mode == EntryPath {
		return "/app/" + instanceName
	}
	return "/"
}

// EntryPathOf is where the console opens an instance in entry mode path
// (/app/<name>/), empty in any other mode.
func EntryPathOf(mode, instanceName string) string {
	if mode == EntryPath {
		return BasePath(mode, instanceName) + "/"
	}
	return ""
}

// AppDataRel is the app's shared data directory (${GPUWORKS_APP_DATA}),
// relative to a storage root.
func AppDataRel(app string) string { return proto.AppDataRel(app) }

// InstanceDataRel is one instance's data directory
// (${GPUWORKS_INSTANCE_DATA}), relative to a storage root.
func InstanceDataRel(app, id string) string { return path.Join(AppDataRel(app), id) }

// errNoResident: the app has no resident service to run.
var errNoResident = errors.New("the app has no resident service")

// renderSecrets are what render hands an instance beside its file: the
// gateway key (used only when the service asks for gateway access), the
// secret it verifies the entry's identity header with
// (${GPUWORKS_IDENTITY_SECRET}), and the tokens it calls other apps
// (${GPUWORKS_APPS_TOKEN}) and the platform API (${GPUWORKS_PLATFORM_TOKEN})
// with, each used only when the service asks for it; and the console's
// address as the instance's node knows it (${GPUWORKS_CONSOLE_URL}).
type renderSecrets struct {
	key, identity, callToken, platformToken string
	consoleURL                              string
}

// render is what inst's node runs for it: its app's resident service with
// the platform's values substituted (appspec Resolve), the gateway's
// address and key, the storage directories as mounts. Sandbox is what the
// app asks for; the sender clears it for a node that cannot give one. An
// app that declares a risky capability it was not granted is refused
// (APP_GRANT_MISSING): nothing it asks for is handed out ungranted.
func render(app approw.App, spec *appspec.Spec, inst approw.Instance, sec renderSecrets) (proto.AppDesiredState, error) {
	res := spec.Resident()
	if res == nil {
		return proto.AppDesiredState{}, errNoResident
	}
	if err := requireGrants(app, spec); err != nil {
		return proto.AppDesiredState{}, err
	}
	key := sec.key
	mode := EntryMode(app, spec)
	values := appspec.Values{BasePath: BasePath(mode, inst.Name), ConsoleURL: sec.consoleURL}
	if res.Web != nil {
		values.WebPort, values.IdentitySecret = inst.WebPort, sec.identity
	}
	if res.Gateway {
		values.GatewayPort, values.GatewayURL, values.GatewayKey = inst.GatewayPort, GatewayURL(inst.GatewayPort), key
	}
	if res.Calls && inst.GatewayPort > 0 {
		// An instance created before its app asked for calls has no
		// endpoint port: the variables stay empty, so the file does not
		// resolve (APP_SPEC_UNRESOLVED) until the instance is created again.
		values.AppsURL, values.AppsToken = AppsURL(inst.GatewayPort), sec.callToken
	}
	if res.PlatformJobs() && inst.GatewayPort > 0 {
		values.PlatformURL, values.PlatformToken = PlatformURL(inst.GatewayPort), sec.platformToken
	}
	if spec.Data != nil {
		values.AppData, values.InstanceData = AppDataRel(app.Name), InstanceDataRel(app.Name, inst.ID)
	}
	resolved, problems := spec.Resolve(res.Name, values, nil)
	if len(problems) > 0 {
		return proto.AppDesiredState{}, unresolved(problems)
	}
	out := proto.AppDesiredState{
		ID: inst.ID, App: app.Name, Running: inst.Desired == approw.DesiredRunning, Generation: inst.Generation,
		Image: resolved.Image, Entrypoint: resolved.Entrypoint, Command: resolved.Command, ShmBytes: resolved.ShmBytes,
		Privileged: res.Privileged,
	}
	env := map[string]string{}
	for _, e := range resolved.Environment {
		env[e.Name] = e.Value
	}
	if res.Gateway {
		env["OPENAI_BASE_URL"], env["OPENAI_API_KEY"] = values.GatewayURL, key
	}
	if res.Gateway || res.Calls || res.PlatformJobs() {
		// One node-local endpoint serves them all; each request is admitted
		// by what it presents (the gateway key on /v1, the apps token on
		// /apps, the platform token on /platform).
		out.GatewayPort = inst.GatewayPort
	}
	if len(env) > 0 {
		out.Env = env
	}
	if res.Web != nil {
		out.WebPort, out.HealthPath = inst.WebPort, res.Web.HealthPath
	}
	for _, b := range resolved.Binds {
		out.Mounts = append(out.Mounts, proto.AppMount{StorageID: inst.StorageID, Rel: b.Source, Target: b.Target, ReadOnly: b.ReadOnly})
	}
	if res.Sandbox == appspec.SandboxDocker {
		limits := DefaultSandboxLimits
		out.Sandbox, out.SandboxLimits = true, &limits
	}
	return out, nil
}

// fitCaps clears what the node's agent cannot give: the sandbox on a node
// without proto.CapAppsSandbox.
func fitCaps(spec *proto.AppDesiredState, caps []string) {
	for _, c := range caps {
		if c == proto.CapAppsSandbox {
			return
		}
	}
	spec.Sandbox, spec.SandboxLimits = false, nil
}

func hasCap(caps []string, want string) bool {
	for _, c := range caps {
		if c == want {
			return true
		}
	}
	return false
}
