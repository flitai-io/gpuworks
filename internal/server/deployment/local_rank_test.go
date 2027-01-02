package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/inferenceapi"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/pkg/model/modelmetadata"
)

func TestLocalRankCandidateDoesNotRelaxArtifactMatching(t *testing.T) {
	source := weightSource{Provider: "modelscope", RepoID: "Acme/Pack", Revision: "v2", Subfolder: "rank${NODE_RANK}"}
	root := store.Model{Source: "local", SourceID: "acme/pack", Revision: "local"}
	if !LocalRankCandidate(source, &root, false) || TemplateWeightMatchesModel(source, &root) || TemplateWeightOffersModel(source, &root) {
		t.Fatal("a local directory is a candidate for inspection, not a rank artifact")
	}
	if LocalRankCandidate(source, &root, true) {
		t.Fatal("managed templates cannot inspect local roots")
	}
	for _, tc := range []struct {
		name   string
		change func(*weightSource, *store.Model)
	}{
		{"nested ranks", func(s *weightSource, _ *store.Model) { s.Subfolder = "weights/rank${NODE_RANK}" }},
		{"ordinary model", func(s *weightSource, _ *store.Model) { s.Subfolder = "" }},
		{"constant subfolder", func(s *weightSource, _ *store.Model) { s.Subfolder = "weights" }},
		{"whole repository", func(_ *weightSource, m *store.Model) { m.Source = "modelscope" }},
		{"different model", func(_ *weightSource, m *store.Model) { m.SourceID = "Acme/Other" }},
		{"known different revision", func(_ *weightSource, m *store.Model) { m.Revision = "v1" }},
		{"already split", func(_ *weightSource, m *store.Model) { m.ArtifactSubfolder = "rank0" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, m := source, root
			tc.change(&s, &m)
			if LocalRankCandidate(s, &m, false) {
				t.Fatal("must use original path")
			}
		})
	}
}

// Same registration facts as model_local_register.go and the model.inspect_dir
// wire contract asserted by agent/modelscan/inspect_rank_test.go. The fixture is
// the real template resolver's rankScopedTemplate; no network or model payload.
func localRankFixture(t *testing.T) (*Service, *store.Model, templateSelection) {
	t.Helper()
	st, s, id := rankScopedTemplate(t, "local_rank_root")
	root, err := st.UpsertModel(&store.Model{Source: "local", SourceID: "Acme/Deploy-TP3", Revision: "local", Name: "my local pack", WeightBytes: 15 << 30})
	if err != nil {
		t.Fatal(err)
	}
	node, err := st.RegisterNode("holder", store.HashToken("holder"), "holder")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.RegisterModelFile(store.FileRef{NodeID: node.ID, StorageID: st.DefaultLocalStorageID(), ModelID: root.ID}, "/models/pack", root.WeightBytes); err != nil {
		t.Fatal(err)
	}
	req := dto.DeployRequest{TemplateID: id, TemplateSpecName: "fp8-balanced", NNodes: 3}
	sel, err := s.evaluateTemplateSelection(&req, templateHardware{GPU: chipmatch.GPU{Name: "H100", Vendor: "nvidia", CC: 9.0}}, false)
	if err != nil {
		t.Fatal(err)
	}
	return s, root, sel
}

func localRankInspection() modelmetadata.DirInspection {
	in := modelmetadata.DirInspection{
		Path: "/models/pack", SizeBytes: 15 << 30,
		Report:   modelmetadata.Report{Entries: []modelmetadata.Entry{{Path: ".", Format: "dsw", Incomplete: true, DeclaredFilesPresent: true}}},
		Findings: []modelmetadata.Finding{{Check: "unknown_task"}},
	}
	for rank := range 3 {
		in.RankDirectories = append(in.RankDirectories, modelmetadata.RankDirectory{Rank: rank, Subfolder: fmt.Sprintf("rank%d", rank), SizeBytes: int64(6-rank) << 30})
	}
	return in
}

func TestLocalRankPlanningReadsOnlyAndPersistsChildrenOnly(t *testing.T) {
	s, root, sel := localRankFixture(t)
	var calls int
	s.d.CallNode = func(_ context.Context, uuid, method string, body any) (json.RawMessage, error) {
		calls++
		if uuid != "holder" || method != proto.RPCModelInspectDir {
			t.Fatalf("unexpected RPC %s %s", uuid, method)
		}
		payload, _ := json.Marshal(body)
		var req struct {
			Path  string
			Local bool `json:"local_registration"`
		}
		if json.Unmarshal(payload, &req) != nil || req.Path != "/models/pack" || !req.Local {
			t.Fatalf("unexpected inspection: %s", payload)
		}
		return json.Marshal(localRankInspection())
	}
	model, err := s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &sel, sel.Model.ID)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 0 || model.ID != root.ID || model.WeightBytes != 5<<30 || model.ArtifactSubfolder != "rank0" || model.Revision != "local" || len(sel.RankWeights) != 3 {
		t.Fatalf("preview read node or used whole pack: calls=%d id=%d bytes=%d ranks=%v", calls, model.ID, model.WeightBytes, sel.RankWeights)
	}
	if model.Arch != sel.Model.Architecture || model.ContextLength != sel.Model.ContextLength || model.QuantLabel != sel.Spec.Quantization {
		t.Fatal("a preconverted directory without config needs template estimation data")
	}
	holder, err := s.d.Store.NodeByUUID("holder")
	if err != nil {
		t.Fatal(err)
	}
	facts, err := s.evaluateWeightFacts(model, sel, holder)
	if err != nil || len(facts.Present) != 1 || facts.Present[0].SizeBytes != model.WeightBytes {
		t.Fatalf("preview must count the rank once: %+v, %v", facts.Present, err)
	}
	for i, w := range sel.RankWeights {
		if w.LocalRootID != root.ID || w.StoreModelID != root.ID || w.LocalBytes != 5<<30 || w.Subfolder != fmt.Sprintf("rank%d", i) {
			t.Fatalf("planning binding %d = %+v", i, w)
		}
	}
	c := &createState{ctx: t.Context(), s: s, model: model, selection: sel, req: &dto.DeployRequest{Image: "example/runner:1"}}
	if err := c.inspectLocalRanks(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("inspected %d times", calls)
	}
	c.model, c.templateConfig, err = s.initTemplateModelInferenceConfig(&c.selection, c.model)
	if err != nil {
		t.Fatal(err)
	}
	spec := c.templateDeploymentSpec()
	if spec.PrimaryModel.ID != 0 || spec.ModelID != 0 || len(spec.ExtraModels) != 0 || spec.LocalRanks == nil || spec.LocalRanks.Root.ID != root.ID || len(spec.LocalRanks.Files) != 1 || len(spec.LocalRanks.Models) != 3 || spec.LocalRanks.Models[0] != c.model {
		t.Fatalf("unexpected pending models: %+v", spec)
	}
	for i, m := range spec.LocalRanks.Models {
		if m.ID != 0 || m.WeightBytes != int64(6-i)<<30 || m.Revision != root.Revision || (i > 0 && m != c.selection.pendingRankModels[i]) {
			t.Fatalf("pending rank %d = %+v", i, m)
		}
	}
	rows, err := s.d.Store.ListModels()
	if err != nil || len(rows) != 1 || rows[0].ID != root.ID || rows[0].WeightBytes != 15<<30 || rows[0].ArtifactSubfolder != "" {
		t.Fatal("preparation must leave the root unchanged and register no child")
	}
	tenant := s.d.Store.InTenant(store.DefaultTenantID)
	dep, err := tenant.CreateDeploymentFromTemplate(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), &store.Deployment{OwnerAccountID: 1, Name: "local", ServedName: "local", ModelID: root.ID}, nil, spec)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := deploy.DecodeCatalogSelection([]byte(dep.CatalogSelectionSnapshot))
	if err != nil || len(planned.RankWeights) != 3 || dep.ModelID == root.ID || dep.ModelID != planned.RankWeights[0].StoreModelID {
		t.Fatalf("bad committed snapshot: %v", err)
	}
	for i, w := range planned.RankWeights {
		if w.StoreModelID == root.ID || w.StoreModelID != spec.LocalRanks.Models[i].ID || w.LocalRootID != root.ID || w.LocalBytes != int64(6-i)<<30 {
			t.Fatalf("bad committed rank %+v", w)
		}
	}
	visible, err := s.d.Store.VisibleModels()
	if err != nil || len(visible) != 1 || visible[0].ID != root.ID || visible[0].WeightBytes != root.WeightBytes {
		t.Fatalf("root changed after commit: %+v %v", visible, err)
	}
	// Reuse only the children owned by this directory, even for a public
	// template of the same repository. No internal ID is a public choice.
	again := sel
	reused, err := s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &again, sel.Model.ID)
	if err != nil || reused.ID != dep.ModelID || calls != 1 {
		t.Fatalf("reuse failed: %v", err)
	}
	for i, w := range again.RankWeights {
		if w != planned.RankWeights[i] {
			t.Fatalf("rank %d changed: %+v", i, w)
		}
	}
	if _, err = s.resolveDeploymentModelFromTemplate(t.Context(), dep.ModelID, &again, sel.Model.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("accepted internal model ID: %v", err)
	}
	if _, err := s.featurePreviewModel(dep.ModelID, again); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("accepted internal ID on a failed placement: %v", err)
	}
	mount := func(id uint) error {
		return s.ValidateMountModels(&dto.DeployRequest{ContainerOverrides: map[string]any{
			"extra_mounts": []any{map[string]any{"model_id": id, "container_path": "/draft"}},
		}})
	}
	if err := mount(dep.ModelID); !containsProductCode(err, messages.ErrorMountModelNotFound) {
		t.Fatalf("accepted internal ID as extra mount: %v", err)
	}
	if err := mount(root.ID); err != nil {
		t.Fatalf("independent root mount: %v", err)
	}
}

func TestLocalRankInspectionRefusesIncompleteOrUntrustedFiles(t *testing.T) {
	s, root, sel := localRankFixture(t)
	for _, tc := range []struct {
		name   string
		change func(*modelmetadata.DirInspection)
	}{
		{"missing evidence", func(i *modelmetadata.DirInspection) { i.RankDirectories = nil }},
		{"missing rank", func(i *modelmetadata.DirInspection) { i.RankDirectories = i.RankDirectories[:2] }},
		{"wrong folder", func(i *modelmetadata.DirInspection) { i.RankDirectories[1].Subfolder = "different" }},
		{"duplicate rank", func(i *modelmetadata.DirInspection) { i.RankDirectories[2].Rank = 1 }},
		{"empty", func(i *modelmetadata.DirInspection) { i.RankDirectories[1].SizeBytes = 0 }},
		{"wrong revision", func(i *modelmetadata.DirInspection) { i.RankRevision = "other" }},
		{"different revisions", func(i *modelmetadata.DirInspection) {
			i.RankDirectories = nil
			i.RankFinding = &modelmetadata.Finding{Check: modelmetadata.CheckRankRevisionConflict, Path: "rank1"}
		}},
		{"different directory", func(i *modelmetadata.DirInspection) { i.Path = "/elsewhere" }},
		{"invalid companion", func(i *modelmetadata.DirInspection) {
			i.Findings = []modelmetadata.Finding{{Check: "invalid_gguf", Path: "rank1/model.gguf", Detail: "private details"}}
		}},
		{"unfinished", func(i *modelmetadata.DirInspection) {
			i.Findings = []modelmetadata.Finding{{Check: modelmetadata.CheckUnfinishedDownload}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := localRankInspection()
			tc.change(&in)
			s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) { return json.Marshal(in) }
			c := &createState{s: s, ctx: t.Context(), selection: sel}
			var err error
			c.model, err = s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &c.selection, sel.Model.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err = c.inspectLocalRanks(); !containsProductCode(err, messages.ErrorLocalRankWeightsInvalid) {
				t.Fatalf("inspection error = %v", err)
			}
			params := ProductMessage(err).Params
			if params["node"] != "holder" || params["path"] != nil || params["detail"] != nil {
				t.Fatalf("unsafe or incomplete evidence: %+v", params)
			}
			if in.RankFinding != nil && (params["reason"] != "revision_conflict" || params["rank"] != 1 || params["check"] != in.RankFinding.Check) {
				t.Fatalf("missing conflict rank: %+v", params)
			}
			if in.Findings[0].Check == "invalid_gguf" && (params["rank"] != 1 || params["check"] != "invalid_gguf") {
				t.Fatalf("missing companion check: %+v", params)
			}
		})
	}
	c := &createState{s: s, ctx: t.Context(), selection: sel}
	var err error
	c.model, err = s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &c.selection, sel.Model.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) { return nil, context.Canceled }
	if err := c.inspectLocalRanks(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation hidden: %v", err)
	}
}

func TestLocalRankValidatesEverySource(t *testing.T) {
	s, root, sel := localRankFixture(t)
	st := s.d.Store
	node, err := st.RegisterNode("other", store.HashToken("other"), "other")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.RegisterModelFile(store.FileRef{NodeID: node.ID, StorageID: st.DefaultLocalStorageID(), ModelID: root.ID}, "/models/pack", root.WeightBytes); err != nil {
		t.Fatal(err)
	}
	c := &createState{s: s, ctx: t.Context(), selection: sel}
	c.model, err = s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &c.selection, sel.Model.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.d.CallNode = func(_ context.Context, uuid, method string, params any) (json.RawMessage, error) {
		in := localRankInspection()
		if uuid == "other" {
			in.RankDirectories[1].SizeBytes++
		}
		return json.Marshal(in)
	}
	err = c.inspectLocalRanks()
	if !containsProductCode(err, messages.ErrorLocalRankWeightsInvalid) {
		t.Fatalf("ignored conflicting source: %v", err)
	}
	params := ProductMessage(err).Params
	other, _ := params["compared_with"].(map[string]any)
	if params["node"] != "other" || params["rank"] != 1 || params["expected_bytes"] != int64(5<<30) ||
		params["actual_bytes"] != int64(5<<30)+1 || other["node"] != "holder" {
		t.Fatalf("missing source comparison: %+v", params)
	}
	if rows, err := st.ListModels(); err != nil || len(rows) != 1 {
		t.Fatal("failed inspection registered artifacts")
	}
}

func TestLocalRankForecastReadsEachTargetArtifact(t *testing.T) {
	rig := newForecastRig(t)
	a := rig.node("first", true, nil)
	b := rig.node("second", true, nil)
	rig.holdsModel(a)
	second, err := rig.st.UpsertModel(&store.Model{Source: "local", SourceID: "org/model", Revision: "local", ArtifactSubfolder: "rank1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rig.st.UpsertModelFile(&store.ModelFile{ModelID: second.ID, NodeID: b.ID, State: proto.MFPresent, Path: "/models/second"}); err != nil {
		t.Fatal(err)
	}
	// An edit has only the stored bindings. It must not ask the current
	// template to resolve them, or ask the second node for the first rank.
	selection := restoreTemplateSelection(deploy.CatalogSelection{RankWeights: []deploy.RankWeight{
		{Rank: 0, StoreModelID: rig.model.ID}, {Rank: 1, StoreModelID: second.ID},
	}})
	weights, err := rig.h.weightTargets(selection, rig.model, nil, []*store.Node{a, b})
	if err != nil {
		t.Fatal(err)
	}
	facts := rig.h.evaluateNodeAcquisition(t.Context(), []string{a.UUID, b.UUID}, forecastImage, nil, weights, store.SourceRules{}, nil)
	if len(facts) != 2 || facts[0].WeightsPlan != forecastPresent || facts[1].WeightsPlan != forecastPresent {
		t.Fatalf("a node already has its rank, got %+v", facts)
	}
	facts = rig.h.evaluateNodeAcquisition(t.Context(), []string{"ghost", b.UUID}, forecastImage, nil, weights, store.SourceRules{}, nil)
	if len(facts) != 1 || facts[0].NodeUUID != b.UUID || facts[0].WeightsPlan != forecastPresent || !facts[0].WeightsPresent {
		t.Fatalf("missing first node shifted the second node's binding: %+v", facts)
	}
}

func TestLocalRankCommitConflicts(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{store.ErrStateChanged, messages.ErrorStateChanged},
		{&store.ModelRegisteredError{Model: &store.Model{ID: 8, Name: "independent"}}, messages.ErrorModelAlreadyRegistered},
		{store.ErrCacheDeletionPending, messages.ErrorCacheDeletionPending},
	} {
		err := CreateRowError(tc.err)
		if KindOf(err) != KindConflict || !errors.Is(err, tc.err) || !containsProductCode(err, tc.code) {
			t.Fatalf("unexpected rank commit error: %v", err)
		}
	}
}

func TestLocalRankCannotSubstituteForChosenProviderOrUnboundedGroup(t *testing.T) {
	s, root, sel := localRankFixture(t)
	explicit := sel
	explicit.ExplicitProvider = true
	_, err := s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &explicit, sel.Model.ID)
	if !containsProductCode(err, messages.ErrorRankWeightsModelNotRankZero) {
		t.Fatalf("public provider silently replaced with a local one: %v", err)
	}
	oversized := sel
	oversized.WeightRanks = 1 << 20
	_, err = s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &oversized, sel.Model.ID)
	if !containsProductCode(err, messages.ErrorPreflightMaximumNodes) {
		t.Fatalf("unbounded rank group: %v", err)
	}
	// DeploymentTemplate.Managed is true for both a release and a private
	// derivative. Only an unmanaged deployment can inspect the directory.
	for _, privateID := range []uint{0, sel.Spec.ID} {
		s.target = &store.DeploymentTemplate{Model: *sel.Model, PrivateID: privateID}
		s.target.Release.ID = 1
		c := &createState{s: s, ctx: t.Context(), selection: sel, req: &dto.DeployRequest{ModelID: root.ID, TemplateID: sel.Model.ID}}
		if err := c.resolveModel(); KindOf(err) != KindInvalid || !containsProductCode(err, messages.ErrorRankWeightsModelNotRankZero) {
			t.Fatalf("private id %d, refused with %v", privateID, err)
		}
		checkNoRankWrites(t, s.d.Store, 1)
	}
}

func TestLocalRankPlanUsesOnlyObservedRevision(t *testing.T) {
	s, root, sel := localRankFixture(t)
	const commit = "0123456789abcdef0123456789abcdef01234567"
	other, upper := strings.Repeat("b", 40), strings.ToUpper(commit)
	for _, tc := range []struct {
		name, declared, file, directory, want string
		conflict                              bool
	}{
		{"template alone", commit, "", "", "", false},
		{"registration placeholder", commit, "local", "", "", false},
		{"directory marker", commit, "", commit, commit, false},
		{"file record", commit, commit, "", commit, false},
		{"same commit", commit, commit, commit, commit, false},
		{"template in uppercase", upper, "", commit, commit, false},
		{"file in uppercase", commit, upper, commit, commit, false},
		{"directory in uppercase", commit, "", upper, commit, false},
		{"branch declaration", "main", "", commit, commit, false},
		{"file alias with concrete directory", "main", "master", commit, commit, false},
		{"matching file alias", "main", "main", commit, commit, false},
		{"different declared commit", other, "", commit, "", true},
		{"different observed commit", "main", other, commit, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &createState{s: s, ctx: t.Context(), selection: sel}
			c.selection.Weight.Revision = tc.declared
			declared, err := json.Marshal([]weightSource{c.selection.Weight})
			if err != nil {
				t.Fatal(err)
			}
			c.selection.Spec.WeightSources = string(declared)
			c.model, err = s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &c.selection, sel.Model.ID)
			if err != nil {
				t.Fatal(err)
			}
			c.selection.localRanks.files[0].Revision = tc.file
			s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
				in := localRankInspection()
				in.RankRevision = tc.directory
				return json.Marshal(in)
			}
			err = c.inspectLocalRanks()
			if tc.conflict {
				if !containsProductCode(err, messages.ErrorLocalRankWeightsInvalid) || ProductMessage(err).Params["reason"] != "revision_conflict" {
					t.Fatalf("expected a version conflict, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var spec store.TemplateDeploymentSpec
			c.bindLocalRanks(&spec)
			if spec.LocalRanks.ObservedRevision != tc.want || c.model.Revision != "local" {
				t.Fatalf("observed %q, identity %q", spec.LocalRanks.ObservedRevision, c.model.Revision)
			}
		})
	}
}

func TestLocalRankRefusesSharedDownloadBeforeCommit(t *testing.T) {
	f := newTemplateStorageFixture(t, proto.StorageNFS, true, true, true, false)
	c := createState{s: f.h, model: &store.Model{Source: "local", ArtifactSubfolder: "rank0"},
		selection: templateSelection{localRanks: &localRankWeights{}},
		req:       &dto.DeployRequest{ModelSource: &dto.ModelSource{StorageID: f.nfs.ID}}}
	if err := c.admitWeights(); !containsProductCode(err, messages.ErrorAcquisitionCandidateStale) {
		t.Fatalf("stale shared destination: %v", err)
	}
}

func TestLocalRankReuseReadsCurrentInferenceConfig(t *testing.T) {
	s, root, sel := localRankFixture(t)
	s.d.CallNode = func(context.Context, string, string, any) (json.RawMessage, error) {
		return json.Marshal(localRankInspection())
	}
	tenant := s.d.Store.InTenant(store.DefaultTenantID)
	by := store.SystemAudit(store.AuditSourceSeed, "tests.prepare")
	create := func(name string) (*store.Deployment, *store.Model) {
		t.Helper()
		c := &createState{ctx: t.Context(), s: s, selection: sel, req: &dto.DeployRequest{Image: "example/runner:1"}}
		model, err := s.resolveDeploymentModelFromTemplate(t.Context(), root.ID, &c.selection, sel.Model.ID)
		if err != nil {
			t.Fatal(err)
		}
		c.model = model
		if err := c.inspectLocalRanks(); err != nil {
			t.Fatal(err)
		}
		c.model, c.templateConfig, err = s.initTemplateModelInferenceConfig(&c.selection, c.model)
		if err != nil {
			t.Fatal(err)
		}
		dep, err := tenant.CreateDeploymentFromTemplate(by, &store.Deployment{OwnerAccountID: 1, Name: name, ServedName: name, ModelID: root.ID}, nil, c.templateDeploymentSpec())
		if err != nil {
			t.Fatal(err)
		}
		return dep, model
	}

	chat := `[{"inputs":[],"request_encoding":"json","type":"openai.chat","endpoint":"/v1/chat/completions","mode":"stream"}]`
	if _, err := s.d.Store.SetModelInferenceConfigAudited(t.Context(), by, root.ID, chat, `["text","image"]`); err != nil {
		t.Fatal(err)
	}
	first, _ := create("first")
	checkLive := func(id uint, endpoint string) {
		t.Helper()
		contract := inferenceapi.ResolveModelContract(s.d.Store, id)
		if len(contract.Operations) != 1 || contract.Operations[0].Endpoint != endpoint {
			t.Errorf("expected live endpoint %q, got %+v", endpoint, contract.Operations)
		}
	}
	checkLive(first.ModelID, "/v1/chat/completions")
	edited, err := s.d.Store.SetModelInferenceConfigAudited(t.Context(), by, root.ID, `[{"type":"openai.embeddings"}]`, `["text"]`)
	if err != nil {
		t.Fatal(err)
	}
	checkLive(first.ModelID, "/v1/embeddings")
	second, resolved := create("second")
	checkLive(second.ModelID, "/v1/embeddings")
	next, err := deploy.DecodeCatalogSelection([]byte(second.CatalogSelectionSnapshot))
	if err != nil {
		t.Fatal(err)
	}
	if second.ModelID != first.ModelID || resolved.InputModalities != edited.InputModalities || !strings.Contains(string(next.APIContract), "/v1/embeddings") {
		t.Fatalf("expected reused weights with updated config, model=%d modalities=%s contract=%s", second.ModelID, resolved.InputModalities, next.APIContract)
	}
	existing, err := tenant.Deployment(first.ID)
	if err != nil || existing.CatalogSelectionSnapshot != first.CatalogSelectionSnapshot || strings.Contains(first.CatalogSelectionSnapshot, "/v1/embeddings") {
		t.Fatalf("first deployment changed after edit: %v", err)
	}
}
