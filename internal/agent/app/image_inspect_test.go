package app

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
	"gpuworks.ai/gpuworks/internal/agent/runtime/recording"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestRPCImageInspectRedactsEnv(t *testing.T) {
	for _, tc := range []struct {
		name      string
		env, want map[string]string
	}{
		{"secrets", map[string]string{"API_TOKEN": "token-canary", "PASSWORD": "password-canary", "LOG_LEVEL": "info", "CONFIG": `{"api_token":"nested-canary"}`}, map[string]string{"API_TOKEN": "<redacted>", "PASSWORD": "<redacted>", "LOG_LEVEL": "info", "CONFIG": "<redacted>"}},
		{"nil", nil, nil},
		{"empty", map[string]string{}, map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			driver := recording.New(t.TempDir() + "/spec.json")
			original := maps.Clone(tc.env)
			driver.InjectInspection(runtime.ImageInspection{ID: "sha256:test", Entrypoint: []string{"vllm"}, Cmd: []string{"serve"}, Env: tc.env, Volumes: []string{"/model"}})
			n := NewNodeRuntime(slog.Default(), driver, t.TempDir())
			got, err := n.OnRPC(context.Background(), proto.RPCImageInspect, json.RawMessage(`{"image_ref":"repo/image:tag"}`))
			if err != nil {
				t.Fatal(err)
			}
			want := proto.ImageInspectResult{ImageRef: "repo/image:tag", ImageID: "sha256:test", Entrypoint: []string{"vllm"}, Cmd: []string{"serve"}, Env: tc.want, Volumes: []string{"/model"}}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("inspection = %+v, want %+v", got, want)
			}
			if !reflect.DeepEqual(tc.env, original) {
				t.Fatal("inspection mutated runtime environment")
			}
			if calls := driver.Calls(); !reflect.DeepEqual(calls, []string{"InspectImage(repo/image:tag)"}) {
				t.Fatalf("runtime calls = %v", calls)
			}
		})
	}
}

func TestRPCImageInspectPropagatesRuntimeError(t *testing.T) {
	driver := recording.New(t.TempDir() + "/spec.json")
	want := errors.New("image unavailable")
	driver.InjectInspectFailure(want)
	n := NewNodeRuntime(slog.Default(), driver, t.TempDir())
	got, err := n.OnRPC(context.Background(), proto.RPCImageInspect, json.RawMessage(`{"image_ref":"repo/image:tag"}`))
	if !errors.Is(err, want) || got != nil {
		t.Fatalf("inspection = %v, error = %v", got, err)
	}
}

func TestRPCImageInspectRedactsEntrypointAndCmd(t *testing.T) {
	driver := recording.New(t.TempDir() + "/spec.json")
	origEntry := []string{"vllm", "--api-key", "E1", "E2", "--hf-token", "hf_entry_secret"}
	origCmd := []string{"serve", "/model", "--api-key", "K1", "K2", "--extra", "sk-canary1234567890abcdef", "--url", "https://ghp_SECRET123456@github.com/org/repo?token=QUERY_SECRET", "--port", "8000"}
	origEnv := map[string]string{
		"HTTP_PROXY":      "http://u:proxy_pass@host:8080",
		"AUTHORIZATION":   "Bearer env_tok",
		"PRIVATE_KEY_PEM": "pem_secret",
		"LOG_LEVEL":       "info",
	}
	entryCopy := append([]string(nil), origEntry...)
	cmdCopy := append([]string(nil), origCmd...)
	driver.InjectInspection(runtime.ImageInspection{
		ID:         "sha256:test",
		Entrypoint: origEntry,
		Cmd:        origCmd,
		Env:        origEnv,
		Volumes:    []string{"--token", "/model", "/mnt/sk-canary1234567890abcdef"},
	})
	n := NewNodeRuntime(slog.Default(), driver, t.TempDir())
	raw, err := n.OnRPC(context.Background(), proto.RPCImageInspect, json.RawMessage(`{"image_ref":"repo/image:tag"}`))
	if err != nil {
		t.Fatal(err)
	}
	res, ok := raw.(proto.ImageInspectResult)
	if !ok {
		t.Fatalf("unexpected result type %T", raw)
	}
	encoded, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	body := string(encoded)
	for _, secret := range []string{
		"E1", "E2", "hf_entry_secret", "K1", "K2",
		"sk-canary1234567890abcdef", "ghp_SECRET123456", "QUERY_SECRET",
		"proxy_pass", "env_tok", "pem_secret",
	} {
		if strings.Contains(body, secret) {
			t.Errorf("rpcImageInspect leaked %q:\n%s", secret, body)
		}
	}
	if res.Env["LOG_LEVEL"] != "info" || res.Cmd[len(res.Cmd)-1] != "8000" {
		t.Errorf("rpcImageInspect lost benign fields: %+v", res)
	}
	if !reflect.DeepEqual(res.Volumes, []string{"--token", "/model", "/mnt/<redacted>"}) {
		t.Errorf("rpcImageInspect Volumes = %q, want per-element redaction without argv swallowing", res.Volumes)
	}
	if !reflect.DeepEqual(origEntry, entryCopy) || !reflect.DeepEqual(origCmd, cmdCopy) {
		t.Fatal("rpcImageInspect mutated runtime slices")
	}
}
