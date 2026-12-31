package deploy_test

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/seed"
)

func TestMagi2SpecsResolveOneClickDiffusionLaunch(t *testing.T) {
	catalog, err := seed.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, model := range catalog.Models {
		if model.ModelID != "sand-ai/magi-2" {
			continue
		}
		for _, spec := range model.Specs {
			found++
			t.Run(spec.Name, func(t *testing.T) {
				engine, err := deploy.SelectEngine(spec.Engine)
				if err != nil {
					t.Fatal(err)
				}
				gpus := 2
				if spec.GPUs.Vendor == "ppu" {
					gpus = 8
				}
				gpuStr := "2"
				if gpus == 8 {
					gpuStr = "8"
				}
				launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
					Engine:              engine,
					Image:               spec.Image,
					Entrypoint:          spec.Entrypoint,
					PreStartScript:      spec.PreStartScript,
					ComponentModelMount: "/models/MAGI-2-Base",
					PlacementVariables: map[string]any{
						"GPU_COUNT": gpus,
						"TP_SIZE":   1,
						"SP_DEGREE": gpus,
					},
					Params: deploy.Params{
						ModelPath:      "/models/MAGI-2-Base",
						ServedName:     "MAGI-2",
						APIPort:        30001,
						AssignedGPUs:   gpus,
						TensorParallel: 1,
						TemplateArgs:   spec.Args,
						TemplateEnv:    spec.Env,
					},
				})
				if err != nil {
					t.Fatalf("ResolveLaunch(%s) failed: %v", spec.Name, err)
				}
				argv := append(append([]string(nil), launch.Entrypoint...), launch.Argv...)
				for _, pair := range [][2]string{
					{"--model-type", "diffusion"},
					{"--pipeline-class-name", "Magi2BasePipeline"},
					{"--num-gpus", gpuStr},
					{"--tp-size", "1"},
					{"--ulysses-degree", gpuStr},
					{"--model-path", "/models/MAGI-2-Base"},
				} {
					idx := slices.Index(argv, pair[0])
					if idx < 0 || idx+1 >= len(argv) || argv[idx+1] != pair[1] {
						t.Errorf("argv missing %s %s: %q", pair[0], pair[1], argv)
					}
				}
				if launch.PreStartScript == "" {
					t.Errorf("spec %s missing pre_start_script for workspace assembly", spec.Name)
				}
			})
		}
	}
	if found < 6 {
		t.Fatalf("expected at least 6 sand-ai/magi-2 specs, found %d", found)
	}
}

func TestMiniCPMO55SpecsResolveOneClickLaunch(t *testing.T) {
	catalog, err := seed.Catalog()
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, model := range catalog.Models {
		if model.ModelID != "openbmb/minicpm-o-5_5" {
			continue
		}
		for _, spec := range model.Specs {
			found++
			t.Run(spec.Name, func(t *testing.T) {
				engine, err := deploy.SelectEngine(spec.Engine)
				if err != nil {
					t.Fatal(err)
				}
				gpus := 1
				tp := 1
				switch spec.Name {
				case "bf16-vllm-ascend-910b-4x":
					gpus, tp = 4, 4
				case "bf16-vllm-hygon-k100-2x",
					"bf16-vllm-ppu-810e-tp2-throughput",
					"int8-vllm-ppu-810e-tp2-throughput":
					gpus, tp = 2, 2
				case "int8-vllm-ppu-810e-tp1-dp2-throughput":
					gpus, tp = 2, 1
				}
				vars := map[string]any{"GPU_COUNT": gpus}
				if spec.Engine == "vllm" {
					vars["TP_SIZE"] = tp
				}
				if spec.GPUs.Vendor == "apple" {
					vars["OMNI_CONTEXT"] = 16384
				}
				launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
					Engine:             engine,
					Image:              spec.Image,
					Entrypoint:         spec.Entrypoint,
					PreStartScript:     spec.PreStartScript,
					PreStartArgv:       spec.PreStartArgv,
					PlacementVariables: vars,
					Params: deploy.Params{
						ModelPath:      "/model",
						ServedName:     "MiniCPM-o-5_5",
						APIPort:        30001,
						AssignedGPUs:   gpus,
						TensorParallel: gpus,
						TemplateArgs:   spec.Args,
						TemplateEnv:    spec.Env,
					},
				})
				if err != nil {
					t.Fatalf("ResolveLaunch(%s) failed: %v", spec.Name, err)
				}
				argv := append(append([]string(nil), launch.Entrypoint...), launch.Argv...)
				if spec.Engine == "callable" {
					if !slices.Contains(argv, "--port") || !slices.Contains(argv, "30001") {
						t.Errorf("callable realtime spec missing expanded --port 30001: %q", argv)
					}
				} else {
					if !slices.Contains(argv, "--trust-remote-code") {
						t.Errorf("vllm spec missing --trust-remote-code: %q", argv)
					}
					if launch.PreStartScript == "" && len(launch.PreStartArgv) == 0 {
						t.Errorf("vllm spec missing pre_start_script/pre_start_argv: %s", spec.Name)
					}
				}
			})
		}
	}
	if found < 10 {
		t.Fatalf("expected at least 10 openbmb/minicpm-o-5_5 specs, found %d", found)
	}
}
