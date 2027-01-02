package deployment

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestLocalRankCandidateDistinguishesAliasesAndCommits(t *testing.T) {
	commit := strings.Repeat("a", 40)
	source := weightSource{Provider: "modelscope", RepoID: "Acme/Pack", Subfolder: "rank${NODE_RANK}"}
	for _, tc := range []struct {
		want, have string
		allow      bool
	}{
		{"main", commit, true},
		{strings.ToUpper(commit), commit, true},
		{"stable", "Stable", false},
		{strings.Repeat("b", 40), commit, false},
	} {
		source.Revision = tc.want
		model := &store.Model{Source: "local", SourceID: source.RepoID, Revision: tc.have}
		if got := LocalRankCandidate(source, model, false); got != tc.allow {
			t.Errorf("declaration=%q, registration=%q, offered=%t", tc.want, tc.have, got)
		}
	}
}

// ADR 0018's preferred public registration is independent of the local
// directory the user explicitly selected under ADR 0076.
func TestLocalRankUnspecifiedRevisionIgnoresPublicArtifact(t *testing.T) {
	s, root, sel := localRankFixture(t)
	if _, err := s.d.Store.UpsertModel(&store.Model{Source: "modelscope", SourceID: root.SourceID, ArtifactSubfolder: "rank0", Revision: strings.Repeat("a", 40)}); err != nil {
		t.Fatal(err)
	}
	sel.Spec.WeightSources = `[{"provider":"modelscope","repo_id":"Acme/Deploy-TP3","subfolder":"rank${NODE_RANK}"}]`
	var err error
	sel.Weight, err = s.selectWeightSource(*sel.Spec, 0, nil)
	if err != nil || sel.Weight.Revision != strings.Repeat("a", 40) {
		t.Fatalf("public resolution: %+v, %v", sel.Weight, err)
	}
	model, err := s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &sel, sel.Model.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
		in := localRankInspection()
		in.RankRevision = strings.Repeat("B", 40) // the store gets the one spelling it compares
		return json.Marshal(in)
	}
	c := &createState{s: s, ctx: t.Context(), selection: sel, model: model}
	if err = c.inspectLocalRanks(); err != nil || sel.localRanks.observedRevision != strings.Repeat("b", 40) {
		t.Fatalf("inherited public revision: %v", err)
	}
}

func TestRankScopedModelScopeQuickRegistrationMatchesDeclaration(t *testing.T) {
	s, req := localRankRequest(t)
	st := s.d.Store
	source := weightSource{Provider: "modelscope", RepoID: "Acme/Deploy-TP3", Revision: "main", Subfolder: "rank${NODE_RANK}"}
	raw, err := json.Marshal([]weightSource{source})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.DB().Model(&store.InferenceSpecRow{}).Where("name = ?", req.TemplateSpecName).Update("weight_sources", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	model, created, err := NewModelRegistrar(st, nil, nil).Quick(QuickModel{
		Source: source.Provider, SourceID: source.RepoID, Revision: source.Revision, ArtifactSubfolder: source.Subfolder,
	})
	if err != nil || !created || model.Revision != "master" || model.ArtifactSubfolder != "rank0" {
		t.Fatalf("registration: %+v, %v", model, err)
	}
	if !TemplateWeightOffersModel(source, model) {
		t.Error("registered artifact missing among the template's choices")
	}
	source.Provider = "huggingface"
	if TemplateWeightOffersModel(source, model) {
		t.Error("ModelScope's branch alias affected a Hugging Face declaration")
	}
	req.ModelID = model.ID
	req.ModelSource = &dto.ModelSource{Provider: model.Source}
	resp, err := s.EvaluateAs(t.Context(), testCaller, dto.EvaluateRequest{DeployRequest: req})
	if err != nil || len(resp.Errors) != 0 {
		t.Errorf("evaluation: %v, fields=%+v", err, resp.Errors)
	}
	dep, err := s.Create(t.Context(), testCaller, req)
	if err != nil || dep.ModelID != model.ID {
		t.Fatalf("deployment did not bind the registered artifact: %v", err)
	}
}

func TestRankScopedModelScopeUsesRegisteredBranchSpelling(t *testing.T) {
	s, _ := localRankRequest(t)
	original := &store.InferenceModel{ModelID: "Acme/Deploy-TP3"}
	source := weightSource{Provider: "modelscope", RepoID: original.ModelID, Subfolder: "rank1", Revision: "main"}
	lookup := func(wantID uint, wantRevision string) {
		t.Helper()
		got, err := s.templateWeightForPlanning(source, original, "vllm", "bf16", 42, 0, nil, true, true)
		if err != nil || got.ID != wantID || got.Revision != wantRevision {
			t.Fatalf("lookup %q: %+v %v", source.Revision, got, err)
		}
	}
	lookup(0, "master")
	legacy, err := s.d.Store.UpsertModel(&store.Model{Source: source.Provider, SourceID: source.RepoID, ArtifactSubfolder: source.Subfolder, Revision: "main", Name: "legacy"})
	if err != nil {
		t.Fatal(err)
	}
	lookup(legacy.ID, "main")
	source.Revision = "master"
	lookup(legacy.ID, "main")
	current, err := s.d.Store.UpsertModel(&store.Model{Source: source.Provider, SourceID: source.RepoID, ArtifactSubfolder: source.Subfolder, Revision: "master", Name: "current"})
	if err != nil {
		t.Fatal(err)
	}
	lookup(current.ID, "master")
	source.Revision = "main"
	lookup(legacy.ID, "main")
	source.Revision = "release"
	lookup(0, "release")
}
