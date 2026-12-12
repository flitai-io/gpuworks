package api

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
	"gpuworks.ai/gpuworks/internal/server/modelmeta"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func emptyTemplateLibrary(t *testing.T) *apiHandlers {
	database, err := store.Open(memdb.DSN(t, "catalog-import"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	files, err := packages.New(filepath.Join(t.TempDir(), "packages"))
	if err != nil {
		t.Fatal(err)
	}
	return &apiHandlers{d: Deps{Store: database, CatalogPackages: files}}
}

func TestTemplateImportPreservesExistingComponent(t *testing.T) {
	// Real component relationship from seed/catalog/models/google/gemma-4-12b-it/model.yaml:108-164.
	source := newOfficialCatalogRun(t)
	const draft = "google/gemma-4-12b-it-assistant"
	const endpoint = "/api/v1/inference-templates/export?model_id=google/gemma-4-12b-it&spec_source=upstream&spec_name=bf16-vllm-nvidia-general-speculative-draft"
	exported := source.do(http.MethodGet, endpoint, nil)
	if exported.Code != 200 {
		t.Fatalf("export %d: %s", exported.Code, exported.Body.String())
	}
	target := emptyTemplateLibrary(t)
	// Separate cluster with a user-owned model and its own documentation, the package shape in inference_template_package_test.go:37-54.
	local := inferencecatalog.InferenceModel{ModelID: draft, DisplayTitle: "Local title", ContextLength: 8192, Source: "user", ReadmeEN: "README.en.md", Specs: []inferencecatalog.InferenceSpec{
		{Name: "local", Engine: "vllm", Image: "vllm:test", Weights: inferencecatalog.Weights{Quantization: "bf16", Sources: []inferencecatalog.WeightSource{{Provider: "huggingface", RepoID: draft}}}, GPUs: inferencecatalog.GPUSelector{Vendor: "nvidia"}},
	}}
	first, err := inferencecatalog.BuildPackageArchive(inferencecatalog.FlatCatalog{Models: []inferencecatalog.InferenceModel{local}}, map[string][]byte{"models/" + draft + "/README.en.md": []byte("# Local notes")})
	if err != nil {
		t.Fatal(err)
	}
	for i, raw := range [][]byte{first, exported.Body.Bytes(), exported.Body.Bytes()} {
		r := httptest.NewRecorder()
		route := "/api/v1/inference-templates/import"
		if i == 2 {
			route += "?overwrite=true"
		}
		target.importInferenceTemplates(r, httptest.NewRequest("POST", route, bytes.NewReader(raw)))
		if r.Code != 200 {
			t.Fatalf("import %d %d: %s", i, r.Code, r.Body.String())
		}
		stored, err := target.d.Store.InferenceModelByModelID(draft)
		if err != nil {
			t.Fatal(err)
		}
		if stored.ContextLength != local.ContextLength || len(stored.Specs) != 1 || stored.Specs[0].Name != "local" || stored.ReadmeEN != local.ReadmeEN || stored.DisplayTitle != local.DisplayTitle {
			t.Error("importing a reference without overwrite changed the local component model")
		}
	}
}

func TestTemplateImportFetchesMetadataOutsideCatalogLock(t *testing.T) {
	// Real backfill hook and YAML from inference_templates_test.go:344-383. Check lock state directly during metadata retrieval.
	handler := emptyTemplateLibrary(t)
	called := false
	handler.d.FetchModelMeta = func(_ context.Context, source, repo, rev, subfolder string, candidates []string) (*modelmeta.Meta, error) {
		called = true
		if handler.catalogWrite.TryLock() {
			handler.catalogWrite.Unlock()
		} else {
			t.Error("catalogWrite held across metadata lookup")
		}
		return &modelmeta.Meta{WeightBytes: 12345}, nil
	}
	yaml := `models:
- model_id: acme/backfill
  specs:
  - name: default
    engine: vllm
    image: vllm:latest
    weights:
      quantization: bf16
      sources:
      - huggingface: acme/backfill
      - modelscope: acme/backfill
    gpus: {vendor: nvidia}
`
	recorder := httptest.NewRecorder()
	handler.importInferenceTemplates(recorder, httptest.NewRequest("POST", "/api/v1/inference-templates/import", strings.NewReader(yaml)))
	if recorder.Code != 200 || !called {
		t.Fatalf("hook called=%t import code=%d body=%s", called, recorder.Code, recorder.Body.String())
	}
}

func TestOfficialCatalogKeepsUserTemplateComponents(t *testing.T) {
	// Start with the real catalog, and select its speculative-draft configuration from a signed publication, as in inference_templates_nightly_test.go.
	run := newOfficialCatalogRun(t)
	channel := newTestChannel(t)
	raw, digest := republishedCatalog(t)
	channel.publishTemplateCatalog(raw, digest, inferencecatalog.PackageSchemaVersion)
	run.useChannel(channel)
	const spec = "bf16-vllm-nvidia-general-speculative-draft"
	const owner = "google/gemma-4-12b-it"
	const companion = "google/gemma-4-12b-it-assistant"
	q := []byte(`{"package_digest":"` + digest + `","model_id":"` + owner + `","spec_name":"` + spec + `"}`)
	imported := run.do("POST", "/api/v1/inference-templates/nightly", q)
	if imported.Code != 200 {
		t.Fatalf("online import %d %s", imported.Code, imported.Body.String())
	}
	const path = "/api/v1/inference-templates/export?model_id=" + owner + "&spec_source=user&spec_name=" + spec
	exported := run.do("GET", path, nil)
	if exported.Code != 200 {
		t.Fatalf("first export %d %s", exported.Code, exported.Body.String())
	}
	// A valid older official release containing one independent model and no Gemma models.
	release := run.do("GET", "/api/v1/inference-templates/export?model_id=qwen/qwen3-0.6b", nil)
	if release.Code != 200 {
		t.Fatalf("release export %d %s", release.Code, release.Body.String())
	}
	updated := run.do("POST", "/api/v1/inference-templates/official", release.Body.Bytes())
	if updated.Code != 200 {
		t.Fatalf("official import %d %s", updated.Code, updated.Body.String())
	}
	child, err := run.store.InferenceModelByModelID(companion)
	if err != nil || child.Source != "user" || len(child.Specs) != 0 {
		t.Fatalf("component not retained as metadata: %v", err)
	}
	retained, err := run.store.InferenceModelByModelID(owner)
	if err != nil || len(retained.Specs) != 1 || retained.Specs[0].Source != "user" {
		t.Fatalf("upstream specs not retired: %v", err)
	}
	next := run.do("GET", path, nil)
	if next.Code != 200 {
		t.Fatalf("export after official update %d %s", next.Code, next.Body.String())
	}
}

// The UI needs effective values but the editor must not invent YAML fields.
func TestTemplateLayoutDefaultsOnlyInView(t *testing.T) {
	raw := []byte(`models:
- model_id: acme/multi
  specs:
  - name: distributed
    engine: vllm
    image: vllm:test
    weights:
      quantization: bf16
      sources:
      - huggingface: acme/multi
    gpus: {vendor: nvidia}
    multi_node: {nodes: 2, tp: 2}
`)
	handler := emptyTemplateLibrary(t)
	recorder := httptest.NewRecorder()
	handler.importInferenceTemplates(recorder, httptest.NewRequest("POST", "/api/v1/inference-templates/import", bytes.NewReader(raw)))
	if recorder.Code != 200 {
		t.Fatalf("import: %d %s", recorder.Code, recorder.Body)
	}
	row, err := handler.d.Store.InferenceModelByModelID("acme/multi")
	if err != nil || len(row.Specs) != 1 {
		t.Fatalf("stored layout: %v", err)
	}
	view := inferenceTemplateView(*row)
	got := view.Specs[0].MultiNode
	if got == nil || got.Nodes != 2 || got.TP != 2 || got.PP != 1 || got.Replicas != 1 {
		t.Fatalf("effective layout: %+v", got)
	}
	saved := row.Specs[0].MultiNode
	if saved.PP != 0 || saved.Replicas != 0 {
		t.Fatal("rendering changed the original layout")
	}
	saved.PP, saved.Replicas = 2, 3
	got = inferenceTemplateView(*row).Specs[0].MultiNode
	if got.PP != 2 || got.Replicas != 3 {
		t.Fatal("explicit values lost")
	}
}
