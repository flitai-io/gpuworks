package benchexec

import (
	"encoding/json"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestRedactBenchmarkEnvBySensitiveKeySuffix(t *testing.T) {
	got := redactBenchmarkEnv(map[string]string{
		"HF_TOKEN":                       "hf-secret",
		"HUGGING_FACE_HUB_TOKEN":         "hub-secret",
		"OPENAI_API_KEY":                 "api-secret",
		"AWS_SECRET_ACCESS_KEY":          "aws-secret",
		"GOOGLE_APPLICATION_CREDENTIALS": "credentials-secret",
		"VLLM_LOGGING_LEVEL":             "INFO",
	})
	for _, key := range []string{"HF_TOKEN", "HUGGING_FACE_HUB_TOKEN", "OPENAI_API_KEY", "AWS_SECRET_ACCESS_KEY", "GOOGLE_APPLICATION_CREDENTIALS"} {
		if got[key] != "<redacted>" {
			t.Errorf("%s = %q, want redacted", key, got[key])
		}
	}
	if got["VLLM_LOGGING_LEVEL"] != "INFO" {
		t.Fatalf("non-sensitive env changed: %+v", got)
	}
}

func TestBenchmarkTensorParallelFromArgv(t *testing.T) {
	if got := benchmarkTensorParallel(deploy.EngineVLLM, []string{"serve", "model", "--tensor-parallel-size", "4"}, 2); got != 4 {
		t.Fatalf("tp = %d, want 4", got)
	}
	if got := benchmarkTensorParallel(deploy.EngineVLLM, []string{"--tensor-parallel-size=8"}, 2); got != 8 {
		t.Fatalf("tp = %d, want 8", got)
	}
	// The other spellings belong to the engine too: SGLang injects --tp-size.
	if got := benchmarkTensorParallel(deploy.EngineSGLang, []string{"--tp-size", "4"}, 2); got != 4 {
		t.Fatalf("sglang tp = %d, want 4", got)
	}
	// An engine with no TP flags of its own (a callable adapter owns its argv)
	// reports the fallback rather than reading a spelling that is not its own.
	if got := benchmarkTensorParallel(deploy.EngineCallable, []string{"--tensor-parallel-size", "4"}, 2); got != 2 {
		t.Fatalf("callable tp = %d, want the fallback 2", got)
	}
}

// The limits a measured instance ran with are read from its recorded launch's
// resolved fields. An instance launched before limits were typed, whose docker
// args state a limit, records none: whether the runtime applied those args is
// not known, so it reads as not recorded rather than as a value or as
// unlimited. An external endpoint records no limits either.
func TestBenchmarkSnapshotRecordsTheLaunchLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		spec proto.InstanceDesiredState
		want string
	}{
		"resolved": {
			spec: proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{Resources: &proto.ContainerResources{CPUMillis: 4000, CPUSource: proto.ContainerResourceSourceSiteDefault, MemoryBytes: 32 << 30, MemorySource: proto.ContainerResourceSourceTemplate}}},
			want: `{"cpu_millis":4000,"memory_bytes":34359738368,"cpu_source":"site_default","memory_source":"template"}`,
		},
		"no limit": {
			spec: proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{DockerArgs: []string{"--ipc=host"}}},
			want: `{"cpu_millis":0,"memory_bytes":0,"cpu_source":"none","memory_source":"none"}`,
		},
		"launched before typed limits": {
			spec: proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{DockerArgs: []string{"--ipc=host", "--memory", "16g", "--cpus=2.5"}}},
			want: `null`,
		},
		"launched before typed limits, memory only": {
			spec: proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{DockerArgs: []string{"-m=8g"}}},
			want: `null`,
		},
	} {
		raw, err := json.Marshal(launchContainerLimits(tc.spec))
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", name, raw, tc.want)
		}
	}
	external, err := json.Marshal(Snapshot{TargetKind: "external", Model: "m", LoadOrigin: "server"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(external), "container_limits") {
		t.Fatalf("an external endpoint records limits: %s", external)
	}
}

type stubSnapshotReader struct{}

func (stubSnapshotReader) GetModel(uint) (*store.Model, error) { return nil, store.ErrNotFound }
func (stubSnapshotReader) NodeByID(uint) (*store.Node, error)  { return nil, store.ErrNotFound }

func TestTargetSnapshotRedactsEnvAndCommandCanaries(t *testing.T) {
	desired, err := json.Marshal(proto.InstanceDesiredState{
		Engine: "vllm",
		Image:  "vllm:test",
		ResolvedLaunch: proto.ResolvedLaunch{
			Entrypoint: []string{"vllm", "serve", "--api-key", "E1", "E2"},
			Argv: []string{
				"/model", "--api-key", "K1", "K2",
				"--hf-token", "hf_secret",
				"--extra", "sk-canary1234567890abcdef",
				"--url", "https://ghp_SECRET123456@github.com/org/repo?token=QUERY_SECRET",
				"--port", "8000",
			},
			DockerArgs: []string{
				"-e", "AUTHORIZATION=Bearer dock_tok",
				"--api-key", "D1", "D2",
				"--ipc=host",
			},
			Env: map[string]string{
				"HTTP_PROXY":      "http://u:proxy_pass@host:8080",
				"AUTHORIZATION":   "Bearer env_tok",
				"PRIVATE_KEY_PEM": "pem_secret",
				"HF_TOKEN":        "hf_env_secret",
				"TOKEN_VAL":       "sk-canary1234567890abcdef",
				"NORMAL":          "visible",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := TargetSnapshot(stubSnapshotReader{}, SnapshotInput{
		TargetKind: "instance", Entry: EntryInstance,
		BaseURL: "https://ghp_BASE_USER@host.test/v1?token=BASE_QUERY&safe=1#access_token=BASE_FRAG",
		Model:   "m", LoadOrigin: "server", NumGPUs: 1,
		Deployment: &store.Deployment{ID: 1, Name: "d", ServedName: "m", Engine: "vllm"},
		Leader:     &store.Instance{UUID: "inst-1", DesiredStateJSON: string(desired)},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{
		"BASE_USER", "BASE_QUERY", "BASE_FRAG",
		"E1", "E2", "K1", "K2", "hf_secret", "sk-canary1234567890abcdef",
		"ghp_SECRET123456", "QUERY_SECRET", "dock_tok", "D1", "D2",
		"proxy_pass", "env_tok", "pem_secret", "hf_env_secret",
	} {
		if strings.Contains(raw, secret) {
			t.Errorf("TargetSnapshot leaked %q:\n%s", secret, raw)
		}
	}
	for _, safe := range []string{"--port", "8000", "--ipc=host", `"NORMAL":"visible"`, "host.test/v1", "safe=1"} {
		if !strings.Contains(raw, safe) {
			t.Errorf("TargetSnapshot lost benign %q:\n%s", safe, raw)
		}
	}
	// External targets (Deployment == nil) must also redact BaseURL.
	extRaw, err := TargetSnapshot(stubSnapshotReader{}, SnapshotInput{
		TargetKind: "external",
		BaseURL:    "https://ext_user:ext_pass@api.example.test/v1?api_key=EXT_QUERY&safe=yes#frag_secret",
		Model:      "m", LoadOrigin: "server", NumGPUs: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"ext_user", "ext_pass", "EXT_QUERY", "frag_secret"} {
		if strings.Contains(extRaw, secret) {
			t.Errorf("external TargetSnapshot leaked %q:\n%s", secret, extRaw)
		}
	}
	if !strings.Contains(extRaw, "api.example.test/v1") || !strings.Contains(extRaw, "safe=yes") {
		t.Errorf("external TargetSnapshot lost safe base_url parts:\n%s", extRaw)
	}
}
