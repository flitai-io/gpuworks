package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func oamGPU(nnodes, count, tp, pp, dp int, memGiB float64, automatic bool) placement.GPU {
	return placement.GPU{
		Count:            count,
		NNodes:           nnodes,
		Vendor:           accelerator.VendorKunlunxin,
		MinMemoryGiB:     memGiB,
		TensorParallel:   tp,
		PipelineParallel: pp,
		DataParallel:     dp,
		Automatic:        automatic,
	}
}

func renderFlashNextTP8Catalog(t *testing.T, recipeDir string) string {
	t.Helper()
	outDir := t.TempDir()
	manifestRaw, err := os.ReadFile(filepath.Join(recipeDir, "manifest.yaml"))
	if err != nil {
		t.Fatalf("read manifest.yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "manifest.yaml"), manifestRaw, 0o600); err != nil {
		t.Fatalf("write manifest.yaml: %v", err)
	}
	modelRaw, err := os.ReadFile(filepath.Join(recipeDir, "model.yaml"))
	if err != nil {
		t.Fatalf("read model.yaml: %v", err)
	}
	template := string(modelRaw)
	if count := strings.Count(template, "@RUNNER@"); count != 1 {
		t.Fatalf("kunlun-flash-next-tp8/model.yaml @RUNNER@ count = %d, want 1", count)
	}
	pinnedRef := `"registry.example.invalid/gpuworks/flash-next@sha256:` + strings.Repeat("a", 64) + `"`
	rendered := strings.Replace(template, "@RUNNER@", pinnedRef, 1)
	modelDir := filepath.Join(outDir, "models", "qwen", "qwen3.8-flash-next")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatalf("mkdir model dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(modelDir, "model.yaml"), []byte(rendered), 0o600); err != nil {
		t.Fatalf("write rendered model.yaml: %v", err)
	}
	return outDir
}

func oamFlagValue(argv []string, flag string) (string, bool) {
	for i := 0; i < len(argv); i++ {
		if argv[i] == flag && i+1 < len(argv) {
			return argv[i+1], true
		}
		if strings.HasPrefix(argv[i], flag+"=") {
			return strings.TrimPrefix(argv[i], flag+"="), true
		}
	}
	return "", false
}

func TestKunlunOAMOptionalPackagesImportAndResolve(t *testing.T) {
	const (
		vllmR4Image   = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r4"
		vllmR3Image   = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r3"
		vllmR2Image   = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r2"
		vllmR1Image   = "gpuworks/gpuworks-runner:xre5.0.21.46-vllm0.25.1-r1"
		sglangR2Image = "swr.cn-southwest-2.myhuaweicloud.com/gpuworks/gpuworks-runner:xre5.49.0.0-sglang0.5.22-r2"
	)
	boolPtr := func(v bool) *bool { return &v }
	type specExpectation struct {
		accept              []placement.GPU
		reject              []placement.GPU
		wantShmBytes        int64
		wantImage           string
		wantEnv             map[string]string
		forbidEnv           []string
		wantArgs            []string
		forbidArgs          []string
		wantRequireSpecName *bool
	}
	packages := []struct {
		dir       string
		rendered  bool
		models    int
		specs     int
		specCases map[string]specExpectation
	}{
		{
			dir:    "kunlun-oam-qwen06",
			models: 1,
			specs:  3,
			specCases: map[string]specExpectation{
				"bf16-vllm-kunlun-oam-qwen06-single-host": {
					wantImage: vllmR3Image,
					forbidEnv: []string{"ENABLE_KUNLUN_PERF_PATCHES"},
					accept: []placement.GPU{
						oamGPU(1, 2, 2, 1, 1, 96, false),
						oamGPU(1, 4, 0, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 1, 1, 1, 1, 96, false),
						oamGPU(2, 2, 4, 1, 1, 96, false),
						oamGPU(1, 2, 2, 1, 1, 48, false),
						oamGPU(1, 2, 2, 1, 2, 96, false),
					},
				},
				"bf16-vllm-kunlun-oam-qwen06-two-host": {
					wantImage: vllmR3Image,
					forbidEnv: []string{"ENABLE_KUNLUN_PERF_PATCHES"},
					accept: []placement.GPU{
						oamGPU(2, 1, 2, 1, 1, 96, false),
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(2, 8, 8, 2, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 2, 2, 1, 1, 96, false),
						oamGPU(2, 3, 6, 1, 1, 96, false),
						oamGPU(2, 8, 16, 1, 1, 96, false),
						oamGPU(2, 4, 8, 1, 1, 48, false),
					},
				},
				"bf16-vllm-kunlun-oam-qwen06-single-card": {
					wantImage: vllmR3Image,
					forbidEnv: []string{"ENABLE_KUNLUN_PERF_PATCHES"},
					accept: []placement.GPU{
						oamGPU(1, 1, 1, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 1, 1, 1, 1, 48, false),
						oamGPU(1, 2, 2, 1, 1, 96, false),
						oamGPU(2, 1, 2, 1, 1, 96, false),
					},
				},
			},
		},
		{
			dir:    "kunlun-oam-trial",
			models: 1,
			specs:  3,
			specCases: map[string]specExpectation{
				"bf16-vllm-kunlun-oam-parallel-trial": {
					wantImage: vllmR4Image,
					wantEnv: map[string]string{
						"ENABLE_KUNLUN_PERF_PATCHES": "1",
						"KL_OPT_KL_LINEAR":           "1",
						"KL_OPT_KL_LMHEAD":           "1",
						"KL_OPT_FUSED_SNR":           "1",
						"KL_OPT_DIRECT_RMS_GATED":    "1",
						"KL_OPT_PACKED_GDN":          "1",
						"KL_OPT_FAST_EXP":            "1",
						"KL_OPT_MTP_VERIFIER":        "0",
						"BKCL_SKIP_STREAM_SYNC":      "0",
					},
					accept: []placement.GPU{
						oamGPU(1, 1, 1, 1, 1, 96, true),
						oamGPU(1, 1, 0, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 1, 96, false),
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(2, 8, 8, 2, 1, 96, false),
					},
					reject: []placement.GPU{
						// Automatic single-card with TP=0 must be rejected to preserve multi-card selection.
						oamGPU(1, 1, 0, 1, 1, 96, true),
						oamGPU(1, 3, 3, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 1, 48, false),
						oamGPU(1, 8, 8, 1, 2, 96, false),
					},
				},
				"bf16-vllm-kunlun-oam-parallel-debug32": {
					wantImage: vllmR4Image,
					forbidEnv: []string{"ENABLE_KUNLUN_PERF_PATCHES"},
					accept: []placement.GPU{
						oamGPU(1, 1, 0, 1, 1, 96, true),
						oamGPU(1, 4, 4, 1, 1, 96, false),
						oamGPU(2, 2, 4, 1, 1, 96, false),
						oamGPU(2, 4, 4, 2, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 3, 3, 1, 1, 96, false),
						oamGPU(2, 8, 16, 1, 1, 96, false),
						oamGPU(1, 1, 1, 1, 1, 48, false),
					},
				},
				"bf16-vllm-kunlun-oam-qwen27-single-card": {
					wantImage: vllmR1Image,
					forbidEnv: []string{"ENABLE_KUNLUN_PERF_PATCHES"},
					accept: []placement.GPU{
						oamGPU(1, 1, 1, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 1, 1, 1, 1, 48, false),
						oamGPU(1, 2, 2, 1, 1, 96, false),
						oamGPU(2, 1, 2, 1, 1, 96, false),
					},
				},
			},
		},
		{
			dir:    "kunlun-oam-flash-256k",
			models: 2,
			specs:  4,
			specCases: map[string]specExpectation{
				"bf16-vllm-kunlun-oam-tp8-piecewise-r4": {
					wantShmBytes:        17179869184,
					wantImage:           vllmR4Image,
					wantRequireSpecName: boolPtr(false),
					wantArgs:            []string{"--no-enable-prefix-caching"},
					forbidArgs:          []string{"--speculative-config"},
					wantEnv: map[string]string{
						"ENABLE_KUNLUN_PERF_PATCHES": "1",
						"Q38_DISABLE_QSA":            "1",
						"Q38_GDN_FUSED":              "1",
						"BKCL_SKIP_STREAM_SYNC":      "0",
						"KL_OPT_KL_LINEAR":           "0",
						"KL_OPT_KL_LMHEAD":           "0",
						"KL_OPT_MERGED_GDN_PROJ":     "0",
						"KL_OPT_PACKED_GDN":          "0",
						"KL_OPT_FUSED_MOE_DECODE":    "1",
						"KL_OPT_LOCAL_ARGMAX":        "1",
						"KL_OPT_FUSED_SNR":           "1",
						"KL_OPT_DIRECT_RMS_GATED":    "1",
						"KL_OPT_ZERO_ALLOC_NORM":     "1",
						"KL_OPT_FAST_EXP":            "1",
						"KL_OPT_MTP_VERIFIER":        "0",
					},
					accept: []placement.GPU{
						oamGPU(1, 8, 8, 1, 1, 96, false),
						oamGPU(1, 8, 0, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 4, 4, 1, 1, 96, false),
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 1, 48, false),
					},
				},
				"bf16-vllm-kunlun-oam-tp8-mtp3-r4": {
					wantShmBytes:        17179869184,
					wantImage:           vllmR4Image,
					wantRequireSpecName: boolPtr(true),
					wantArgs: []string{
						"--no-enable-prefix-caching",
						"--speculative-config",
						`{"method":"mtp","num_speculative_tokens":3}`,
					},
					wantEnv: map[string]string{
						"ENABLE_KUNLUN_PERF_PATCHES": "1",
						"Q38_DISABLE_QSA":            "1",
						"Q38_GDN_FUSED":              "1",
						"BKCL_SKIP_STREAM_SYNC":      "0",
						"KL_OPT_KL_LINEAR":           "0",
						"KL_OPT_KL_LMHEAD":           "0",
						"KL_OPT_MERGED_GDN_PROJ":     "0",
						"KL_OPT_PACKED_GDN":          "0",
						"KL_OPT_FUSED_MOE_DECODE":    "1",
						"KL_OPT_LOCAL_ARGMAX":        "1",
						"KL_OPT_FUSED_SNR":           "1",
						"KL_OPT_DIRECT_RMS_GATED":    "1",
						"KL_OPT_ZERO_ALLOC_NORM":     "1",
						"KL_OPT_FAST_EXP":            "1",
						"KL_OPT_MTP_VERIFIER":        "1",
						"KL_OPT_MTP_FULL_GRAPH":      "0",
					},
					accept: []placement.GPU{
						oamGPU(1, 8, 8, 1, 1, 96, false),
						oamGPU(1, 8, 0, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 4, 4, 1, 1, 96, false),
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 1, 48, false),
					},
				},
				"kunlun-oam-tp8-moe-w8a8-mtp4-256k": {
					wantShmBytes: 17179869184,
					wantImage:    "registry.example.invalid/gpuworks/glm53-w8a8:v2",
					accept: []placement.GPU{
						oamGPU(1, 8, 8, 1, 1, 96, false),
						oamGPU(1, 8, 0, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(1, 8, 4, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 1, 48, false),
					},
				},
				"kunlun-oam-tp8-moe-w8a8-mtp4-256k-two-host": {
					wantShmBytes: 17179869184,
					wantImage:    "registry.example.invalid/gpuworks/glm53-w8a8:v2",
					accept: []placement.GPU{
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(2, 4, 0, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 8, 8, 1, 1, 96, false),
						oamGPU(2, 4, 4, 2, 1, 96, false),
						oamGPU(2, 4, 8, 1, 1, 48, false),
					},
				},
			},
		},
		{
			dir:    "kunlun-qwen4-oam",
			models: 1,
			specs:  1,
			specCases: map[string]specExpectation{
				"fp8-vllm-kunlun-oam-qwen4-single-card": {
					wantImage: vllmR2Image,
					forbidEnv: []string{"ENABLE_KUNLUN_PERF_PATCHES"},
					accept: []placement.GPU{
						oamGPU(1, 1, 1, 1, 1, 96, false),
						oamGPU(1, 1, 0, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 2, 2, 1, 1, 96, false),
						oamGPU(2, 1, 1, 1, 1, 96, false),
						oamGPU(1, 1, 1, 1, 1, 48, false),
					},
				},
			},
		},
		{
			dir:    "kunlun-dsv41",
			models: 1,
			specs:  1,
			specCases: map[string]specExpectation{
				"w4a8-sglang-kunlun-oam-tp8-dspark-512k": {
					wantShmBytes: 68719476736,
					wantImage:    sglangR2Image,
					wantEnv: map[string]string{
						"ENABLE_KUNLUN_SGLANG_PERF_PATCHES":          "1",
						"KL_SGL_FUSED_LOW_RATIO_DECODE_ONLY":         "1",
						"KL_SGL_LOW_RATIO_MULTI_STREAM":              "1",
						"SGLANG_OPT_USE_MULTI_STREAM_OVERLAP":        "1",
						"SGLANG_OPT_USE_FUSED_LOW_RATIO_COMPRESS":    "1",
						"SGLANG_DISABLE_CONSECUTIVE_PREFILL_OVERLAP": "1",
						"SGLANG_KUNLUN_SPLIT_NUMA_AFFINITY":          "1",
						"BKCL_SKIP_STREAM_SYNC":                      "1",
					},
					accept: []placement.GPU{
						oamGPU(1, 8, 8, 1, 1, 96, false),
						oamGPU(1, 8, 0, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(1, 4, 4, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 1, 48, false),
					},
				},
			},
		},
		{
			dir:      "kunlun-flash-next-tp8",
			rendered: true,
			models:   1,
			specs:    1,
			specCases: map[string]specExpectation{
				"bf16-vllm-kunlun-oam-tp8-mtp3": {
					wantShmBytes: 17179869184,
					accept: []placement.GPU{
						oamGPU(1, 8, 8, 1, 1, 96, false),
						oamGPU(1, 8, 0, 1, 1, 96, false),
						oamGPU(2, 4, 8, 1, 1, 96, false),
						oamGPU(2, 4, 0, 1, 1, 96, false),
					},
					reject: []placement.GPU{
						oamGPU(1, 4, 4, 1, 1, 96, false),
						oamGPU(2, 8, 8, 2, 1, 96, false),
						oamGPU(1, 8, 4, 1, 1, 96, false),
						oamGPU(1, 8, 8, 1, 2, 96, false),
						oamGPU(1, 8, 8, 1, 1, 48, false),
					},
				},
			},
		},
	}

	run := newOfficialCatalogRun(t)
	st := run.store
	if _, err := imagecatalog.SyncSeed(st.ImageCatalogRepo()); err != nil {
		t.Fatal(err)
	}
	var beforeImages []store.Image
	if err := st.DB().Where("source = ?", "official").Find(&beforeImages).Error; err != nil {
		t.Fatal(err)
	}

	gpuMatchCases := []struct {
		name   string
		vendor string
		want   bool
	}{
		{name: "P800 OAM", vendor: accelerator.VendorKunlunxin, want: true},
		{name: "Kunlunxin P800 OAM", vendor: accelerator.VendorKunlunxin, want: true},
		{name: "P800 PCIe", vendor: accelerator.VendorKunlunxin, want: false},
		{name: "P800 OAM", vendor: accelerator.VendorNVIDIA, want: false},
	}

	for _, tc := range packages {
		t.Run(tc.dir, func(t *testing.T) {
			recipeDir := filepath.Join("..", "..", "..", "build", "inference-templates", tc.dir)
			catalogDir := filepath.Join(recipeDir, "catalog")
			if tc.rendered {
				catalogDir = renderFlashNextTP8Catalog(t, recipeDir)
			}

			pkg, err := inferencecatalog.LoadPackageDirectory(catalogDir)
			if err != nil {
				t.Fatalf("LoadPackageDirectory(%s): %v", tc.dir, err)
			}
			if pkg.Manifest.SchemaVersion != inferencecatalog.PackageSchemaVersion {
				t.Fatalf("schema_version = %d, want %d", pkg.Manifest.SchemaVersion, inferencecatalog.PackageSchemaVersion)
			}
			if pkg.Manifest.Models != tc.models || pkg.Manifest.Specs != tc.specs {
				t.Fatalf("manifest = %+v, want models=%d specs=%d", pkg.Manifest, tc.models, tc.specs)
			}

			var archive bytes.Buffer
			if err := inferencecatalog.PackPackage(&archive, os.DirFS(catalogDir)); err != nil {
				t.Fatalf("PackPackage(%s): %v", tc.dir, err)
			}
			rec := run.do(http.MethodPost, "/api/v1/inference-templates/import", archive.Bytes())
			if rec.Code != http.StatusOK {
				t.Fatalf("import %s: %d %s", tc.dir, rec.Code, rec.Body.String())
			}

			seen := map[string]bool{}
			for _, model := range pkg.Catalog.Models {
				if model.Source != "user" {
					t.Fatalf("model %s source = %q, want user", model.ModelID, model.Source)
				}
				for _, spec := range model.Specs {
					seen[spec.Name] = true
					expect, ok := tc.specCases[spec.Name]
					if !ok {
						t.Fatalf("spec %s/%s has no resolver test cases in %s", model.ModelID, spec.Name, tc.dir)
					}
					if spec.Placement == nil {
						t.Fatalf("spec %s/%s missing placement", model.ModelID, spec.Name)
					}
					if err := placement.Compile(spec.Placement.Resolver); err != nil {
						t.Fatalf("compile %s/%s: %v", model.ModelID, spec.Name, err)
					}
					if expect.wantRequireSpecName != nil {
						if got := spec.Placement.RequiresSpecName(); got != *expect.wantRequireSpecName {
							t.Errorf("spec %s require_spec_name = %v, want %v", spec.Name, got, *expect.wantRequireSpecName)
						}
					}
					if expect.wantShmBytes > 0 && spec.ShmBytes != expect.wantShmBytes {
						t.Fatalf("spec %s shm_bytes = %d, want %d", spec.Name, spec.ShmBytes, expect.wantShmBytes)
					}
					if expect.wantImage != "" && spec.Image != expect.wantImage {
						t.Fatalf("spec %s image = %q, want %q", spec.Name, spec.Image, expect.wantImage)
					}
					for k, wantVal := range expect.wantEnv {
						if gotVal, exists := spec.Env[k]; !exists || gotVal != wantVal {
							t.Errorf("spec %s env[%q] = %q (exists=%v), want %q", spec.Name, k, gotVal, exists, wantVal)
						}
					}
					for _, forbidden := range expect.forbidEnv {
						if gotVal, exists := spec.Env[forbidden]; exists {
							t.Errorf("spec %s env[%q] = %q, must be unset", spec.Name, forbidden, gotVal)
						}
					}
					for _, wantArg := range expect.wantArgs {
						if !slices.Contains(spec.Args, wantArg) {
							t.Errorf("spec %s args missing %q (args=%v)", spec.Name, wantArg, spec.Args)
						}
					}
					for _, forbidArg := range expect.forbidArgs {
						if slices.Contains(spec.Args, forbidArg) {
							t.Errorf("spec %s args unexpectedly contains %q", spec.Name, forbidArg)
						}
					}
					for _, arg := range spec.DockerArgs {
						if strings.Contains(arg, "/dev/infiniband") || strings.Contains(arg, "--ipc=host") {
							t.Fatalf("spec %s docker_args contains disallowed host flag %q", spec.Name, arg)
						}
					}

					predicate := chipmatch.Predicate{Vendor: spec.GPUs.Vendor, CC: spec.GPUs.CC, Name: spec.GPUs.Name}
					for _, card := range gpuMatchCases {
						gpu := chipmatch.ReportedGPU(card.name, card.vendor, "", "")
						if got := chipmatch.Evaluate(gpu, predicate).Matched; got != card.want {
							t.Errorf("spec %s GPU match (%s, %s) = %v, want %v", spec.Name, card.vendor, card.name, got, card.want)
						}
					}

					for i, gpu := range expect.accept {
						res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, gpu)
						if err != nil || res.Reason != "" {
							t.Errorf("accept %s[%d] %+v: res=%+v err=%v", spec.Name, i, gpu, res, err)
						}
					}
					for i, gpu := range expect.reject {
						res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, gpu)
						if err != nil || res.Reason == "" {
							t.Errorf("reject %s[%d] %+v: expected rejection, got res=%+v err=%v", spec.Name, i, gpu, res, err)
						}
					}
				}
			}
			for name := range tc.specCases {
				if !seen[name] {
					t.Fatalf("expected spec %q not found in %s", name, tc.dir)
				}
			}
		})
	}

	for _, orig := range beforeImages {
		cur, err := st.ImageByRef(orig.ImageRef)
		if err != nil || cur.ID != orig.ID || cur.Source != "official" || cur.Deprecated != orig.Deprecated || cur.Enabled != orig.Enabled {
			t.Fatalf("optional OAM package import mutated official image %s", orig.ImageRef)
		}
	}
}

func TestKunlunOAMFlashNextMTP3R4MaterializeAndBuildVLLM(t *testing.T) {
	catalogDir := filepath.Join("..", "..", "..", "build", "inference-templates", "kunlun-oam-flash-256k", "catalog")
	pkg, err := inferencecatalog.LoadPackageDirectory(catalogDir)
	if err != nil {
		t.Fatalf("LoadPackageDirectory: %v", err)
	}
	var mtpSpec *inferencecatalog.InferenceSpec
	for i := range pkg.Catalog.Models {
		if pkg.Catalog.Models[i].ModelID != "qwen/qwen3.8-flash-next" {
			continue
		}
		for j := range pkg.Catalog.Models[i].Specs {
			if pkg.Catalog.Models[i].Specs[j].Name == "bf16-vllm-kunlun-oam-tp8-mtp3-r4" {
				mtpSpec = &pkg.Catalog.Models[i].Specs[j]
				break
			}
		}
	}
	if mtpSpec == nil {
		t.Fatal("spec bf16-vllm-kunlun-oam-tp8-mtp3-r4 not found in kunlun-oam-flash-256k")
	}

	launch, err := deploy.Materialize(deploy.MaterializeInput{
		Engine:       deploy.EngineVLLM,
		TemplateArgs: mtpSpec.Args,
	})
	if err != nil {
		t.Fatalf("deploy.Materialize(mtp3-r4): %v", err)
	}
	params := deploy.Params{
		ModelPath:        "/models/qwen3.8-flash-next",
		ServedName:       "qwen/qwen3.8-flash-next",
		APIPort:          30000,
		AssignedGPUs:     8,
		TensorParallel:   8,
		PipelineParallel: 1,
		DataParallel:     1,
		Vendor:           accelerator.VendorKunlunxin,
		Quick:            launch.Quick,
		TemplateArgs:     launch.TemplateResidual,
		TemplateEnv:      mtpSpec.Env,
		ExtraArgs:        launch.UserResidual,
	}
	built := deploy.BuildVLLM(params)
	vllmEngine, err := deploy.SelectEngine(deploy.EngineVLLM)
	if err != nil {
		t.Fatalf("deploy.SelectEngine(vllm): %v", err)
	}
	resolved, err := deploy.ResolveLaunch(deploy.ResolveLaunchInput{
		Engine:     vllmEngine,
		Entrypoint: mtpSpec.Entrypoint,
		Params:     params,
	})
	if err != nil {
		t.Fatalf("deploy.ResolveLaunch(mtp3-r4): %v", err)
	}

	for name, argv := range map[string][]string{"BuildVLLM": built.Argv, "ResolveLaunch": resolved.Argv} {
		if !slices.Contains(argv, "--no-enable-prefix-caching") {
			t.Fatalf("%s argv missing --no-enable-prefix-caching: %v", name, argv)
		}
		if !slices.Contains(argv, "--cudagraph-metrics") {
			t.Fatalf("%s argv missing --cudagraph-metrics: %v", name, argv)
		}
		if tp, ok := oamFlagValue(argv, "--tensor-parallel-size"); !ok || tp != "8" {
			t.Fatalf("%s argv --tensor-parallel-size = %q (ok=%v), want 8", name, tp, ok)
		}
		if dtype, ok := oamFlagValue(argv, "--dtype"); !ok || dtype != "bfloat16" {
			t.Fatalf("%s argv --dtype = %q (ok=%v), want bfloat16", name, dtype, ok)
		}
		if backend, ok := oamFlagValue(argv, "--distributed-executor-backend"); !ok || backend != "mp" {
			t.Fatalf("%s argv --distributed-executor-backend = %q (ok=%v), want mp", name, backend, ok)
		}

		specRaw, ok := oamFlagValue(argv, "--speculative-config")
		if !ok {
			t.Fatalf("%s argv missing --speculative-config: %v", name, argv)
		}
		var specCfg map[string]any
		if err := json.Unmarshal([]byte(specRaw), &specCfg); err != nil {
			t.Fatalf("%s unmarshal --speculative-config %q: %v", name, specRaw, err)
		}
		if specCfg["method"] != "mtp" || specCfg["num_speculative_tokens"] != float64(3) {
			t.Fatalf("%s unexpected --speculative-config: %+v", name, specCfg)
		}

		compRaw, ok := oamFlagValue(argv, "--compilation-config")
		if !ok {
			t.Fatalf("%s argv missing --compilation-config: %v", name, argv)
		}
		var compCfg map[string]any
		if err := json.Unmarshal([]byte(compRaw), &compCfg); err != nil {
			t.Fatalf("%s unmarshal --compilation-config %q: %v", name, compRaw, err)
		}
		if compCfg["cudagraph_mode"] != "FULL_AND_PIECEWISE" {
			t.Fatalf("%s compilation cudagraph_mode = %v, want FULL_AND_PIECEWISE", name, compCfg["cudagraph_mode"])
		}
	}

	for k, want := range map[string]string{
		"ENABLE_KUNLUN_PERF_PATCHES": "1",
		"KL_OPT_KL_LINEAR":           "0",
		"KL_OPT_KL_LMHEAD":           "0",
		"KL_OPT_MERGED_GDN_PROJ":     "0",
		"KL_OPT_PACKED_GDN":          "0",
		"KL_OPT_MTP_VERIFIER":        "1",
		"KL_OPT_MTP_FULL_GRAPH":      "0",
	} {
		if got := resolved.Env[k]; got != want {
			t.Errorf("resolved env[%q] = %q, want %q", k, got, want)
		}
	}
}
