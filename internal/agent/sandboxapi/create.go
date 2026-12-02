package sandboxapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/proto"
)

// createRefusal is a create request the sandbox will not pass on.
type createRefusal struct{ msg string }

func (e *createRefusal) Error() string { return e.msg }

func refuse(format string, args ...any) error {
	return &createRefusal{msg: "gpuworks sandbox: " + fmt.Sprintf(format, args...)}
}

// reservedNamePrefixes belong to the platform's own containers.
var reservedNamePrefixes = []string{"gpuworks-", proto.AppContainerPrefix, proto.AppJobContainerPrefix}

// configKeys are the top-level container config fields passed through as the
// app sent them (Labels, HostConfig and NetworkingConfig are rewritten). Any
// other field is dropped when unset and refused when set, so a field a newer
// Docker adds is never let through unexamined.
var configKeys = map[string]bool{
	"Hostname": true, "Domainname": true, "User": true,
	"AttachStdin": true, "AttachStdout": true, "AttachStderr": true,
	"ExposedPorts": true, "Tty": true, "OpenStdin": true, "StdinOnce": true,
	"Env": true, "Cmd": true, "Healthcheck": true, "ArgsEscaped": true,
	"Image": true, "Volumes": true, "WorkingDir": true, "Entrypoint": true,
	"NetworkDisabled": true, "MacAddress": true, "OnBuild": true,
	"StopSignal": true, "StopTimeout": true, "Shell": true,
}

// hostConfigKeys are the HostConfig fields passed through unchanged. Fields
// with a rule of their own are handled in rewriteHostConfig; everything else
// is dropped when unset and refused when set. Dropping matters: an explicit
// empty MaskedPaths, for one, would unmask /proc paths.
var hostConfigKeys = map[string]bool{
	"MemoryReservation": true, "MemorySwappiness": true, "CpuShares": true,
	"CpusetCpus": true, "CpusetMems": true, "BlkioWeight": true,
	"Tmpfs": true, "ShmSize": true, "Init": true, "AutoRemove": true,
	"RestartPolicy": true, "ReadonlyRootfs": true, "Ulimits": true,
	"Dns": true, "DnsOptions": true, "DnsSearch": true, "ExtraHosts": true,
	"OomKillDisable": true, "CapDrop": true, "GroupAdd": true,
	"Isolation": true, "ConsoleSize": true, "ContainerIDFile": true,
}

// allowedNetworks are the networks a sandbox container may join: the default
// bridge (what sandboxes use) or none. Host, another container's namespace and
// any named network are refused.
var allowedNetworks = map[string]bool{"": true, "default": true, "bridge": true, "none": true}

// allowedLogDrivers keep a sandbox's logs on the node.
var allowedLogDrivers = map[string]bool{"": true, "json-file": true, "local": true, "none": true}

// gpuEnv are environment variables container runtimes read to hand devices
// to a container; a sandbox never gets an accelerator.
var gpuEnv = []string{"NVIDIA_VISIBLE_DEVICES", "NVIDIA_DRIVER_CAPABILITIES", "ASCEND_VISIBLE_DEVICES", "ASCEND_RT_VISIBLE_DEVICES"}

func (ep *endpoint) createContainer(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Query().Get("name"), "/")
	for _, p := range reservedNamePrefixes {
		if strings.HasPrefix(name, p) {
			ep.log.Warn("sandbox create refused", "reason", "reserved name", "name", name)
			writeError(w, http.StatusForbidden, "gpuworks sandbox: container names starting with %q are reserved", p)
			return
		}
	}
	body, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	if err := rewriteCreate(body, ep.id, ep.agent, ep.currentLimits()); err != nil {
		ep.log.Warn("sandbox create refused", "reason", err.Error())
		writeError(w, http.StatusForbidden, "%s", err.Error())
		return
	}
	ep.createMu.Lock()
	defer ep.createMu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), upstreamTimeout)
	defer cancel()
	live, err := ep.upstream.listSandbox(ctx, ep.id)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if max := ep.currentLimits().MaxContainers; len(live) >= max {
		ep.log.Warn("sandbox create refused", "reason", "container limit", "containers", len(live), "limit", max)
		writeError(w, http.StatusConflict, "gpuworks sandbox: the app already has %d sandbox containers (limit %d); remove one first", len(live), max)
		return
	}
	// The daemon finishes a create even when the caller hangs up (a client
	// timeout against a loaded dockerd), so the create runs on its own clock
	// and a container nobody is waiting for any more is removed at once:
	// otherwise it would hold a slot of the limit until the instance restarts.
	createCtx, cancelCreate := context.WithTimeout(context.WithoutCancel(r.Context()), createTimeout)
	defer cancelCreate()
	var created struct {
		ID string `json:"Id"`
	}
	status, out := ep.relayContext(createCtx, w, r, body)
	if status != http.StatusCreated {
		return
	}
	ep.invalidateStatus()
	if r.Context().Err() != nil && json.Unmarshal(out, &created) == nil && created.ID != "" {
		ep.log.Warn("sandbox create abandoned by the caller; removing the container", "container", created.ID)
		if err := ep.upstream.remove(createCtx, created.ID); err != nil {
			ep.log.Warn("remove abandoned sandbox container", "container", created.ID, "err", err)
		}
	}
}

// rewriteCreate checks a POST /containers/create body and rewrites it in
// place: resource limits capped, ports bound to loopback, the instance label
// and the agent's (agent, when set) set, and anything that reaches outside a
// plain container refused.
func rewriteCreate(body map[string]any, id, agent string, limits proto.SandboxLimits) error {
	for k, v := range body {
		switch {
		case k == "Labels" || k == "HostConfig" || k == "NetworkingConfig":
		case configKeys[k]:
		case isZero(v):
			delete(body, k)
		default:
			return refuse("%s is not allowed", k)
		}
	}
	labels, err := objectField(body, "Labels")
	if err != nil {
		return err
	}
	labels[proto.SandboxLabel] = id
	delete(labels, runtime.LabelStateDir)
	if agent != "" {
		labels[runtime.LabelStateDir] = agent
	}
	body["Labels"] = labels

	if err := rewriteEnv(body); err != nil {
		return err
	}
	hc, err := objectField(body, "HostConfig")
	if err != nil {
		return err
	}
	if err := rewriteHostConfig(hc, limits); err != nil {
		return err
	}
	body["HostConfig"] = hc
	return checkNetworkingConfig(body)
}

func rewriteEnv(body map[string]any) error {
	var env []any
	if v, ok := body["Env"]; ok && v != nil {
		list, ok := v.([]any)
		if !ok {
			return refuse("Env must be a list")
		}
		for _, e := range list {
			s, ok := e.(string)
			if !ok {
				return refuse("Env must be a list of strings")
			}
			if isGPUEnv(s) {
				continue
			}
			env = append(env, s)
		}
	}
	// A daemon whose default runtime is nvidia would otherwise hand a CUDA
	// image every card through the image's own NVIDIA_VISIBLE_DEVICES.
	body["Env"] = append(env, "NVIDIA_VISIBLE_DEVICES=void")
	return nil
}

func isGPUEnv(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	for _, g := range gpuEnv {
		if strings.EqualFold(name, g) {
			return true
		}
	}
	return false
}

func rewriteHostConfig(hc map[string]any, limits proto.SandboxLimits) error {
	for k, v := range hc {
		switch k {
		case "Memory", "MemorySwap", "NanoCpus", "CpuQuota", "CpuPeriod", "PidsLimit":
			// set below
		case "NetworkMode":
			s, _ := v.(string)
			if v != nil && !isString(v) || !allowedNetworks[s] {
				return refuse("NetworkMode %v is not allowed (bridge or none only)", v)
			}
		case "PidMode", "IpcMode", "UTSMode", "UsernsMode", "CgroupnsMode":
			s, ok := v.(string)
			if v != nil && !ok {
				return refuse("%s must be a string", k)
			}
			if s == "host" || strings.HasPrefix(s, "container:") {
				return refuse("%s %s is not allowed", k, s)
			}
		case "SecurityOpt":
			opts, err := stringList(v, k)
			if err != nil {
				return err
			}
			for _, o := range opts {
				lo := strings.ToLower(o)
				if strings.Contains(lo, "unconfined") || strings.HasPrefix(lo, "label=disable") || strings.HasPrefix(lo, "label:disable") {
					return refuse("SecurityOpt %s is not allowed", o)
				}
			}
		case "PortBindings":
			if err := loopbackPorts(v); err != nil {
				return err
			}
		case "Mounts":
			if err := checkMounts(v); err != nil {
				return err
			}
		case "LogConfig":
			if v == nil {
				continue
			}
			lc, ok := v.(map[string]any)
			if !ok {
				return refuse("LogConfig must be an object")
			}
			t, _ := lc["Type"].(string)
			if !allowedLogDrivers[t] {
				return refuse("log driver %s is not allowed", t)
			}
		case "OomScoreAdj":
			if n, ok := asInt(v); ok && n < 0 {
				return refuse("a negative OomScoreAdj is not allowed")
			}
		case "Runtime":
			if s, _ := v.(string); s != "" && s != "runc" {
				return refuse("runtime %s is not allowed", s)
			}
		default:
			if hostConfigKeys[k] {
				continue
			}
			if isZero(v) {
				delete(hc, k)
				continue
			}
			return refuse("HostConfig.%s is not allowed", k)
		}
	}
	applyLimits(hc, limits)
	// An init process unless the app chose: a sandbox's main process is
	// typically an interpreter left waiting on a TTY, and as PID 1 it ignores
	// SIGTERM, so every stop would sit out the whole stop timeout (ms-enclave
	// stops its pool one container at a time, 10 s each).
	if v, ok := hc["Init"]; !ok || v == nil {
		hc["Init"] = true
	}
	return nil
}

// applyLimits caps memory, CPU and PIDs at the instance's limits: the request
// when it asks for less, the limit when it asks for more or nothing. CPU is
// expressed as NanoCpus (Docker refuses it alongside CpuQuota/CpuPeriod), and
// swap is held to the memory limit.
func applyLimits(hc map[string]any, l proto.SandboxLimits) {
	mem := capped(hc["Memory"], l.MemoryBytes)
	hc["Memory"] = mem
	hc["MemorySwap"] = mem

	cpu, _ := asInt(hc["NanoCpus"])
	if cpu <= 0 {
		quota, _ := asInt(hc["CpuQuota"])
		period, _ := asInt(hc["CpuPeriod"])
		if quota > 0 && period > 0 {
			cpu = quota * 1e9 / period
		}
	}
	if cpu <= 0 || cpu > l.NanoCPUs {
		cpu = l.NanoCPUs
	}
	hc["NanoCpus"] = cpu
	delete(hc, "CpuQuota")
	delete(hc, "CpuPeriod")

	hc["PidsLimit"] = capped(hc["PidsLimit"], l.PidsLimit)
}

func capped(v any, limit int64) int64 {
	n, _ := asInt(v)
	if n <= 0 || n > limit {
		return limit
	}
	return n
}

// loopbackPorts binds every published port to 127.0.0.1: a sandbox's port is
// for the app on this node, never for the network.
func loopbackPorts(v any) error {
	if v == nil {
		return nil
	}
	ports, ok := v.(map[string]any)
	if !ok {
		return refuse("PortBindings must be an object")
	}
	for port, bv := range ports {
		if bv == nil {
			continue
		}
		bindings, ok := bv.([]any)
		if !ok {
			return refuse("PortBindings[%s] must be a list", port)
		}
		for i, b := range bindings {
			m, ok := b.(map[string]any)
			if b == nil {
				m, ok = map[string]any{}, true
			}
			if !ok {
				return refuse("PortBindings[%s] entries must be objects", port)
			}
			m["HostIp"] = "127.0.0.1"
			bindings[i] = m
		}
	}
	return nil
}

// checkMounts allows tmpfs and anonymous volumes only: no bind, no named
// volume (shared with whoever else names it), no volume driver options (the
// local driver's o=bind reaches any host path).
func checkMounts(v any) error {
	if v == nil {
		return nil
	}
	list, ok := v.([]any)
	if !ok {
		return refuse("Mounts must be a list")
	}
	for _, mv := range list {
		m, ok := mv.(map[string]any)
		if !ok {
			return refuse("Mounts entries must be objects")
		}
		t, _ := m["Type"].(string)
		switch t {
		case "tmpfs":
			if src, _ := m["Source"].(string); src != "" {
				return refuse("a tmpfs mount takes no source")
			}
		case "volume":
			if src, _ := m["Source"].(string); src != "" {
				return refuse("named volume %s is not allowed (anonymous volumes only)", src)
			}
			if vo, ok := m["VolumeOptions"].(map[string]any); ok && !isZero(vo["DriverConfig"]) {
				return refuse("volume driver options are not allowed")
			}
		default:
			return refuse("%s mounts are not allowed (tmpfs and anonymous volumes only)", t)
		}
	}
	return nil
}

func checkNetworkingConfig(body map[string]any) error {
	v, ok := body["NetworkingConfig"]
	if !ok || v == nil {
		delete(body, "NetworkingConfig")
		return nil
	}
	nc, ok := v.(map[string]any)
	if !ok {
		return refuse("NetworkingConfig must be an object")
	}
	for k, sub := range nc {
		if k != "EndpointsConfig" {
			if isZero(sub) {
				delete(nc, k)
				continue
			}
			return refuse("NetworkingConfig.%s is not allowed", k)
		}
		if sub == nil {
			continue
		}
		eps, ok := sub.(map[string]any)
		if !ok {
			return refuse("EndpointsConfig must be an object")
		}
		for name := range eps {
			if !allowedNetworks[name] {
				return refuse("network %s is not allowed (bridge or none only)", name)
			}
		}
	}
	if len(nc) == 0 {
		delete(body, "NetworkingConfig")
	}
	return nil
}

func objectField(body map[string]any, key string) (map[string]any, error) {
	v, ok := body[key]
	if !ok || v == nil {
		return map[string]any{}, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, refuse("%s must be an object", key)
	}
	return m, nil
}

func stringList(v any, key string) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, refuse("%s must be a list", key)
	}
	out := make([]string, 0, len(list))
	for _, e := range list {
		s, ok := e.(string)
		if !ok {
			return nil, refuse("%s must be a list of strings", key)
		}
		out = append(out, s)
	}
	return out, nil
}

func isString(v any) bool { _, ok := v.(string); return ok }

func asInt(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return i, true
		}
		if f, err := n.Float64(); err == nil {
			return int64(f), true
		}
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	}
	return 0, false
}

// isZero reports an unset JSON value: null, false, 0, "", [] or {}.
func isZero(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case json.Number:
		f, err := x.Float64()
		return err == nil && f == 0
	case float64:
		return x == 0
	case []any:
		return len(x) == 0
	case map[string]any:
		return len(x) == 0
	}
	return false
}
