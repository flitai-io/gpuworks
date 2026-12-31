package seed

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const minicpmO55ModelID = "openbmb/minicpm-o-5_5"

var minicpmO55AppleSpecs = []string{
	"q3-les-llama-omni-apple",
	"q3-llama-omni-apple",
	"q4km-llama-omni-apple",
	"q8-llama-omni-apple",
}

// TestMiniCPMO55AppleLaunchContracts verifies that every Apple Silicon profile
// uses the universal M1-M5 llama-omni host-env image with public mirrors, wires
// all five GGUF components (primary LLM + vision/audio/tts/token2wav), enables
// Metal GPU Token2Wav + low-latency duplex tuning, and declares both Chat and
// Realtime operations.
func TestMiniCPMO55AppleLaunchContracts(t *testing.T) {
	const wantImage = "gpuworks/gpuworks-runner:metal15.0-llama-omni2026.12.30-r3"
	wantSources := []string{
		"swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:metal15.0-llama-omni2026.12.30-r3",
		"quay.io/gpuworks/gpuworks-runner:metal15.0-llama-omni2026.12.30-r3",
	}

	for _, specName := range minicpmO55AppleSpecs {
		t.Run(specName, func(t *testing.T) {
			_, spec := catalogSpec(t, minicpmO55ModelID, specName)
			if spec.GPUs.Vendor != "apple" || spec.GPUs.Name != "" {
				t.Fatalf("gpus = %+v, want vendor=apple without chip exclusion (M1+)", spec.GPUs)
			}
			if spec.Engine != "callable" {
				t.Fatalf("engine = %q, want callable", spec.Engine)
			}
			if spec.Image != wantImage {
				t.Fatalf("image = %q, want %q", spec.Image, wantImage)
			}
			if !slices.Equal(spec.ImageSources, wantSources) {
				t.Fatalf("image_sources = %v, want %v", spec.ImageSources, wantSources)
			}
			if !slices.Equal(spec.Entrypoint, []string{"gpuworks-llama-omni"}) {
				t.Fatalf("entrypoint = %v, want [gpuworks-llama-omni]", spec.Entrypoint)
			}

			flag := func(name string) string {
				i := slices.Index(spec.Args, name)
				if i < 0 || i+1 >= len(spec.Args) {
					t.Fatalf("args lack %s: %v", name, spec.Args)
				}
				return spec.Args[i+1]
			}
			for name, want := range map[string]string{
				"--host":              "${GPUWORKS_API_HOST}",
				"--port":              "${GPUWORKS_API_PORT}",
				"--served-model-name": "${GPUWORKS_SERVED_MODEL_NAME}",
				"--vision-dir":        "/models/vision",
				"--audio-dir":         "/models/audio",
				"--tts-dir":           "/models/tts",
				"--token2wav-dir":     "/models/token2wav",
				"-ngl":                "99",
				"-fa":                 "on",
			} {
				if got := flag(name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			if slices.Contains(spec.Args, "-ctk") || slices.Contains(spec.Args, "-ctv") {
				t.Errorf("hybrid GDN model has only 10 full-attention KV layers (320 MiB at 16K in f16); omit -ctk/-ctv q8_0 to keep +5.9%% higher Metal decode throughput: %v", spec.Args)
			}

			mounts := map[string]string{}
			for _, c := range spec.Components {
				mounts[c.Name] = c.MountPath
			}
			for name, want := range map[string]string{
				"llm":       "/models/llm",
				"vision":    "/models/vision",
				"audio":     "/models/audio",
				"tts":       "/models/tts",
				"token2wav": "/models/token2wav",
			} {
				if mounts[name] != want {
					t.Errorf("component %s mount_path = %q, want %q", name, mounts[name], want)
				}
			}

			for k, want := range map[string]string{
				"OMNI_VOC_DEVICE":              "gpu:0",
				"OMNI_TTS_RETRY_FIRST":         "1",
				"OMNI_O5_EAGER_PCM":            "1",
				"OMNI_O5_AUDIO_GRACE_MS":       "120",
				"OMNI_O5_REQUIRE_PROMPT_CACHE": "1",
			} {
				if got := spec.Env[k]; got != want {
					t.Errorf("env[%s] = %q, want %q", k, got, want)
				}
			}

			if specName == "q3-les-llama-omni-apple" {
				if flag("--moe-slot-bank") != "256" || flag("--moe-decode-window") != "48" {
					t.Errorf("LES profile must configure --moe-slot-bank 256 --moe-decode-window 48")
				}
				if spec.Env["LLAMA_MOE_KEEP_DECODE"] != "1" || spec.Env["LLAMA_MOE_LOOKAHEAD_PREFETCH"] != "1" {
					t.Errorf("LES profile missing decode cache / lookahead prefetch env vars: %v", spec.Env)
				}
			}

			if spec.API == nil || spec.API.HealthEndpoint != "/health" {
				t.Fatalf("health_endpoint = %+v, want /health", spec.API)
			}
			ops := map[string]string{}
			for _, op := range spec.API.Operations {
				ops[op.Type] = op.Endpoint + ":" + op.Mode
			}
			if ops["openai.chat"] != "/v1/chat/completions:stream" {
				t.Errorf("openai.chat = %q, want /v1/chat/completions:stream", ops["openai.chat"])
			}
			if ops["openai.realtime"] != "/v1/realtime:realtime" {
				t.Errorf("openai.realtime = %q, want /v1/realtime:realtime", ops["openai.realtime"])
			}
		})
	}
}

// TestMiniCPMO55ApplePlacementMatrix checks admission and context sizing across
// Apple Silicon unified-memory tiers (Metal working set = 2/3 up to 32 GB, 3/4
// above 32 GB), ensuring M1 16 GB through M4 Max 128 GB pick the right tiers.
func TestMiniCPMO55ApplePlacementMatrix(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "apple.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	paths, err := json.Marshal([]proto.PathUsage{{Kind: "models", AvailableBytes: 2 << 40}})
	if err != nil {
		t.Fatal(err)
	}

	type check struct {
		mac     string
		chip    string
		mib     int64
		fits    bool
		wantCtx string
	}
	cases := map[string][]check{
		"q3-les-llama-omni-apple": {
			{mac: "8 GB M1 (5.3 GiB working set)", chip: "M1", mib: 5461, fits: false},
			{mac: "16 GB M1 (10.67 GiB working set)", chip: "M1", mib: 10922, fits: true, wantCtx: "8192"},
			{mac: "24 GB M2 (16 GiB working set)", chip: "M2", mib: 16384, fits: true, wantCtx: "16384"},
			{mac: "64 GB M1 Max (48 GiB working set)", chip: "M1 Max", mib: 49152, fits: true, wantCtx: "16384"},
		},
		"q3-llama-omni-apple": {
			{mac: "24 GB M4 (16 GiB working set)", chip: "M4", mib: 16384, fits: false},
			{mac: "32 GB M1 Max (21.33 GiB working set)", chip: "M1 Max", mib: 21845, fits: true, wantCtx: "8192"},
			{mac: "36 GB M3 Pro (27 GiB working set)", chip: "M3 Pro", mib: 27648, fits: true, wantCtx: "16384"},
			{mac: "128 GB M4 Max (96 GiB working set)", chip: "M4 Max", mib: 98304, fits: true, wantCtx: "16384"},
		},
		"q4km-llama-omni-apple": {
			{mac: "32 GB M1 Max (21.33 GiB working set)", chip: "M1 Max", mib: 21845, fits: false},
			{mac: "36 GB M3 Pro (27 GiB working set)", chip: "M3 Pro", mib: 27648, fits: true, wantCtx: "8192"},
			{mac: "48 GB M4 Pro (36 GiB working set)", chip: "M4 Pro", mib: 36864, fits: true, wantCtx: "16384"},
			{mac: "128 GB M4 Max (96 GiB working set)", chip: "M4 Max", mib: 98304, fits: true, wantCtx: "16384"},
		},
		"q8-llama-omni-apple": {
			{mac: "48 GB M4 Pro (36 GiB working set)", chip: "M4 Pro", mib: 36864, fits: false},
			{mac: "64 GB M1 Max (48 GiB working set)", chip: "M1 Max", mib: 49152, fits: true},
			{mac: "128 GB M4 Max (96 GiB working set)", chip: "M4 Max", mib: 98304, fits: true},
		},
	}

	for specName, checks := range cases {
		model, spec := catalogSpec(t, minicpmO55ModelID, specName)
		meta, err := json.Marshal(model.ModelConfig)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range checks {
			t.Run(specName+"/"+tc.mac, func(t *testing.T) {
				gpu := store.GPU{Index: 0, Name: tc.chip, Vendor: "apple", MemoryTotal: tc.mib << 20}
				node := &store.Node{UUID: "mac-node", GPUVendor: "apple", GPUs: []store.GPU{gpu}, PathUsage: string(paths)}
				materialized, err := deploy.Materialize(deploy.MaterializeInput{
					Engine: spec.Engine, TemplateArgs: spec.Args,
					Cards: []deploy.CardFacts{{Name: gpu.Name, MemoryTotalBytes: gpu.MemoryTotal}},
				})
				if err != nil {
					t.Fatal(err)
				}
				out := (planning.Input{
					Model:              &store.Model{Name: model.ModelID, Meta: string(meta), WeightBytes: spec.WeightBytes},
					Node:               node,
					Engine:             spec.Engine,
					Quick:              materialized.Quick,
					GPUIndexes:         []int{0},
					RuntimeWeightBytes: spec.RuntimeWeightBytes,
					PlacementResolver:  spec.Placement.Resolver,
				}).Evaluate(st)
				if out.Result.OK != tc.fits || out.PlacementError != nil {
					t.Fatalf("admitted=%v, want %v, result=%+v, placement error=%v", out.Result.OK, tc.fits, out.Result, out.PlacementError)
				}
				if !tc.fits {
					if !slices.ContainsFunc(out.Result.Explain.Rejected, func(r scheduler.Rejected) bool {
						return r.Reason.Code == "placement_rejected" || r.Reason.Code == scheduler.ReasonNoFit
					}) {
						t.Fatalf("expected placement/capacity refusal: %+v", out.Result)
					}
					return
				}
				if tc.wantCtx != "" {
					if got := fmt.Sprint(out.Placement.Variables["OMNI_CONTEXT"]); got != tc.wantCtx {
						t.Fatalf("OMNI_CONTEXT = %q, want %q", got, tc.wantCtx)
					}
				}
			})
		}
	}
}
