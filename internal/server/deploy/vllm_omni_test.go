package deploy

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestVLLMOmniLaunchStatesNoGPUMemoryShare(t *testing.T) {
	command, err := ResolveEffectiveCommand(ContainerOverrides{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name         string
		templateArgs []string
		extraArgs    []string
		omni         bool
	}{
		{name: "plain vLLM keeps the dictionary share", templateArgs: []string{"--trust-remote-code"}},
		{name: "template --omni", templateArgs: []string{"--omni", "--trust-remote-code"}, omni: true},
		{name: "user --omni", extraArgs: []string{"--omni"}, omni: true},
		{name: "--omni as a value is not the switch", templateArgs: []string{"--served-model-name", "omni"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			// An omni launch keeps stage-specific memory shares and context
			// lengths even on a release accepting the plain-vLLM defaults.
			out, err := Materialize(MaterializeInput{Engine: EngineVLLM, Command: &command, TemplateArgs: test.templateArgs, ExtraArgs: test.extraArgs, EngineVersion: "0.30.0"})
			if err != nil {
				t.Fatal(err)
			}
			launch := BuildVLLM(Params{ModelPath: "/model", APIPort: 30000, TensorParallel: 1, Quick: out.Quick, TemplateArgs: test.templateArgs, ExtraArgs: test.extraArgs})
			emitted := slices.Contains(launch.Argv, "--gpu-memory-utilization")
			if test.omni {
				if out.Quick.GPUMemUtil != 0 || emitted || !reflect.DeepEqual(out.EngineDecidesParamKeys, []string{"gpu_memory_utilization", "max_model_len"}) {
					t.Fatalf("omni launch quick=%v engine decides=%v argv=%v", out.Quick.GPUMemUtil, out.EngineDecidesParamKeys, launch.Argv)
				}
				return
			}
			if out.Quick.GPUMemUtil != 0.9 || !emitted || len(out.EngineDecidesParamKeys) != 0 {
				t.Fatalf("plain launch quick=%v engine decides=%v argv=%v", out.Quick.GPUMemUtil, out.EngineDecidesParamKeys, launch.Argv)
			}
		})
	}
	// Admission still charges the unstated share (planning falls back to it).
	if DefaultGPUMemUtil(EngineVLLM) != 0.9 {
		t.Fatalf("default share=%v", DefaultGPUMemUtil(EngineVLLM))
	}
}

// The share is only left unstated: a deployer or template that states one on
// an omni launch gets it, wherever it was written.
func TestVLLMOmniLaunchKeepsAStatedGPUMemoryShare(t *testing.T) {
	command, err := ResolveEffectiveCommand(ContainerOverrides{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		input MaterializeInput
	}{
		{name: "quick", input: MaterializeInput{Raw: map[string]any{"gpu_memory_utilization": 0.5}}},
		{name: "extra args", input: MaterializeInput{ExtraArgs: []string{"--gpu-memory-utilization", "0.5"}}},
		{name: "template args", input: MaterializeInput{TemplateArgs: []string{"--omni", "--gpu-memory-utilization", "0.5"}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := test.input
			input.Engine, input.Command = EngineVLLM, &command
			if len(input.TemplateArgs) == 0 {
				input.TemplateArgs = []string{"--omni"}
			}
			out, err := Materialize(input)
			if err != nil {
				t.Fatal(err)
			}
			if out.Quick.GPUMemUtil != 0.5 {
				t.Fatalf("stated share = %v, want 0.5", out.Quick.GPUMemUtil)
			}
		})
	}
}

func TestVLLMOmniSingleGPUDefaultTP(t *testing.T) {
	const omni034 = "gpuworks/gpuworks-runner:cuda13.0-vllm-omni0.34.0-r1"
	omni := []string{"--omni"}
	for _, test := range []struct {
		name         string
		image        string
		templateArgs []string
		extraArgs    []string
		gpus         int
		wantTP       int
		wantError    string
	}{
		{name: "Voxtral on Omni 0.34 uses stage defaults", image: omni034, templateArgs: omni, gpus: 1},
		{name: "user enabled Omni", image: omni034, extraArgs: omni, gpus: 1},
		{name: "Voxtral pinned Omni 0.30", image: "gpuworks/gpuworks-runner:cuda13.0-vllm-omni0.30.0-r4", templateArgs: omni, gpus: 1, wantTP: 1},
		{name: "Omni inherited by PPU 0.23", image: "gpuworks/gpuworks-runner:hggc13.0-vllm0.23.0-r2", templateArgs: omni, gpus: 1, wantTP: 1},
		{name: "ordinary vLLM on the Omni image", image: omni034, gpus: 1, wantTP: 1},
		{name: "explicit TP", image: omni034, templateArgs: omni, extraArgs: []string{"--tensor-parallel-size", "1"}, gpus: 1, wantTP: 1},
		{name: "multiple GPUs", image: omni034, templateArgs: omni, gpus: 2, wantTP: 2},
		{name: "diffusion topology still validated", image: omni034, templateArgs: []string{"--omni", "--usp", "2"}, gpus: 1, wantError: "requires 2 GPUs"},
	} {
		t.Run(test.name, func(t *testing.T) {
			launch, err := ResolveLaunch(ResolveLaunchInput{
				Engine: vLLMEngine{}, Image: test.image,
				Params: Params{
					APIPort: 30000, AssignedGPUs: test.gpus, TensorParallel: test.gpus,
					TemplateArgs: test.templateArgs, ExtraArgs: test.extraArgs,
				},
			})
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("error = %v, want %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			args := launchArguments(launch)
			tp, set, symbolic, err := topologyInteger(args, vllmTensorParallelFlags...)
			if err != nil || symbolic || set != (test.wantTP > 0) || tp != test.wantTP {
				t.Fatalf("argv = %v, want TP %d (0 means omitted), got %d, set %v, symbolic %v, err %v", args, test.wantTP, tp, set, symbolic, err)
			}
			if slices.Contains(args, "--omni") != (isVLLMOmniLaunch(test.templateArgs) || isVLLMOmniLaunch(test.extraArgs)) {
				t.Fatalf("unexpected --omni in argv %v", args)
			}
		})
	}
}

func TestVLLMOmniGlobalSleep(t *testing.T) {
	roles := func(leader, worker string) string {
		return "case \"${GPUWORKS_HEADLESS}\" in\n" +
			"  0) exec vllm serve /model " + leader + " ;;\n" +
			"  1) exec vllm serve /model --headless " + worker + " ;;\nesac"
	}
	for _, tc := range []struct {
		name, version string
		args          []string
		sleepable     bool
		manual        string
		reject        bool
	}{
		{name: "sleepable deployment", version: "0.34.0", args: []string{"--omni"}, sleepable: true, reject: true},
		{name: "later Omni release", version: "0.35.0", args: []string{"--omni"}, sleepable: true, reject: true},
		{name: "release below the floor", version: "0.33.9", args: []string{"--omni"}, sleepable: true},
		{name: "explicit sleep flag", version: "0.34.0", args: []string{"--omni", "--enable-sleep-mode"}, reject: true},
		{name: "manual invocation", version: "0.34.0", manual: "exec vllm serve /model --omni --enable-sleep-mode --port 30000", reject: true},
		{name: "manual argv", version: "0.34.0", manual: `["vllm","serve","/model","--omni","--enable-sleep-mode"]`, reject: true},
		{name: "only worker enables global sleep", version: "0.34.0", manual: roles("--omni", "--omni --enable-sleep-mode"), reject: true},
		{name: "sleepable with Omni leader", version: "0.34.0", manual: roles("--omni", ""), sleepable: true, reject: true},
		{name: "sleep belongs to plain vLLM only", version: "0.34.0", manual: roles("--omni --enable-sleep-mode=false", "--enable-sleep-mode")},
		{name: "sleep outside engine commands", version: "0.34.0", manual: `# exec vllm serve /model --omni --enable-sleep-mode
echo --omni --enable-sleep-mode
cat <<EOF
exec vllm serve /model --omni --enable-sleep-mode
EOF
` + roles("--omni", "--omni")},
		{name: "manual command owns flags", version: "0.34.0", args: []string{"--omni", "--enable-sleep-mode"}, manual: "echo --omni; exec vllm serve /model --port 30000"},
		{name: "sleep token is a flag value", version: "0.34.0", manual: "exec vllm serve /model --omni --allowed-local-media-path --enable-sleep-mode --port 30000"},
		{name: "sleep disabled", version: "0.34.0", args: []string{"--omni", "--enable-sleep-mode=false"}},
		{name: "older Omni release", version: "0.30.0", args: []string{"--omni"}, sleepable: true},
		{name: "ordinary vLLM", version: "0.34.0", sleepable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := ResolveLaunchInput{
				Engine: vLLMEngine{}, Image: "registry.example/runner:custom",
				Params: Params{AssignedGPUs: 1, APIPort: 30000, TemplateArgs: tc.args, Sleepable: tc.sleepable, ImageCapabilities: ImageCapabilities{EngineVersion: tc.version}},
			}
			if tc.manual != "" {
				input.ContainerOverrides = ContainerOverrides{CommandMode: "manual", CmdDisplay: tc.manual}
			}
			_, resolvedErr := ResolveLaunch(input)
			for phase, err := range map[string]error{"before placement": ValidateOmniSleep(input), "assembled": resolvedErr} {
				if tc.reject {
					var product *messages.ProductError
					if !errors.As(err, &product) || product.Code() != messages.ErrorVLLMOmniGlobalSleep {
						t.Fatalf("%s: want Omni sleep refusal, got %v", phase, err)
					}
				} else if err != nil {
					t.Fatalf("%s: %v", phase, err)
				}
			}
		})
	}
}

func TestVLLMOmniTopologyCountsDiffusionParallelDegrees(t *testing.T) {
	for _, test := range []struct {
		name     string
		assigned int
		args     []string
		wantErr  string
	}{
		{name: "TP2 x Ulysses2 on four GPUs", assigned: 4, args: []string{"--omni", "--tensor-parallel-size", "2", "--usp", "2"}},
		{name: "Ulysses4 with TP1 on four GPUs", assigned: 4, args: []string{"--omni", "--tensor-parallel-size", "1", "--ulysses-degree=4"}},
		{name: "ring and CFG degrees multiply in", assigned: 8, args: []string{"--omni", "--tensor-parallel-size", "2", "--ring", "2", "--cfg-parallel-size", "2"}},
		{name: "HSDP and VAE patch parallel take no GPUs of their own", assigned: 2, args: []string{"--omni", "--tensor-parallel-size", "2", "--use-hsdp", "--vae-patch-parallel-size", "2"}},
		{name: "a world short of GPUs is refused", assigned: 2, args: []string{"--omni", "--tensor-parallel-size", "2", "--usp", "2"}, wantErr: "diffusion sequence/CFG parallel 2 requires 4 GPUs, but placement assigned 2"},
		{name: "without --omni the degrees are not vLLM's", assigned: 2, args: []string{"--tensor-parallel-size", "2", "--usp", "2"}},
		{name: "a symbolic degree waits for the expanded launch", assigned: 4, args: []string{"--omni", "--tensor-parallel-size", "2", "--usp", "${SP}"}},
		{name: "a degree below one is refused", assigned: 2, args: []string{"--omni", "--tensor-parallel-size", "2", "--usp", "0"}, wantErr: "--usp requires a positive integer"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := (vLLMEngine{}).ValidateTopology(ResolvedLaunch{Argv: test.args}, Params{AssignedGPUs: test.assigned})
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("error=%v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestVLLMOmniImageFindingsFollowFinalCommand(t *testing.T) {
	const plain = "gpuworks/gpuworks-runner:cuda13.0-vllm0.30.0-r4"
	omni := ResolvedLaunch{CommandMode: "engine", Entrypoint: []string{"vllm", "serve", "/model"}, Argv: []string{"--omni"}}
	for _, tc := range []struct {
		name    string
		image   string
		support *bool
		command ResolvedLaunch
		want    string
	}{
		{"plain image", plain, new(false), omni, "VLLM_OMNI_MISSING"},
		{"compatible image", "gpuworks/gpuworks-runner:cuda13.0-vllm-omni0.30.0-r4", new(true), omni, ""},
		{"bundled Omni", "gpuworks/gpuworks-runner:hggc13.0-vllm0.23.0-r2", new(true), omni, ""},
		{"private image same tag", "private.example/runner:cuda13.0-vllm0.30.0-r4", nil, omni, "VLLM_OMNI_UNVERIFIED"},
		{"no switch", plain, new(false), ResolvedLaunch{CommandMode: "engine", Entrypoint: []string{"vllm", "serve", "/model"}}, ""},
		{"explicit image entrypoint", plain, new(false), ResolvedLaunch{CommandMode: "image-entry", Entrypoint: []string{"vllm", "serve"}, Argv: []string{"/model", "--omni"}}, "VLLM_OMNI_MISSING"},
		{"unrelated program", plain, new(false), ResolvedLaunch{CommandMode: "engine", Entrypoint: []string{"helper"}, Argv: []string{"--omni"}}, ""},
		{"override drops switch", plain, new(false), ResolvedLaunch{CommandMode: "manual", Entrypoint: []string{"/bin/sh"}, Argv: []string{"-c", "echo --omni; exec vllm serve /model"}}, ""},
		{"override enables switch", plain, new(false), ResolvedLaunch{CommandMode: "manual", Entrypoint: []string{"/bin/sh"}, Argv: []string{"-c", "exec vllm serve /model --omni"}}, "VLLM_OMNI_MISSING"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (vLLMEngine{}).ImageWarnings(tc.command, tc.image, func(string) *bool { return tc.support })
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("unexpected Omni finding: %v", got)
				}
			} else if len(got) != 1 || got[0].Code != tc.want || got[0].Params["image"] != tc.image {
				t.Fatalf("got %v, want %s for %s", got, tc.want, tc.image)
			}
		})
	}
}
