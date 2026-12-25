package api

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestKunlunOAMOptionalPackagesImportAndResolve(t *testing.T) {
	packages := []struct {
		dir      string
		models   int
		specs    int
		accept   placement.GPU
		reject   placement.GPU
		specName string
	}{
		{
			dir:      "kunlun-oam-qwen06",
			models:   1,
			specs:    3,
			specName: "bf16-vllm-kunlun-oam-qwen06-single-card",
			accept:   placement.GPU{Count: 1, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 1, PipelineParallel: 1, DataParallel: 1},
			reject:   placement.GPU{Count: 1, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 48, TensorParallel: 1, PipelineParallel: 1, DataParallel: 1},
		},
		{
			dir:      "kunlun-oam-trial",
			models:   1,
			specs:    3,
			specName: "bf16-vllm-kunlun-oam-parallel-trial",
			accept:   placement.GPU{Count: 8, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 8, PipelineParallel: 1, DataParallel: 1},
			reject:   placement.GPU{Count: 3, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 3, PipelineParallel: 1, DataParallel: 1},
		},
		{
			dir:      "kunlun-oam-flash-256k",
			models:   2,
			specs:    3,
			specName: "bf16-vllm-kunlun-oam-tp8-piecewise-r2",
			accept:   placement.GPU{Count: 8, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 8, PipelineParallel: 1, DataParallel: 1},
			reject:   placement.GPU{Count: 4, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 4, PipelineParallel: 1, DataParallel: 1},
		},
		{
			dir:      "kunlun-qwen4-oam",
			models:   1,
			specs:    1,
			specName: "fp8-vllm-kunlun-oam-qwen4-single-card",
			accept:   placement.GPU{Count: 1, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 1, PipelineParallel: 1, DataParallel: 1},
			reject:   placement.GPU{Count: 2, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 2, PipelineParallel: 1, DataParallel: 1},
		},
		{
			dir:      "kunlun-dsv41",
			models:   1,
			specs:    1,
			specName: "w4a8-sglang-kunlun-oam-tp8-dspark-512k",
			accept:   placement.GPU{Count: 8, NNodes: 1, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 8, PipelineParallel: 1, DataParallel: 1},
			reject:   placement.GPU{Count: 4, NNodes: 2, Vendor: accelerator.VendorKunlunxin, MinMemoryGiB: 96, TensorParallel: 8, PipelineParallel: 1, DataParallel: 1},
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

	for _, tc := range packages {
		t.Run(tc.dir, func(t *testing.T) {
			catalogDir := filepath.Join("..", "..", "..", "build", "inference-templates", tc.dir, "catalog")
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

			var matched bool
			for _, model := range pkg.Catalog.Models {
				if model.Source != "user" {
					t.Fatalf("model %s source = %q, want user", model.ModelID, model.Source)
				}
				for _, spec := range model.Specs {
					if spec.Placement == nil {
						t.Fatalf("spec %s/%s missing placement", model.ModelID, spec.Name)
					}
					if err := placement.Compile(spec.Placement.Resolver); err != nil {
						t.Fatalf("compile %s/%s: %v", model.ModelID, spec.Name, err)
					}
					if spec.Name != tc.specName {
						continue
					}
					matched = true
					res, err := placement.Resolve(context.Background(), spec.Placement.Resolver, tc.accept)
					if err != nil || res.Reason != "" {
						t.Fatalf("accept %s: res=%+v err=%v", spec.Name, res, err)
					}
					res, err = placement.Resolve(context.Background(), spec.Placement.Resolver, tc.reject)
					if err != nil || res.Reason == "" {
						t.Fatalf("reject %s: expected rejection, got res=%+v err=%v", spec.Name, res, err)
					}
				}
			}
			if !matched {
				t.Fatalf("spec %q not found in %s", tc.specName, tc.dir)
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
