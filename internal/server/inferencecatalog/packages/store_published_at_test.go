package packages

import (
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

func TestStorePublishedAtReadsManifestOnlyAndEvictsOnRemove(t *testing.T) {
	root := t.TempDir()
	st, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	model := inferencecatalog.InferenceModel{
		ModelID: "acme/model", Source: "upstream",
		Specs: []inferencecatalog.InferenceSpec{{
			Name: "default", Engine: "vllm", Image: "vllm:test",
			Weights: inferencecatalog.Weights{Quantization: "bf16", Sources: []inferencecatalog.WeightSource{{Provider: "huggingface", RepoID: "acme/model"}}},
			GPUs:    inferencecatalog.GPUSelector{Vendor: "nvidia"},
		}},
	}
	data, err := inferencecatalog.MarshalModelYAML(model)
	if err != nil {
		t.Fatal(err)
	}
	tree := fstest.MapFS{
		"manifest.yaml":                {Data: []byte("schema_version: 1\npublished_at: 2026-12-24T00:00:00Z\nmodels: 1\nspecs: 1\n")},
		"models/acme/model/model.yaml": {Data: data},
	}
	digest, _, err := st.Put(tree)
	if err != nil {
		t.Fatal(err)
	}

	got, err := st.PublishedAt(digest)
	if err != nil || got != "2026-12-24T00:00:00Z" {
		t.Fatalf("PublishedAt = %q, %v", got, err)
	}
	// Remove manifest.yaml on disk to prove the second read comes from memory cache.
	if err := os.Remove(filepath.Join(root, digest, "manifest.yaml")); err != nil {
		t.Fatal(err)
	}
	got, err = st.PublishedAt(digest)
	if err != nil || got != "2026-12-24T00:00:00Z" {
		t.Fatalf("cached PublishedAt = %q, %v", got, err)
	}
	// Remove must evict the cached entry.
	if err := st.Remove(digest); err != nil {
		t.Fatal(err)
	}
	if got, err := st.PublishedAt(digest); err == nil || got != "" {
		t.Fatalf("PublishedAt after Remove = %q, %v; want error", got, err)
	}
}

func TestStorePublishedAtPruneEvictionAndInvalidDigests(t *testing.T) {
	root := t.TempDir()
	st, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	// Invalid and absent digests return errors and are never cached.
	if got, err := st.PublishedAt("not-a-digest"); err == nil || got != "" {
		t.Fatalf("invalid digest = %q, %v; want error", got, err)
	}
	model := inferencecatalog.InferenceModel{
		ModelID: "acme/model", Source: "upstream",
		Specs: []inferencecatalog.InferenceSpec{{
			Name: "default", Engine: "vllm", Image: "vllm:test",
			Weights: inferencecatalog.Weights{Quantization: "bf16", Sources: []inferencecatalog.WeightSource{{Provider: "huggingface", RepoID: "acme/model"}}},
			GPUs:    inferencecatalog.GPUSelector{Vendor: "nvidia"},
		}},
	}
	data, err := inferencecatalog.MarshalModelYAML(model)
	if err != nil {
		t.Fatal(err)
	}
	tree := fstest.MapFS{
		"manifest.yaml":                {Data: []byte("schema_version: 1\npublished_at: 2026-12-25T00:00:00Z\nmodels: 1\nspecs: 1\n")},
		"models/acme/model/model.yaml": {Data: data},
	}
	wantDigest, err := inferencecatalog.PackageDigest(tree)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.PublishedAt(wantDigest); err == nil || got != "" {
		t.Fatalf("missing digest = %q, %v; want error", got, err)
	}

	// Putting the package after a missing read succeeds and populates PublishedAt.
	digest, _, err := st.Put(tree)
	if err != nil || digest != wantDigest {
		t.Fatalf("Put = %q, %v", digest, err)
	}
	if got, err := st.PublishedAt(digest); err != nil || got != "2026-12-25T00:00:00Z" {
		t.Fatalf("PublishedAt after Put = %q, %v", got, err)
	}

	// Prune must evict unreferenced packages from the in-memory publishedAt cache.
	removed, err := st.Prune(nil)
	if err != nil || len(removed) != 1 || removed[0] != digest {
		t.Fatalf("Prune = %v, %v", removed, err)
	}
	if got, err := st.PublishedAt(digest); err == nil || got != "" {
		t.Fatalf("PublishedAt after Prune = %q, %v; want error", got, err)
	}
}
