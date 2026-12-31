package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func rankedCommunityRelease(t *testing.T, f *sourceIDFixture, weights string) store.CommunityRelease {
	t.Helper()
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
	return release
}

// The same declaration can be served by a regular catalog spec and by a
// reviewed release. Only the former may offer to split a registered root.
func TestTemplateWeightModelsLocalRankRootRequiresUnmanagedSpec(t *testing.T) {
	f := newSourceIDFixture(t)
	const weights = `[{"provider":"modelscope","repo_id":"Acme/Ranked","revision":"v2","subfolder":"rank${NODE_RANK}"}]`
	regular := weightModelsTemplate(t, f, weights)
	local := f.model(&store.Model{Source: "local", SourceID: "Acme/Ranked", Revision: "local", Name: "pack"})
	rank0 := f.model(&store.Model{Source: "modelscope", SourceID: "Acme/Ranked", Revision: "v2", ArtifactSubfolder: "rank0"})
	release := rankedCommunityRelease(t, f, weights)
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

	// A user's clone retains its managed origin even though spec_source is
	// "user". Exercise the same copy transaction as the marketplace.
	rig := newTokenRigOn(t, f.st)
	owner, err := rig.signer.Verify(rig.session)
	if err != nil {
		t.Fatal(err)
	}
	private := flatAPIFixture("acme/private", release.OriginalSpecName)
	private.Specs[0].WeightSources = weights
	copy, err := f.st.InTenant(store.DefaultTenantID).CommitCommunityMutation(t.Context(),
		store.CopyMutation{Account: owner.UserID, CopyID: release.CopyID, Key: "clone", Revision: 1}, &private)
	if err != nil {
		t.Fatal(err)
	}
	selector := fmt.Sprintf("template_id=%d&spec_source=user&spec_name=%s", copy.TemplateID, url.QueryEscape(copy.SpecName))
	choices := "/api/v1/inference-templates/weight-models?" + selector
	ask(choices, false)
	node, err := f.st.RegisterNode("weights-node", store.HashToken("weights-token"), "weights-node")
	if err != nil {
		t.Fatal(err)
	}
	f.file(store.ModelFile{ModelID: rank0.ID, NodeID: node.ID, Path: "/models/rank0", State: proto.MFPresent})
	probe := "/api/v1/inference-templates/weight-source-probe?" + selector + "&provider=modelscope&repo_id=Acme/Ranked&revision=v2&subfolder=" + url.QueryEscape("rank${NODE_RANK}")
	if rec := f.get(probe, true); rec.Code != http.StatusOK || rec.Body.String() != "{\"proceed\":true,\"present\":true}\n" {
		t.Fatalf("private probe = %d %s", rec.Code, rec.Body)
	}
	other := tenantSession(t, rig, store.DefaultTenantID, "other", auth.RoleAdmin)
	for _, path := range []string{choices, probe} {
		if rec := rig.do(other, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("another account's private spec: GET %s = %d %s", path, rec.Code, rec.Body)
		}
	}
}

// A missed registration may trigger a quick registration in the form. Only
// a missing row justifies an empty list after the indexed lookup found one.
func TestTemplateWeightModelsLocalRankReadFailure(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"deleted", gorm.ErrRecordNotFound, http.StatusOK},
		{"read failed", errors.New("injected candidate read failure"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSourceIDFixture(t)
			template := weightModelsTemplate(t, f, `[{"provider":"modelscope","repo_id":"Acme/Ranked","subfolder":"rank${NODE_RANK}"}]`)
			f.model(&store.Model{Source: "local", SourceID: "Acme/Ranked", Revision: "local"})
			var reads int
			if err := f.st.DB().Callback().Query().Before("gorm:query").Register("test:candidate-read", func(db *gorm.DB) {
				if _, ok := db.Statement.Dest.(*store.Model); ok {
					reads++
					db.AddError(tc.err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			rec := f.get(weightModelsPath(template), true)
			if reads != 1 || rec.Code != tc.want {
				t.Fatalf("candidate reads=%d HTTP %d %s", reads, rec.Code, rec.Body)
			}
			if tc.err == gorm.ErrRecordNotFound {
				var answer dto.TemplateWeightModels
				if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil || len(answer.Sources) != 1 || answer.Models == nil || len(answer.Models) != 0 {
					t.Fatalf("deleted candidate: %s", rec.Body)
				}
			}
		})
	}
}

func TestTemplateWeightModelsLocalRankRootAloneIsNotAReadyArtifact(t *testing.T) {
	f := newSourceIDFixture(t)
	const weights = `[{"provider":"modelscope","repo_id":"Acme/Ranked","subfolder":"rank${NODE_RANK}"}]`
	template := weightModelsTemplate(t, f, weights)
	release := rankedCommunityRelease(t, f, weights)
	node, err := f.st.RegisterNode("weights-node", store.HashToken("weights-token"), "weights-node")
	if err != nil {
		t.Fatal(err)
	}
	root := f.model(&store.Model{Source: "local", SourceID: "Acme/Ranked", Revision: "local"})
	f.file(store.ModelFile{ModelID: root.ID, NodeID: node.ID, Path: "/models/root", State: proto.MFRegistered})
	rec := f.get(weightModelsPath(template), true)
	var answer dto.TemplateWeightModels
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &answer) != nil || len(answer.Models) != 1 ||
		answer.Models[0].ID != root.ID || len(answer.Sources) != 1 || answer.Sources[0].ReuseModelID != 0 {
		t.Fatalf("root selection = %d %s", rec.Code, rec.Body)
	}
	managed := f.get(fmt.Sprintf("/api/v1/inference-templates/weight-models?template_id=%d&spec_source=community&spec_name=%s", release.TemplateID, url.QueryEscape(release.LocalSpecName)), true)
	var reviewed dto.TemplateWeightModels
	if managed.Code != http.StatusOK || json.Unmarshal(managed.Body.Bytes(), &reviewed) != nil || len(reviewed.Models) != 0 ||
		len(reviewed.Sources) != 1 || reviewed.Sources[0].ReuseModelID != 0 {
		t.Fatalf("managed selection = %d %s", managed.Code, managed.Body)
	}
	list := f.get("/api/v1/inference-templates?page=1&page_size=50", true)
	states := masterStateWire(t, list.Body.Bytes())
	if list.Code != http.StatusOK || states[deploymentFlatFixture().ModelID] != `"unregistered"` || states["acme/market"] != `"unregistered"` {
		t.Fatalf("unchecked root counted as artifact: %d %v", list.Code, states)
	}
}
