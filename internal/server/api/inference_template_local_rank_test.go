package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// The same declaration can be served by a regular catalog spec and by a
// reviewed release. Only the former may offer to split a registered root.
func TestTemplateWeightModelsLocalRankRootRequiresUnmanagedSpec(t *testing.T) {
	f := newSourceIDFixture(t)
	t.Cleanup(func() { _ = f.st.Close() })
	const weights = `[{"provider":"modelscope","repo_id":"Acme/Ranked","revision":"v2","subfolder":"rank${NODE_RANK}"}]`
	regular := weightModelsTemplate(t, f, weights)
	local := f.model(&store.Model{Source: "local", SourceID: "Acme/Ranked", Revision: "local", Name: "pack"})
	rank0 := f.model(&store.Model{Source: "modelscope", SourceID: "Acme/Ranked", Revision: "v2", ArtifactSubfolder: "rank0"})
	managed := flatAPIFixture("acme/market", "signed-spec")
	managed.Specs[0].WeightSources = weights
	// Same verified community input as TestTemplateLibraryKeepsCommunityOriginal.
	release, _, err := f.st.StoreCommunitySpec(store.VerifiedCommunitySpec{
		HubID: "hub", PlanID: "plan", ReleaseID: "release", Version: "v1", PublisherID: "publisher", PublisherKind: "individual",
		ManifestSHA: "manifest", Manifest: []byte("signed"), ReceivedFileSHA: "received", Model: managed,
	})
	if err != nil {
		t.Fatal(err)
	}
	ask := func(path string, wantRoot bool) {
		t.Helper()
		rec := f.get(path, true)
		var response dto.TemplateWeightModels
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &response) != nil || len(response.Sources) != 1 || response.Sources[0].ReuseModelID != rank0.ID {
			t.Fatalf("provider reuse changed: HTTP %d %s", rec.Code, rec.Body)
		}
		got := map[uint]bool{}
		for _, m := range response.Models {
			got[m.ID] = true
		}
		if !got[rank0.ID] || got[local.ID] != wantRoot || len(got) != len(response.Models) {
			t.Fatalf("wrong chooser for %s: %v", path, got)
		}
	}
	ask(weightModelsPath(regular), true)
	ask(fmt.Sprintf("/api/v1/inference-templates/weight-models?template_id=%d&spec_source=community&spec_name=%s", release.TemplateID, url.QueryEscape(release.LocalSpecName)), false)
}
