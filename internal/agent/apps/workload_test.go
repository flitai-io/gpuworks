package apps

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/commandlog"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestBuildWorkloadWithoutProxyStillKeepsLoopbackOffAnyProxy(t *testing.T) {
	ws := buildWorkload(proto.AppDesiredState{ID: testID, App: "x", Generation: 3}, "img", nil, proto.NetworkConfig{}, "", "")
	if _, ok := ws.Env["HTTP_PROXY"]; ok {
		t.Fatalf("proxy set without one configured: %v", ws.Env)
	}
	if ws.Env["NO_PROXY"] != "127.0.0.1,localhost,::1" || ws.Env["no_proxy"] != "127.0.0.1,localhost,::1" {
		t.Fatalf("NO_PROXY = %q / %q", ws.Env["NO_PROXY"], ws.Env["no_proxy"])
	}
	if len(ws.Entrypoint) != 0 || len(ws.Ports) != 0 || !ws.HostNetwork {
		t.Fatalf("workload = %+v", ws)
	}
	if ws.Labels[LabelGeneration] != "3" || ws.Labels[LabelInstance] != testID || ws.Labels[LabelApp] != "x" {
		t.Fatalf("labels = %v", ws.Labels)
	}
	// The labels are the runtime's to render; no container option is
	// written here.
	if len(ws.DockerArgs) != 0 || len(ws.GPUIndexes) != 0 {
		t.Fatalf("container options = %v, cards = %v", ws.DockerArgs, ws.GPUIndexes)
	}
}

// The server's own variables win over the node's proxy, but NO_PROXY keeps
// the loopback whatever they say.
func TestBuildWorkloadServerEnvWinsButLoopbackStays(t *testing.T) {
	spec := proto.AppDesiredState{ID: testID, Env: map[string]string{"HTTPS_PROXY": "http://app-proxy:1", "NO_PROXY": "internal.example, localhost"}}
	ws := buildWorkload(spec, "img", nil, proto.NetworkConfig{HTTPSProxy: "http://node:3128", NoProxy: "a"}, "", "")
	if ws.Env["HTTPS_PROXY"] != "http://app-proxy:1" || ws.Env["https_proxy"] != "http://node:3128" {
		t.Fatalf("env = %v", ws.Env)
	}
	if ws.Env["NO_PROXY"] != "internal.example,localhost,127.0.0.1,::1" || ws.Env["no_proxy"] != "a,127.0.0.1,localhost,::1" {
		t.Fatalf("NO_PROXY = %q, no_proxy = %q", ws.Env["NO_PROXY"], ws.Env["no_proxy"])
	}
}

// Keys and proxy credentials an app gets must not reach the agent's log of
// the runtime command (commandlog.RedactArgv is what the CLI drivers log).
func TestAppSecretsAreRedactedInTheRuntimeCommandLog(t *testing.T) {
	spec := proto.AppDesiredState{ID: testID, Env: map[string]string{
		"EVALSCOPE_DEFAULT_API_KEY": "gw-secret-1",
		"OPENAI_API_KEY":            "gw-secret-2",
		"MODELSCOPE_CACHE":          "/data/app/datasets",
	}}
	ws := buildWorkload(spec, "img", nil, proto.NetworkConfig{HTTPProxy: "http://user:proxy-pass@proxy:3128"}, "", "")
	var argv []string
	for k, v := range ws.Env {
		argv = append(argv, "-e", k+"="+v)
	}
	logged := strings.Join(commandlog.RedactArgv(argv), " ")
	for _, secret := range []string{"gw-secret-1", "gw-secret-2", "proxy-pass"} {
		if strings.Contains(logged, secret) {
			t.Fatalf("%q reached the command log: %s", secret, logged)
		}
	}
	if !strings.Contains(logged, "MODELSCOPE_CACHE=/data/app/datasets") {
		t.Fatalf("a harmless variable was redacted: %s", logged)
	}
}

func TestValidIDAndContainerName(t *testing.T) {
	for id, want := range map[string]bool{
		testID: true, "app-0123456789AB": false, "app-0123": false, "gpuworks-0123456789ab": false, "app-0123456789ab/..": false,
	} {
		if ValidID(id) != want {
			t.Errorf("ValidID(%q) = %t", id, !want)
		}
	}
	if ContainerName(testID) != "gwapp-"+testID {
		t.Fatal(ContainerName(testID))
	}
}
