package seed

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
)

const qwen4HygonPatchHeredoc = "GPUWORKS_QWEN4_PATCH"

func qwen4BWSpec(t *testing.T, specName string) inferencecatalog.InferenceSpec {
	t.Helper()
	_, spec := catalogSpec(t, "qwen/qwen4-35b-a3b", specName)
	return spec
}

func resolveQwen4BWLaunch(t *testing.T, spec inferencecatalog.InferenceSpec) deploy.ResolvedLaunch {
	t.Helper()
	if spec.Placement == nil {
		t.Fatalf("%s has no placement resolver", spec.Name)
	}
	names := make([]string, 2)
	memories := make([]float64, 2)
	for i := range names {
		names[i] = "Hygon BW1000"
		memories[i] = 64
	}
	resolved, err := placement.Resolve(t.Context(), spec.Placement.Resolver, placement.GPU{
		Count: 2, Vendor: spec.GPUs.Vendor, Names: names, MemoriesGiB: memories, MinMemoryGiB: 64,
	})
	if err != nil {
		t.Fatalf("%s placement: %v", spec.Name, err)
	}
	if resolved.Reason != "" {
		t.Fatalf("%s placement rejected two BW cards: %s", spec.Name, resolved.Reason)
	}
	engine, err := deploy.SelectEngine(spec.Engine)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
		Engine:             engine,
		Image:              spec.Image,
		Entrypoint:         spec.Entrypoint,
		PreStartArgv:       spec.PreStartArgv,
		PreStartScript:     spec.PreStartScript,
		TemplateShmBytes:   spec.ShmBytes,
		PlacementVariables: resolved.Variables,
		APIContract:        spec.API,
		Params: deploy.Params{
			ModelPath: "/model", APIPort: 30000, NNodes: 1, RuntimeDriver: "docker",
			AssignedGPUs: 2, TensorParallel: 2, Vendor: accelerator.VendorHygon,
			TemplateArgs: spec.Args, TemplateEnv: spec.Env,
		},
	})
	if err != nil {
		t.Fatalf("%s launch: %v", spec.Name, err)
	}
	return launch
}

func qwen4BWPreStartPython(t *testing.T, script string) string {
	t.Helper()
	startMarker := "python3 - <<'" + qwen4HygonPatchHeredoc + "'\n"
	start := strings.Index(script, startMarker)
	if start < 0 {
		t.Fatalf("pre-start script has no %s heredoc", qwen4HygonPatchHeredoc)
	}
	start += len(startMarker)
	end := strings.Index(script[start:], "\n"+qwen4HygonPatchHeredoc)
	if end < 0 {
		t.Fatalf("pre-start script has no closing %s delimiter", qwen4HygonPatchHeredoc)
	}
	return script[start : start+end]
}

// TestQwen4HygonW8A8ProfilesKeepQSABoltopsOptIn proves the r3 W8A8 profiles
// keep the scoring optimization that the baked r3 patch gates on the
// environment variable. BF16 and FP8 remain unchanged.
func TestQwen4HygonW8A8ProfilesKeepQSABoltopsOptIn(t *testing.T) {
	for _, specName := range []string{
		"w8a8-sglang-hygon-bw-tp2",
		"w8a8-sglang-hygon-bw-tp2-mtp",
	} {
		spec := qwen4BWSpec(t, specName)
		if got := spec.Env["GPUWORKS_QSA_BOLTOPS_DECODE"]; got != "1" {
			t.Errorf("%s spec env GPUWORKS_QSA_BOLTOPS_DECODE = %q, want 1", specName, got)
		}
		launch := resolveQwen4BWLaunch(t, spec)
		if got := launch.Env["GPUWORKS_QSA_BOLTOPS_DECODE"]; got != "1" {
			t.Errorf("%s assembled launch env GPUWORKS_QSA_BOLTOPS_DECODE = %q, want 1", specName, got)
		}
	}
	for _, specName := range []string{
		"bf16-sglang-hygon-bw-tp2",
		"fp8-sglang-hygon-bw-tp2-128k",
	} {
		spec := qwen4BWSpec(t, specName)
		if _, present := spec.Env["GPUWORKS_QSA_BOLTOPS_DECODE"]; present {
			t.Errorf("%s must not set GPUWORKS_QSA_BOLTOPS_DECODE", specName)
		}
		launch := resolveQwen4BWLaunch(t, spec)
		if _, present := launch.Env["GPUWORKS_QSA_BOLTOPS_DECODE"]; present {
			t.Errorf("%s assembled launch unexpectedly sets GPUWORKS_QSA_BOLTOPS_DECODE", specName)
		}
	}
}

func qwen4BWPython(t *testing.T) string {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		if os.Getenv("GPUWORKS_TEST_STRICT") == "1" {
			t.Fatal(err)
		}
		t.Skip("python3 not available: Qwen4 Hygon pre-start patch harness cannot run")
	}
	return python
}

const qwen4R3QSAIndexer = `use_fast_topk = (
    q.is_cuda
    and self.block_topk == 512
    and not is_batch_invariant_mode_enabled()
    # (GPUWORKS_QSA_BOLTOPS_DECODE) The shortcut sets min_scored_len to
    # block_topk, and qsa_mqa_decode only tries Hygon's boltops kernel
    # at min_scored_len == 0. Opting out routes scoring to boltops and
    # selection to the generic qsa_fast_topk.
    and __import__("os").environ.get("GPUWORKS_QSA_BOLTOPS_DECODE") != "1"
)
`

const qwen4PristineQSAIndexer = `        use_fast_topk = (
            q.is_cuda
            and self.block_topk == 512
            and not is_batch_invariant_mode_enabled()
        )
`

const qwen4PristineMTPDraft = "            skip_hcu_qwen4_exp_draft_graphs = \"Qwen4ExpForCausalLMMTP\" in draft_archs\n"

// TestQwen4HygonR3QSAFastTopkPredicate checks the r3 predicate that the W8A8
// launch opt-in relies on: with the env var set, the fast-top-k shortcut must be
// disabled so decode scoring reaches Hygon's boltops kernel; unset keeps it.
func TestQwen4HygonR3QSAFastTopkPredicate(t *testing.T) {
	python := qwen4BWPython(t)
	expression := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(qwen4R3QSAIndexer), "use_fast_topk = "))
	for _, tc := range []struct {
		name string
		env  string
		want bool
	}{
		{name: "opt-in", env: "1", want: false},
		{name: "unset", env: "", want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			program := "q = type('Q', (), {'is_cuda': True})()\n" +
				"self = type('S', (), {'block_topk': 512})()\n" +
				"is_batch_invariant_mode_enabled = lambda: False\n" +
				"print(bool(" + expression + "))\n"
			cmd := exec.Command(python, "-c", program)
			cmd.Env = append(os.Environ(), "GPUWORKS_QSA_BOLTOPS_DECODE="+tc.env)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("evaluate r3 predicate: %v\n%s", err, output)
			}
			got := strings.TrimSpace(string(output))
			want := "False"
			if tc.want {
				want = "True"
			}
			if got != want {
				t.Errorf("evaluate r3 predicate with env %q = %s, want %s", tc.env, got, want)
			}
		})
	}
}

// TestQwen4HygonPreStartR3QSAAndMTPPaths exercises the scripts with a fake
// sglang package. For qsa_indexer.py the r3 marker is already present and
// contains the env predicate, so the script must leave it untouched. For the
// MTP profile eagle_worker_v2.py has the old anchor without the marker and must
// gain the draft-graph edit.
func TestQwen4HygonPreStartR3QSAAndMTPPaths(t *testing.T) {
	python := qwen4BWPython(t)
	for _, specName := range []string{
		"w8a8-sglang-hygon-bw-tp2",
		"w8a8-sglang-hygon-bw-tp2-mtp",
	} {
		t.Run(specName, func(t *testing.T) {
			spec := qwen4BWSpec(t, specName)
			script := qwen4BWPreStartPython(t, spec.PreStartScript)
			workspace := t.TempDir()
			fixtureParent := filepath.Join(workspace, "fixture")
			decoyParent := filepath.Join(workspace, "site-packages")
			root := qwen4BWRegularSGLangPackage(t, fixtureParent)
			decoy := qwen4BWRegularSGLangPackage(t, decoyParent)
			files := map[string]string{
				"srt/utils/hf_transformers/common.py":                                                  "GPUWORKS_QWEN4_MOE_ALIAS\n",
				"srt/model_executor/runner_backend_utils/breakable_cuda_graph/breakable_cuda_graph.py": "GPUWORKS_GRAPH_CALLABLE_SIGNATURE\n",
				"srt/layers/attention/qsa/sparse_attn.py":                                              "GPUWORKS_QSA_DECODE_LDS\n",
				"srt/layers/attention/qsa/mqa.py":                                                      "GPUWORKS_QSA_RELATIVE_FALLBACK\n",
				"srt/layers/attention/qsa/qsa_indexer.py":                                              qwen4R3QSAIndexer,
			}
			if specName == "w8a8-sglang-hygon-bw-tp2-mtp" {
				files["srt/utils/common.py"] = "GPUWORKS_TOKENSPEED_HELPER\n"
				files["srt/layers/attention/glm5_next/kpool/indexer.py"] = "GPUWORKS_KPOOL_CIRCULAR_IMPORT\n"
				files["srt/speculative/eagle_worker_v2.py"] = qwen4PristineMTPDraft + "        # GPUWORKS_MTP_QSA_PROFILE\n"
				files["srt/speculative/eagle_utils.py"] = "GPUWORKS_EAGLE_DEVICE_GLOBALS\n"
			}
			for rel, content := range files {
				qwen4BWWriteFile(t, filepath.Join(root, rel), content)
			}
			for rel, content := range files {
				qwen4BWWriteFile(t, filepath.Join(decoy, rel), content)
			}
			decoyQSA := filepath.Join(decoy, "srt/layers/attention/qsa/qsa_indexer.py")
			qwen4BWWriteFile(t, decoyQSA, qwen4PristineQSAIndexer)
			if matches := strings.Count(script, qwen4PristineQSAIndexer); matches != 1 {
				t.Fatalf("%s pre-start script contains the pristine QSA anchor %d times, want 1", specName, matches)
			}
			decoyQSAAnchor, err := os.ReadFile(decoyQSA)
			if err != nil {
				t.Fatal(err)
			}
			scriptPath := filepath.Join(t.TempDir(), "apply.py")
			qwen4BWWriteFile(t, scriptPath, script)
			env := qwen4BWIsolatedPythonEnv(t, workspace, fixtureParent+string(os.PathListSeparator)+decoyParent)
			probe := exec.Command(python, "-B", "-S", "-c", `import importlib.util; print(importlib.util.find_spec("sglang").submodule_search_locations[0])`)
			probe.Env = env
			resolved, err := probe.CombinedOutput()
			if err != nil {
				t.Fatalf("resolve fixture sglang root: %v\n%s", err, resolved)
			}
			if got := strings.TrimSpace(string(resolved)); got != root {
				t.Fatalf("python resolved sglang to %q, want fixture %q", got, root)
			}
			cmd := exec.Command(python, "-B", "-S", scriptPath)
			cmd.Env = env
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("pre-start script %s: %v\n%s", specName, err, output)
			}
			qsa, err := os.ReadFile(filepath.Join(root, "srt/layers/attention/qsa/qsa_indexer.py"))
			if err != nil {
				t.Fatal(err)
			}
			if string(qsa) != qwen4R3QSAIndexer {
				t.Errorf("%s changed the r3 qsa_indexer.py:\n%s", specName, qsa)
			}
			if !strings.Contains(string(output), "GPUWORKS_QSA_BOLTOPS_DECODE already applied") {
				t.Errorf("%s output did not report r3 QSA marker already applied:\n%s", specName, output)
			}
			if specName == "w8a8-sglang-hygon-bw-tp2-mtp" {
				worker, err := os.ReadFile(filepath.Join(root, "srt/speculative/eagle_worker_v2.py"))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(worker), "GPUWORKS_MTP_DRAFT_GRAPHS") || !strings.Contains(string(worker), "skip_hcu_qwen4_exp_draft_graphs = False") {
					t.Errorf("%s did not apply the MTP draft graph edit:\n%s", specName, worker)
				}
			}
			decoyBytes, err := os.ReadFile(decoyQSA)
			if err != nil {
				t.Fatal(err)
			}
			if string(decoyBytes) != string(decoyQSAAnchor) {
				t.Errorf("%s modified the decoy sglang package: %s", specName, decoyBytes)
			}
		})
	}
}

func qwen4BWRegularSGLangPackage(t *testing.T, root string) string {
	t.Helper()
	pkg := filepath.Join(root, "sglang")
	qwen4BWWriteFile(t, filepath.Join(pkg, "__init__.py"), "GPUWORKS_FAKE_SGLANG_PACKAGE = True\n")
	qwen4BWWriteFile(t, filepath.Join(pkg, "srt/__init__.py"), "")
	return pkg
}

func qwen4BWWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func qwen4BWIsolatedPythonEnv(t *testing.T, workspace, pythonPath string) []string {
	t.Helper()
	home := filepath.Join(workspace, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	env := make([]string, 0, len(os.Environ())+6)
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "PYTHONPATH", "PYTHONHOME", "PYTHONUSERBASE", "PYTHONNOUSERSITE", "VIRTUAL_ENV", "HOME":
			continue
		}
		env = append(env, entry)
	}
	return append(env,
		"PYTHONPATH="+pythonPath,
		"PYTHONNOUSERSITE=1",
		"HOME="+home,
	)
}
