package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestNightlyImportSelectsOnlyThePreviewedSpec(t *testing.T) {
	run := newOfficialCatalogRun(t)
	// Republish the real embedded catalog through the signed-channel fixture.
	channel := newTestChannel(t)
	raw, digest := republishedCatalog(t)
	channel.publishTemplateCatalog(raw, digest, inferencecatalog.PackageSchemaVersion)
	run.useChannel(channel)
	const endpoint = "/api/v1/inference-templates/nightly"
	read := run.do(http.MethodGet, endpoint, nil)
	var listing dto.NightlyTemplates
	if read.Code != 200 || json.Unmarshal(read.Body.Bytes(), &listing) != nil || listing.Total < 2 || listing.PackageDigest != digest {
		t.Fatalf("list status %d, total %d, digest %q", read.Code, listing.Total, listing.PackageDigest)
	}
	spec := listing.Items[0]
	for _, candidate := range listing.Items {
		if candidate.ModelID == "qwen/qwen3-0.6b" {
			spec = candidate
			break
		}
	}
	body := func(hash string) []byte {
		b, err := json.Marshal(map[string]string{"model_id": spec.ModelID, "spec_name": spec.SpecName, "package_digest": hash})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if stale := run.do(http.MethodPost, endpoint, body(strings.Repeat("0", 64))); stale.Code != 409 || !strings.Contains(stale.Body.String(), ErrorNightlyCatalogChanged) {
		t.Fatalf("stale publication: %d %s", stale.Code, stale.Body.String())
	}
	before, err := run.store.InferenceModelByModelID(spec.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rec := run.do(http.MethodPost, endpoint, body(digest))
		var result dto.NightlyTemplateImported
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.TemplateID != before.ID || result.Version != listing.Version {
			t.Fatalf("import %d: %d %s", i, rec.Code, rec.Body.String())
		}
	}
	row, err := run.store.InferenceModelByModelID(spec.ModelID)
	if err != nil {
		t.Fatal(err)
	}
	if got := run.upstreamDigest(); got != run.embedded || len(row.Specs) != len(before.Specs)+1 {
		t.Fatalf("upstream %q, got %d specs, started with %d", got, len(row.Specs), len(before.Specs))
	}
	userSpecs := 0
	for _, saved := range row.Specs {
		if saved.Source != "user" {
			continue
		}
		userSpecs++
		if saved.Name != spec.SpecName || saved.NightlyVersion != listing.Version {
			t.Fatal("wrong spec or publication")
		}
		pkg, err := run.packages.Load(saved.PackageDigest)
		if err != nil || pkg.Manifest.Specs != 1 {
			t.Fatalf("selected package: %v, specs %d", err, pkg.Manifest.Specs)
		}
		snapshot := deployment.SpecCatalogSelection(row, &saved, &store.Model{})
		if snapshot.NightlyVersion != listing.Version {
			t.Fatal("deployment lost its publication")
		}
	}
	if userSpecs != 1 {
		t.Fatalf("imported %d user specs", userSpecs)
	}
}

func TestNightlyConcurrentSpecImportsKeepBothPackages(t *testing.T) {
	run := newOfficialCatalogRun(t)
	channel := newTestChannel(t)
	raw, digest := republishedCatalog(t)
	channel.publishTemplateCatalog(raw, digest, inferencecatalog.PackageSchemaVersion)
	run.useChannel(channel)
	const modelID = "qwen/qwen3-0.6b"
	row, err := run.store.InferenceModelByModelID(modelID)
	if err != nil || len(row.Specs) < 2 {
		t.Fatal("expected two published Qwen3 specs")
	}
	replies := make(chan int, 2)
	for _, spec := range row.Specs[:2] {
		body, err := json.Marshal(map[string]string{"model_id": modelID, "spec_name": spec.Name, "package_digest": digest})
		if err != nil {
			t.Fatal(err)
		}
		go func() { replies <- run.do(http.MethodPost, "/api/v1/inference-templates/nightly", body).Code }()
	}
	for range 2 {
		if status := <-replies; status != http.StatusOK {
			t.Errorf("concurrent import returned %d", status)
		}
	}
	after, err := run.store.InferenceModelByModelID(modelID)
	if err != nil {
		t.Fatal(err)
	}
	var added int
	for _, spec := range after.Specs {
		if spec.Source != "user" {
			continue
		}
		added++
		if _, err := run.packages.Load(spec.PackageDigest); err != nil {
			t.Fatalf("lost package for %s: %v", spec.Name, err)
		}
	}
	if added != 2 {
		t.Fatalf("imported %d specs", added)
	}
}
