package api

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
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

func TestKunlunOAMOptionalPackagesImportAndResolve(t *testing.T) {
	type specExpectation struct {
		accept       []placement.GPU
		reject       []placement.GPU
		wantShmBytes int64
		wantImage    string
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
			specs:  3,
			specCases: map[string]specExpectation{
				"bf16-vllm-kunlun-oam-tp8-piecewise-r2": {
					wantShmBytes: 17179869184,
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
					if expect.wantShmBytes > 0 && spec.ShmBytes != expect.wantShmBytes {
						t.Fatalf("spec %s shm_bytes = %d, want %d", spec.Name, spec.ShmBytes, expect.wantShmBytes)
					}
					if expect.wantImage != "" && spec.Image != expect.wantImage {
						t.Fatalf("spec %s image = %q, want %q", spec.Name, spec.Image, expect.wantImage)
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
