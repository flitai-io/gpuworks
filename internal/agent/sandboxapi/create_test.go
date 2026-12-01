package sandboxapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestCreateRefusesEachDangerousField(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	hc := func(k string, v any) map[string]any {
		return map[string]any{"Image": "python:3.11-slim", "HostConfig": map[string]any{k: v}}
	}
	cases := map[string]map[string]any{
		"privileged":         hc("Privileged", true),
		"cap add":            hc("CapAdd", []string{"SYS_ADMIN"}),
		"devices":            hc("Devices", []map[string]string{{"PathOnHost": "/dev/nvidia0", "PathInContainer": "/dev/nvidia0"}}),
		"device requests":    hc("DeviceRequests", []map[string]any{{"Driver": "nvidia", "Count": -1}}),
		"device cgroup":      hc("DeviceCgroupRules", []string{"c 195:* rwm"}),
		"binds":              hc("Binds", []string{"/:/host"}),
		"named volume bind":  hc("Binds", []string{"shared:/data"}),
		"bind mount":         hc("Mounts", []map[string]any{{"Type": "bind", "Source": "/etc", "Target": "/x"}}),
		"named volume":       hc("Mounts", []map[string]any{{"Type": "volume", "Source": "shared", "Target": "/x"}}),
		"volume driver opts": hc("Mounts", []map[string]any{{"Type": "volume", "Target": "/x", "VolumeOptions": map[string]any{"DriverConfig": map[string]any{"Name": "local", "Options": map[string]string{"o": "bind", "device": "/"}}}}}),
		"tmpfs with source":  hc("Mounts", []map[string]any{{"Type": "tmpfs", "Source": "/etc", "Target": "/x"}}),
		"npipe mount":        hc("Mounts", []map[string]any{{"Type": "npipe", "Target": "/x"}}),
		"volume driver":      hc("VolumeDriver", "local-persist"),
		"volumes from":       hc("VolumesFrom", []string{"gwapp-" + appA}),
		"host network":       hc("NetworkMode", "host"),
		"container network":  hc("NetworkMode", "container:gwapp-"+appA),
		"named network":      hc("NetworkMode", "infra-net"),
		"host pid":           hc("PidMode", "host"),
		"container pid":      hc("PidMode", "container:abc"),
		"host ipc":           hc("IpcMode", "host"),
		"host uts":           hc("UTSMode", "host"),
		"host userns":        hc("UsernsMode", "host"),
		"host cgroupns":      hc("CgroupnsMode", "host"),
		"seccomp unconfined": hc("SecurityOpt", []string{"seccomp=unconfined"}),
		"apparmor":           hc("SecurityOpt", []string{"apparmor:unconfined"}),
		"label disable":      hc("SecurityOpt", []string{"label=disable"}),
		"sysctls":            hc("Sysctls", map[string]string{"net.ipv4.ip_forward": "1"}),
		"publish all":        hc("PublishAllPorts", true),
		"cgroup parent":      hc("CgroupParent", "/"),
		"runtime nvidia":     hc("Runtime", "nvidia"),
		"links":              hc("Links", []string{"gwapp-x:app"}),
		"masked paths":       hc("MaskedPaths", []string{"/proc/kcore"}),
		"annotations":        hc("Annotations", map[string]string{"cdi.k8s.io/gpu": "nvidia.com/gpu=all"}),
		"syslog driver":      hc("LogConfig", map[string]any{"Type": "syslog", "Config": map[string]string{"syslog-address": "tcp://x:514"}}),
		"oom score":          hc("OomScoreAdj", -1000),
		"unknown field":      hc("FutureEscape", "yes"),
		"named endpoint":     {"Image": "python:3.11-slim", "NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{"infra-net": map[string]any{}}}},
		"networking extra":   {"Image": "python:3.11-slim", "NetworkingConfig": map[string]any{"Other": map[string]any{"x": 1}}},
		"unknown config":     {"Image": "python:3.11-slim", "Mystery": true},
		"host config shape":  {"Image": "python:3.11-slim", "HostConfig": "privileged"},
		"labels shape":       {"Image": "python:3.11-slim", "Labels": []string{"a"}},
		"env shape":          {"Image": "python:3.11-slim", "Env": "A=1"},
	}
	for name, body := range cases {
		status, raw := c.call(http.MethodPost, "/v1.55/containers/create?name=sandbox-1", body)
		if status != http.StatusForbidden {
			t.Errorf("%s: create = %d %s, want 403", name, status, raw)
			continue
		}
		if msg := errorMessage(t, raw); !strings.HasPrefix(msg, "gpuworks sandbox: ") {
			t.Errorf("%s: message %q", name, msg)
		}
	}
	if h.docker.called("containers/create") {
		t.Fatalf("a refused create reached the daemon")
	}
	c.mustCall(http.MethodPost, "/v1.55/containers/create", "{not json", http.StatusBadRequest)
	c.mustCall(http.MethodPost, "/v1.55/containers/create", strings.Repeat(" ", maxRequestBody+1), http.StatusRequestEntityTooLarge)
}

func TestCreateRefusesReservedNames(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	for _, name := range []string{"gpuworks-qwen", "/gpuworks-x", "gwapp-" + appA, "gwapp-x"} {
		raw := c.mustCall(http.MethodPost, "/v1.55/containers/create?name="+name, map[string]any{"Image": "python:3.11-slim"}, http.StatusForbidden)
		if !strings.Contains(errorMessage(t, raw), "reserved") {
			t.Fatalf("%s: %s", name, raw)
		}
	}
	c.create("sandbox-gpuworks-ok", nil)
}

func hostConfigOf(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	hc, ok := body["HostConfig"].(map[string]any)
	if !ok {
		t.Fatalf("no HostConfig in %v", body)
	}
	return hc
}

func num(t *testing.T, v any) int64 {
	t.Helper()
	n, ok := asInt(v)
	if !ok {
		t.Fatalf("%v (%T) is not a number", v, v)
	}
	return n
}

func TestCreateCapsResourcesAndLabelsTheContainer(t *testing.T) {
	h := newHarness(t)
	limits := &proto.SandboxLimits{MemoryBytes: 2 << 30, NanoCPUs: 1e9, PidsLimit: 256, MaxContainers: 10}
	c := h.start(appA, limits)

	// ms-enclave's measured request: 4 GiB, CpuQuota/CpuPeriod = 2 cores,
	// bridge, no PidsLimit, NetworkingConfig {"bridge": null}.
	var measured map[string]any
	_ = json.Unmarshal([]byte(`{"Tty": true, "OpenStdin": true, "StdinOnce": false, "AttachStdin": false, "AttachStdout": false, "AttachStderr": false, "Image": "python:3.11-slim", "NetworkDisabled": false, "WorkingDir": "/sandbox", "HostConfig": {"Memory": 4294967296, "NetworkMode": "bridge", "CpuQuota": 200000, "CpuPeriod": 100000}, "NetworkingConfig": {"bridge": null}}`), &measured)
	c.create("sandbox-asgtw93p", measured)
	sent := h.docker.lastCreate()
	hc := hostConfigOf(t, sent)
	if num(t, hc["Memory"]) != 2<<30 || num(t, hc["MemorySwap"]) != 2<<30 || num(t, hc["NanoCpus"]) != 1e9 || num(t, hc["PidsLimit"]) != 256 {
		t.Fatalf("limits not capped: %v", hc)
	}
	if _, ok := hc["CpuQuota"]; ok {
		t.Fatalf("CpuQuota left beside NanoCpus: %v", hc)
	}
	if hc["NetworkMode"] != "bridge" || sent["WorkingDir"] != "/sandbox" || sent["Tty"] != true {
		t.Fatalf("request fields lost: %v", sent)
	}
	if _, ok := sent["NetworkingConfig"]; ok {
		t.Fatalf("empty NetworkingConfig kept: %v", sent["NetworkingConfig"])
	}
	if hc["Init"] != true {
		t.Fatalf("no init process for a request that did not choose: %v", hc)
	}
	labels := sent["Labels"].(map[string]any)
	if labels[proto.SandboxLabel] != appA {
		t.Fatalf("labels = %v", labels)
	}

	// Asking for less keeps the request; spoofing the label is overridden.
	c.create("", map[string]any{
		"Image":  "python:3.11-slim",
		"Labels": map[string]string{proto.SandboxLabel: appB, "role": "x"},
		"Env":    []string{"A=1", "NVIDIA_VISIBLE_DEVICES=all", "nvidia_driver_capabilities=all", "ASCEND_VISIBLE_DEVICES=0"},
		"HostConfig": map[string]any{
			"Memory": 512 << 20, "NanoCpus": 5e8, "PidsLimit": 64, "MemorySwap": -1,
			"PortBindings": map[string]any{"8888/tcp": []map[string]string{{"HostIp": "0.0.0.0", "HostPort": "18888"}}, "9000/tcp": []any{nil}},
			"Mounts":       []map[string]any{{"Type": "tmpfs", "Target": "/scratch"}, {"Type": "volume", "Target": "/work"}},
			"Privileged":   false, "CapAdd": nil, "Binds": []string{}, "MaskedPaths": []string{}, "Sysctls": map[string]string{},
			"NetworkMode": "default", "SecurityOpt": []string{"no-new-privileges"}, "CapDrop": []string{"ALL"},
			"LogConfig": map[string]any{"Type": "json-file"}, "Runtime": "runc", "IpcMode": "private",
		},
		"NetworkingConfig": map[string]any{"EndpointsConfig": map[string]any{"bridge": map[string]any{}}},
	})
	sent = h.docker.lastCreate()
	hc = hostConfigOf(t, sent)
	if num(t, hc["Memory"]) != 512<<20 || num(t, hc["MemorySwap"]) != 512<<20 || num(t, hc["NanoCpus"]) != 5e8 || num(t, hc["PidsLimit"]) != 64 {
		t.Fatalf("smaller request not kept: %v", hc)
	}
	for _, k := range []string{"Privileged", "CapAdd", "Binds", "MaskedPaths", "Sysctls"} {
		if _, ok := hc[k]; ok {
			t.Fatalf("unset %s not dropped: %v", k, hc)
		}
	}
	pb := hc["PortBindings"].(map[string]any)
	if b := pb["8888/tcp"].([]any)[0].(map[string]any); b["HostIp"] != "127.0.0.1" || b["HostPort"] != "18888" {
		t.Fatalf("port binding = %v", b)
	}
	if b := pb["9000/tcp"].([]any)[0].(map[string]any); b["HostIp"] != "127.0.0.1" {
		t.Fatalf("empty port binding = %v", b)
	}
	labels = sent["Labels"].(map[string]any)
	if labels[proto.SandboxLabel] != appA || labels["role"] != "x" {
		t.Fatalf("labels = %v", labels)
	}
	env := sent["Env"].([]any)
	if len(env) != 2 || env[0] != "A=1" || env[1] != "NVIDIA_VISIBLE_DEVICES=void" {
		t.Fatalf("env = %v", env)
	}

	// An explicit Init: false is the app's choice and kept.
	c.create("", map[string]any{"Image": "python:3.11-slim", "HostConfig": map[string]any{"Init": false}})
	if hc = hostConfigOf(t, h.docker.lastCreate()); hc["Init"] != false {
		t.Fatalf("explicit Init false overridden: %v", hc)
	}

	// Nothing asked: the limits.
	c.create("", map[string]any{"Image": "python:3.11-slim"})
	hc = hostConfigOf(t, h.docker.lastCreate())
	if num(t, hc["Memory"]) != 2<<30 || num(t, hc["NanoCpus"]) != 1e9 || num(t, hc["PidsLimit"]) != 256 {
		t.Fatalf("defaults = %v", hc)
	}
	// Unlimited PIDs (-1) and a bigger NanoCpus are capped.
	c.create("", map[string]any{"Image": "python:3.11-slim", "HostConfig": map[string]any{"PidsLimit": -1, "NanoCpus": 8e9, "Memory": 0}})
	hc = hostConfigOf(t, h.docker.lastCreate())
	if num(t, hc["PidsLimit"]) != 256 || num(t, hc["NanoCpus"]) != 1e9 || num(t, hc["Memory"]) != 2<<30 {
		t.Fatalf("caps = %v", hc)
	}

	// The daemon's own refusals come back as they are.
	raw := c.mustCall(http.MethodPost, "/v1.55/containers/create", map[string]any{"Image": "missing:1"}, http.StatusNotFound)
	if errorMessage(t, raw) != "No such image: missing:1" {
		t.Fatalf("daemon refusal = %s", raw)
	}
	raw = c.mustCall(http.MethodPost, "/v1.55/containers/create?name=sandbox-asgtw93p", map[string]any{"Image": "python:3.11-slim"}, http.StatusConflict)
	if !strings.Contains(errorMessage(t, raw), "is already in use") {
		t.Fatalf("name conflict = %s", raw)
	}
}

func TestEffectiveLimitsFillUnsetFields(t *testing.T) {
	if got := effectiveLimits(nil); got != DefaultLimits {
		t.Fatalf("nil limits = %+v", got)
	}
	got := effectiveLimits(&proto.SandboxLimits{MemoryBytes: 1 << 30})
	want := DefaultLimits
	want.MemoryBytes = 1 << 30
	if got != want {
		t.Fatalf("partial limits = %+v", got)
	}
}

func TestMaxContainersIsEnforced(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, &proto.SandboxLimits{MaxContainers: 2})
	other := h.start(appB, &proto.SandboxLimits{MaxContainers: 2})
	other.create("", nil)
	other.create("", nil)
	first := c.create("", nil)
	c.create("", nil)
	raw := c.mustCall(http.MethodPost, "/v1.55/containers/create", map[string]any{"Image": "python:3.11-slim"}, http.StatusConflict)
	if !strings.Contains(errorMessage(t, raw), "limit 2") {
		t.Fatalf("limit message %s", raw)
	}
	c.mustCall(http.MethodDelete, "/v1.55/containers/"+first+"?force=True", nil, 204)
	c.create("", nil)

	// Raising the limit on a running endpoint applies to the next create.
	if _, err := h.p.Start(appA, &proto.SandboxLimits{MaxContainers: 3}); err != nil {
		t.Fatal(err)
	}
	c.create("", nil)
}

// A create the caller gave up on (its client timed out against a slow daemon)
// still finishes in the daemon; the endpoint removes that container instead of
// leaving it to hold a slot of the limit until the instance restarts.
func TestCreateAbandonedByTheCallerIsRemoved(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, &proto.SandboxLimits{MaxContainers: 2})
	gate := make(chan struct{})
	h.docker.mu.Lock()
	h.docker.createGate = gate
	h.docker.mu.Unlock()

	impatient := newClient(t, c.socket)
	impatient.http.Timeout = 200 * time.Millisecond
	raw, _ := json.Marshal(map[string]any{"Image": "python:3.11-slim"})
	req, _ := http.NewRequest(http.MethodPost, "http://docker/v1.55/containers/create?name=sandbox-abandoned", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	if resp, err := impatient.http.Do(req); err == nil {
		resp.Body.Close()
		t.Fatalf("create answered %d before the daemon finished", resp.StatusCode)
	}
	// The endpoint learns of the hang-up asynchronously, when its read of the
	// closed connection returns; a loaded daemon finishes the create long
	// after that. Releasing the create in the same instant as the hang-up
	// races the two and is not the case under test.
	time.Sleep(100 * time.Millisecond)
	h.docker.mu.Lock()
	h.docker.createGate = nil
	h.docker.mu.Unlock()
	close(gate)

	eventually(t, "the abandoned container is removed", func() bool {
		return h.docker.containerCount() == 0 && h.docker.called("DELETE /containers/")
	})
	// Both slots are free again.
	c.create("", nil)
	c.create("", nil)
}
