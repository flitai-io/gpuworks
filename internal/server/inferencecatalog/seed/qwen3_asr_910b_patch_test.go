package seed

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestQwen3ASR910BPatchRunsEager(t *testing.T) {
	catalog, err := Catalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range catalog.Models {
		if model.ModelID != "qwen/qwen3-asr-1.7b" {
			continue
		}
		var a3Args []string
		for _, spec := range model.Specs {
			if spec.Name == "bf16-vllm-ascend-a3-2b6b20ba" {
				a3Args = spec.Args
			}
		}
		if !slices.Equal(a3Args, []string{"--dtype", "bfloat16"}) {
			t.Fatalf("unexpected A3 arguments: %v", a3Args)
		}
		for _, spec := range model.Specs {
			if spec.Name == "bf16-vllm-ascend-2b6b20ba" {
				if spec.Image != "gpuworks/gpuworks-runner:cann9.2-910b-vllm0.32.0rc1-r1" {
					t.Fatalf("unexpected default 910B vLLM image: %s", spec.Image)
				}
				if !slices.Equal(spec.Args, append(slices.Clone(a3Args), "--enforce-eager")) {
					t.Fatalf("patched 910B audio encoder requires --enforce-eager for transcription: %v", spec.Args)
				}
				// Failing prepare.py must abort pre_start_script instead of launching unpatched vLLM.
				binDir := t.TempDir()
				fakePython := filepath.Join(binDir, "python3")
				if err := os.WriteFile(fakePython, []byte("#!/bin/sh\nexit 17\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command("sh", "-c", spec.PreStartScript+"\necho UNPATCHED_LAUNCH")
				cmd.Env = []string{"PATH=" + binDir + ":/usr/bin:/bin"}
				out, err := cmd.CombinedOutput()
				if err == nil || strings.Contains(string(out), "UNPATCHED_LAUNCH") {
					t.Fatalf("pre_start_script did not abort when prepare.py failed: err=%v out=%q", err, out)
				}
				return
			}
		}
	}
	t.Fatal("missing Qwen3-ASR 910B vLLM profile")
}

func TestQwen3ASR910BPatch(t *testing.T) {
	require := func(t *testing.T, reason string) {
		t.Helper()
		if os.Getenv("GPUWORKS_TEST_STRICT") == "1" {
			t.Fatal(reason)
		}
		t.Skip(reason)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		require(t, "python3 is required for the Qwen3-ASR patch tests")
	}
	const harness = "testdata/qwen3-asr-910b/harness.py"
	run := func(t *testing.T, name string) {
		t.Helper()
		output, err := exec.Command(python, "-B", harness, "PatchTests."+name, "-v").CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, output)
		}
	}
	t.Run("archive_and_worker", func(t *testing.T) {
		if _, err := exec.LookPath("patch"); err != nil {
			require(t, "GNU patch is required to rebuild the Qwen3-ASR catalog asset")
		}
		run(t, "test_archive_and_worker")
	})
	t.Run("convolution", func(t *testing.T) {
		check := exec.Command(python, "-c", "import importlib.util, sys; sys.exit(42 if importlib.util.find_spec('torch') is None else 0)")
		if output, err := check.CombinedOutput(); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 42 {
				require(t, "PyTorch is required for the Qwen3-ASR convolution comparison")
			}
			t.Fatalf("check PyTorch availability: %v\n%s", err, output)
		}
		run(t, "test_convolution")
	})
}
