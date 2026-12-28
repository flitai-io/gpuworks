package marketplace

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/distribution"
	"gpuworks.ai/gpuworks/internal/server/distribution/officialspec"
	ic "gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const draftID = "a/draft"

// Exercise the client with independently signed platform and official
// claims. The component sorts before the primary in the native archive.
func componentRelease(t *testing.T, a *authority, format string) []byte {
	t.Helper()
	original, err := splitArtifact(fixture(t, "signed/P1-R12.gpuworks-catalog.tar.gz"))
	check(t, err)
	pkg, err := ic.LoadPackage(original.files)
	check(t, err)
	doc := pkg.Catalog
	doc.Models = append(doc.Models, ic.InferenceModel{ModelID: draftID, DisplayTitle: "Test Draft"})
	model := &doc.Models[0]
	spec := &model.Specs[0]
	spec.Args = append(spec.Args, "--draft-model", "/models/draft")
	spec.Components = []ic.Component{
		{Name: "target", Role: "primary", MountPath: "/models/target", Weights: spec.Weights, WeightBytes: spec.WeightBytes},
		{Name: "draft", Role: "speculative_draft", ModelID: draftID, MountPath: "/models/draft", WeightBytes: 4096,
			Weights: ic.Weights{Quantization: "bf16", Sources: []ic.WeightSource{{Provider: "huggingface", RepoID: draftID}}}},
	}
	tree := fstest.MapFS{}
	primary := original.model
	if format == "yaml" {
		spec.Assets = nil
		primary = "model.yaml"
		body, err := ic.MarshalYAML(doc)
		check(t, err)
		tree[primary] = &fstest.MapFile{Data: body}
	} else {
		const asset = "models/qwen/qwen3-8b/assets/sampling.json"
		files, err := ic.BuildPackageFS("1970-01-01T00:00:00Z", doc, map[string][]byte{asset: original.files[asset].Data})
		check(t, err)
		check(t, fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return err
			}
			data, err := fs.ReadFile(files, name)
			tree[name] = &fstest.MapFile{Data: data}
			return err
		}))
	}
	declared := officialspec.Manifest{Source: "official", HubID: "flitai", ReleaseID: "release-draft", Version: "v1",
		ModelKey: model.ModelID, SpecName: spec.Name, Risks: []officialspec.Risk{}}
	m, _, _, err := officialspec.Reconstruct(doc, tree, declared)
	check(t, err)
	declared.Source = "community"
	if _, _, _, err := officialspec.Reconstruct(doc, tree, declared); err == nil {
		t.Fatal("ordinary publisher may not ship extra models")
	}
	pub, key := keyPair(t)
	a.keys.Keys = append(a.keys.Keys, onlineKey{ID: "platform", Public: b64.EncodeToString(pub), Purpose: releasePurpose,
		Status: "active", NotBefore: testNow.Add(-time.Hour), ExpiresAt: testNow.Add(time.Hour)})
	var env envelope
	check(t, json.Unmarshal(signForTest(t, releasePurpose, "platform", key, m), &env))
	payload, err := decode64(env.Payload)
	check(t, err)
	proofKey, proofSecret := keyPair(t)
	a.hub.Official = distribution.Keys{"proof": proofKey}
	binding := officialspec.Binding{Channel: "nightly", ChannelVersion: "test", PackageDigest: digest([]byte("catalog"))[7:],
		PublisherID: m.PublisherID, PlanID: m.PlanID, ReleaseID: m.ReleaseID, Version: m.Version, Model: m.ModelKey,
		Spec: m.SpecName, ConfigSHA: m.ConfigSHA, ManifestSHA: digest(payload)}
	check(t, json.Unmarshal(signForTest(t, officialspec.Purpose, "proof", proofSecret, binding), &env.Official))
	data := reassemble(t, env, tree[primary].Data)
	if format == "yaml" {
		return data
	}
	tree[primary].Data = data
	var buf bytes.Buffer
	check(t, ic.PackPackage(&buf, tree))
	return buf.Bytes()
}

func TestOfficialComponentImport(t *testing.T) {
	for _, format := range []string{"yaml", "tar.gz"} {
		t.Run(format, func(t *testing.T) {
			ctx := t.Context()
			db := testDB(t, ":memory:")
			a := newAuthority(t)
			raw := componentRelease(t, &a, format)
			s := a.service(t, db)
			check(t, s.ImportKeys(ctx, "flitai", a.certificate(t, a.keys)))
			p := NewPreviews(s, db, deployment.CommunityInventory{Store: db})
			files, err := packages.New(t.TempDir())
			check(t, err)
			p.imports = NewLocalImports(db, files, nil)
			preview, err := p.Offline(ctx, Viewer{Account: 7, Tenant: 1}, raw)
			check(t, err)
			m := preview.Manifest
			detail := Detail{Manifest: m, Format: format}
			if spec := detail.declaredSpec(preview.YAML); spec == nil || len(spec.Components) != 2 || spec.Components[1].ModelID != draftID {
				t.Fatal("preview lost the draft")
			}
			in := dto.CommunityImport{PreviewToken: preview.Token, AcceptedRiskIDs: []string{}, Intent: "import_only"}
			for _, r := range preview.Risks {
				if r.Level == "high" {
					in.AcceptedRiskIDs = append(in.AcceptedRiskIDs, r.ID)
				}
			}
			body, err := json.Marshal(in)
			check(t, err)
			got, err := p.ConfirmFile(ctx, 7, 1, false, "import", "", body, raw)
			check(t, err)
			draft, err := db.ComponentInferenceModel(draftID)
			check(t, err)
			if draft.DisplayTitle != "Test Draft" || len(draft.Specs) != 0 {
				t.Fatal("wrong component metadata")
			}
			tenant := db.InTenant(1)
			if _, err := tenant.VisibleInferenceModel(7, draftID); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("component was exposed as a separate deployment", err)
			}
			rel, err := db.CommunityArtifact(ctx, m.HubID, m.PlanID, got.ReleaseID)
			check(t, err)
			if rel == nil {
				t.Fatal("missing installed release")
			}
			local, err := tenant.DeploymentTemplate(ctx, 7, rel.TemplateID, store.CommunitySpecSource, rel.LocalSpecName, "")
			check(t, err)
			_, err = p.VerifyDeployment(ctx, deployment.ReviewRequest{Caller: deployment.Caller{Account: 7, Tenant: 1}, Template: local})
			check(t, err)
			lib := ic.NewLibrary(&sync.Mutex{}, db, files, func() time.Time { return testNow }, nil)
			clone, err := lib.PrivateCopy(&ic.Change{}, local.Release, MaxArtifactBytes)
			check(t, err)
			if clone.ModelID == m.ModelKey || clone.Specs[0].Components != local.Model.Specs[0].Components {
				t.Fatal("private copy changed component bindings")
			}
		})
	}
}
