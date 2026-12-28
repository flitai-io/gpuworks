package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/chipmatch"
	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/imagecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog/packages"
	"gpuworks.ai/gpuworks/internal/server/marketplace"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	for route, cases := range catalogAuditCases {
		auditCases[route] = cases
	}
}

func addAuditImageSeriesAndVersion(t *testing.T, st *store.Store, source, seriesName, ref string) (*store.ImageSeries, *store.Image) {
	t.Helper()
	series, err := st.UpsertImageSeries(&store.ImageSeries{
		Name: seriesName, Engine: "vllm", Purpose: store.ImagePurposeInference, Framework: "cuda", Source: source, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	img, err := st.UpsertImage(&store.Image{
		SeriesID: series.ID, Name: "v1", Engine: "vllm", Framework: "cuda", FrameworkVersion: "12.4",
		Arch: "amd64", ImageRef: ref, Source: source, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return series, img
}

func imageObject(img *store.Image) auditCaseObject {
	return auditCaseObject{kind: "image", id: strconv.FormatUint(uint64(img.ID), 10), name: img.ImageRef}
}

func imageSeriesObject(s *store.ImageSeries) auditCaseObject {
	return auditCaseObject{kind: "image_series", id: strconv.FormatUint(uint64(s.ID), 10), name: s.Name}
}

func addAuditUserTemplate(t *testing.T, st *store.Store, modelID, specName string) *store.InferenceModel {
	t.Helper()
	model := store.InferenceModel{
		ModelID: modelID, Source: "user", DisplayTitle: "Audit Template",
		Specs: []store.InferenceSpecRow{{
			Source: "user", Name: specName, Engine: "vllm", Image: "vllm/vllm-openai:v0.10.0",
			Quantization: "bf16", WeightSources: `[{"provider":"huggingface","repo_id":"` + modelID + `"}]`,
			GPUs: `{"vendor":"nvidia"}`,
		}},
	}
	if err := st.ImportUserInferenceCatalog([]store.InferenceModel{model}, false); err != nil {
		t.Fatal(err)
	}
	got, err := st.InferenceModelByModelID(modelID)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func templateObject(m *store.InferenceModel) auditCaseObject {
	return auditCaseObject{kind: "inference_template", id: strconv.FormatUint(uint64(m.ID), 10), name: m.ModelID}
}

func wireAuditMarketplace(t *testing.T, rig *tokenRig) *packages.Store {
	return wireAuditMarketplaceWith(t, rig, deployment.CommunityInventory{Store: rig.st})
}

func wireAuditMarketplaceWith(t *testing.T, rig *tokenRig, inv marketplace.Inventory) *packages.Store {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"trust.json", "keys.json", "revocations.json"} {
		data := communityFixture(t, name)
		if name == "trust.json" {
			var cfg map[string]json.RawMessage
			if err := json.Unmarshal(data, &cfg); err != nil {
				t.Fatal(err)
			}
			delete(cfg, "test_only")
			var err error
			data, err = json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	pkgStore, err := packages.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := func() time.Time { return time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC) }
	cfg := marketplace.OfflineConfig{
		Directory: dir,
		Now:       now,
		Imports:   marketplace.NewLocalImports(rig.st, pkgStore, nil),
	}
	service, err := marketplace.OpenOffline(t.Context(), rig.st, inv, cfg)
	if err != nil || service == nil {
		t.Fatalf("open offline marketplace: %v", err)
	}
	rig.deps.CatalogPackages = pkgStore
	rig.deps.Outside.Marketplace = service
	rig.h = Router(rig.deps)
	return pkgStore
}

type auditReadyInventory struct{}

func (auditReadyInventory) CatalogGPUs(context.Context) ([]chipmatch.GPU, error) {
	return []chipmatch.GPU{{Vendor: "nvidia", Name: "NVIDIA H20"}}, nil
}
func (auditReadyInventory) CheckResources(context.Context, func(chipmatch.GPU) bool, *inferencecatalog.InferenceSpec, string, string) (dto.CommunityChecks, error) {
	return dto.CommunityChecks{}, nil
}
func (auditReadyInventory) Blockers(context.Context, inferencecatalog.InferenceModel, func(chipmatch.GPU) bool, bool) ([]string, error) {
	return nil, nil
}

func seedCommunityCopy(t *testing.T, st *store.Store, pkgStore *packages.Store) store.CommunityRelease {
	t.Helper()
	raw := communityFixture(t, filepath.Join("signed", "P2-R20.yaml"))
	sum := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
	model := store.InferenceModel{
		ModelID: "qwen/qwen3-8b", DisplayTitle: "Qwen3 8B",
		Specs: []store.InferenceSpecRow{{
			Name: "h20-bf16-vllm", Engine: "vllm", Image: "ghcr.io/tensor-notes/vllm-h20-custom:latest",
			Quantization: "bf16", WeightSources: `[{"provider":"huggingface","repo_id":"tensor-notes/Qwen3-8B-32k-patch"}]`,
			GPUs: `{"vendor":"nvidia"}`,
		}},
	}
	rel, _, err := st.StoreCommunitySpec(store.VerifiedCommunitySpec{
		HubID: "flitai", PlanID: "P2", ReleaseID: "R20", Version: "1.0.0",
		PublisherID: "pub-1", PublisherKind: "individual",
		ReceivedFileSHA: sum, ManifestSHA: sum,
		Manifest: raw, Model: model,
	})
	if err != nil {
		t.Fatal(err)
	}
	if pkgStore != nil {
		if _, err := pkgStore.PutReceived(sum, raw); err != nil {
			t.Fatal(err)
		}
	}
	return rel
}

type auditResolveMarketplace struct {
	CommunityMarketplace
}

func (auditResolveMarketplace) OnlineEnabled() bool { return true }
func (auditResolveMarketplace) ResolveLink([]byte) (dto.CommunityRelease, error) {
	return dto.CommunityRelease{Hub: "flitai", PlanID: "P2", ReleaseID: "R20"}, nil
}

func multipartCommunityBody(t *testing.T, fileBytes, metadataBytes []byte) (contentType, body string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	part, err := w.CreateFormFile("file", "plan.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(fileBytes); err != nil {
		t.Fatal(err)
	}
	if len(metadataBytes) > 0 {
		mp, err := w.CreateFormField("metadata")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mp.Write(metadataBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), buf.String()
}

const sampleUserTemplateYAML = `models:
  - model_id: acme/audit-imported
    display_title: Audit Imported
    specs:
      - name: default
        engine: vllm
        image: vllm/vllm-openai:v0.10.0
        weights:
          quantization: bf16
          sources:
            - huggingface: acme/audit-imported
        gpus:
          vendor: nvidia
`

var catalogAuditCases = map[string][]auditCase{
	// ---- Community (6) ----
	"DELETE /api/v1/community/copies/{id}": {{
		customize: func(req *http.Request) {
			req.Header.Set("Idempotency-Key", "del-copy-key-1")
			req.Header.Set("If-Match", `"1"`)
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pkgStore := wireAuditMarketplace(t, rig)
			rel := seedCommunityCopy(t, rig.st, pkgStore)
			return "/api/v1/community/copies/" + rel.CopyID, "", auditCaseObject{kind: "community_copy", id: rel.CopyID, name: "P2"}
		},
	}},
	"POST /api/v1/community/copies/{id}/clone": {{
		customize: func(req *http.Request) {
			req.Header.Set("Idempotency-Key", "clone-copy-key-1")
			req.Header.Set("If-Match", `"1"`)
		},
		objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
			t.Helper()
			var res dto.CommunityCloneResult
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.TemplateID == 0 {
				t.Fatalf("clone response = %s (%v)", rec.Body, err)
			}
			return strconv.FormatInt(res.TemplateID, 10)
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pkgStore := wireAuditMarketplace(t, rig)
			rel := seedCommunityCopy(t, rig.st, pkgStore)
			return "/api/v1/community/copies/" + rel.CopyID + "/clone", "", auditCaseObject{kind: "inference_template", name: "qwen/qwen3-8b-copy"}
		},
	}},
	"POST /api/v1/community/imports": {func() auditCase {
		var ct string
		return auditCase{
			customize: func(req *http.Request) {
				req.Header.Set("Content-Type", ct)
				req.Header.Set("Idempotency-Key", "import-key-1")
			},
			objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
				t.Helper()
				var res dto.CommunityImportResult
				if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.CopyID == "" {
					t.Fatalf("import response = %s (%v)", rec.Body, err)
				}
				return res.CopyID
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				wireAuditMarketplace(t, rig)
				raw := communityFixture(t, filepath.Join("signed", "P2-R20.yaml"))
				rec := uploadCommunity(rig, rig.session, "file", raw)
				if rec.Code != http.StatusOK {
					t.Fatalf("preview before import = %d %s", rec.Code, rec.Body)
				}
				var preview dto.CommunityPreview
				if err := json.Unmarshal(rec.Body.Bytes(), &preview); err != nil {
					t.Fatal(err)
				}
				var accepted []string
				for _, risk := range preview.Risks {
					if risk.Level == "high" {
						accepted = append(accepted, risk.ID)
					}
				}
				if accepted == nil {
					accepted = []string{}
				}
				meta, _ := json.Marshal(dto.CommunityImport{
					PreviewToken:           preview.PreviewToken,
					Intent:                 "import_only",
					ExpectedLocalReleaseID: preview.ExpectedLocalReleaseID,
					AcceptedRiskIDs:        accepted,
				})
				var body string
				ct, body = multipartCommunityBody(t, raw, meta)
				return "/api/v1/community/imports", body, auditCaseObject{kind: "community_copy", name: "P2"}
			},
		}
	}()},
	"POST /api/v1/community/imports/preview": {func() auditCase {
		var ct string
		return auditCase{
			afterEffect: true,
			customize: func(req *http.Request) {
				req.Header.Set("Content-Type", ct)
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				wireAuditMarketplace(t, rig)
				raw := communityFixture(t, filepath.Join("signed", "P2-R20.yaml"))
				var body string
				ct, body = multipartCommunityBody(t, raw, nil)
				return "/api/v1/community/imports/preview", body, auditCaseObject{}
			},
		}
	}()},
	"POST /api/v1/community/imports/resolve-link": {{
		afterEffect: true,
		noQuery:     true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			rig.deps.Outside.Marketplace = auditResolveMarketplace{}
			rig.h = Router(rig.deps)
			return "/api/v1/community/imports/resolve-link", `{"link":"https://market.example/import/P2/R20"}`, auditCaseObject{}
		},
	}},
	"DELETE /api/v1/community/stages/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pkgStore := wireAuditMarketplace(t, rig)
			rel := seedCommunityCopy(t, rig.st, pkgStore)
			stageID := rand.Text()
			now := time.Now().UTC()
			if err := rig.st.DB().Create(&store.CommunityOperation{
				TenantID: store.DefaultTenantID, OwnerAccountID: 1, Operation: "stage_deployment",
				ObjectID: strconv.FormatUint(uint64(rel.ID), 10), IdempotencyKey: stageID,
				RequestSHA: "sha", Result: []byte("{}"), ConsumedAt: now, ExpiresAt: now.Add(time.Hour),
			}).Error; err != nil {
				t.Fatal(err)
			}
			return "/api/v1/community/stages/" + stageID, "", auditCaseObject{kind: "community_stage", id: stageID, name: "P2"}
		},
	}},

	// ---- Images & Image Series (15) ----
	"DELETE /api/v1/image-series/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			series, _ := addAuditImageSeriesAndVersion(t, rig.st, "custom", "custom-del-series", "example.com/vllm:v1")
			return fmt.Sprintf("/api/v1/image-series/%d", series.ID), "", imageSeriesObject(series)
		},
	}},
	"POST /api/v1/images/import": {
		{
			storage: "custom",
			objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
				t.Helper()
				var res dto.ImageImportResult
				if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Items) != 1 || len(res.Items[0].Versions) != 1 {
					t.Fatalf("image import response = %s (%v)", rec.Body, err)
				}
				return strconv.FormatUint(uint64(res.Items[0].Versions[0].ID), 10)
			},
			request: func(t *testing.T, _ *tokenRig) (string, string, auditCaseObject) {
				body := `{"series":[{"name":"custom-vllm","engine":"vllm","framework":"cuda","source":"custom","notes":"` + auditSentinel + `","versions":[{"name":"v1","framework_version":"12.4","image_ref":"example.com/custom-vllm:v1"}]}]}`
				return "/api/v1/images/import", body, auditCaseObject{kind: "image", name: "example.com/custom-vllm:v1"}
			},
		},
		{
			storage: "official manifest",
			request: func(t *testing.T, _ *tokenRig) (string, string, auditCaseObject) {
				return "/api/v1/images/import", upstreamManifest, auditCaseObject{kind: "setting", id: "official_catalogs", name: "official_catalogs"}
			},
		},
		{
			storage: "runtime image",
			objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
				t.Helper()
				var res dto.ImageImportResult
				if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || len(res.Items) != 1 || len(res.Items[0].Versions) != 1 {
					t.Fatalf("runtime image import response = %s (%v)", rec.Body, err)
				}
				return strconv.FormatUint(uint64(res.Items[0].Versions[0].ID), 10)
			},
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				n := addAuditNodeForModels(t, rig.st, "rt-img-node")
				rig.deps.Online = func(string) bool { return true }
				rig.deps.CallNode = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
					if method == proto.RPCImageRuntimeImport {
						size := int64(1024)
						raw, _ := json.Marshal(proto.RuntimeImageDetails{ImageID: "sha256:abc123", RuntimeSizeBytes: &size})
						return raw, nil
					}
					return nil, fmt.Errorf("unexpected RPC %s", method)
				}
				rig.h = Router(rig.deps)
				body := fmt.Sprintf(`{"runtime_image":{"node_uuid":%q,"runtime":"docker","ref":"example.com/rt:v1","identity":"sha256:abc123"},"series":[{"name":"rt-series","engine":"vllm","framework":"cuda","source":"custom","versions":[{"name":"v1","framework_version":"12.4","image_ref":"example.com/rt:v1"}]}]}`, n.UUID)
				return "/api/v1/images/import", body, auditCaseObject{kind: "image", name: "example.com/rt:v1"}
			},
		},
	},
	"POST /api/v1/images/nodes/{uuid}/preview-archive-path": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNodeForModels(t, rig.st, "archive-path-node")
			rig.deps.Online = func(string) bool { return true }
			rig.deps.CallNode = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCImagePreviewPath {
					raw, _ := json.Marshal(imagecatalog.ArchiveContents{RepoTags: []string{"example.com/a:v1"}})
					return raw, nil
				}
				return nil, fmt.Errorf("unexpected RPC %s", method)
			}
			rig.h = Router(rig.deps)
			return "/api/v1/images/nodes/" + n.UUID + "/preview-archive-path", fmt.Sprintf(`{"archive_path":"/tmp/%s.tar"}`, auditSentinel), auditCaseObject{kind: "node", id: n.UUID, name: n.Name}
		},
	}},
	"POST /api/v1/images/nodes/{uuid}/runtime-images/inspect": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			n := addAuditNodeForModels(t, rig.st, "rt-inspect-node")
			rig.deps.Online = func(string) bool { return true }
			rig.deps.CallNode = func(_ context.Context, _, method string, _ any) (json.RawMessage, error) {
				if method == proto.RPCImageRuntimeInspect {
					raw, _ := json.Marshal(proto.RuntimeImageDetails{ImageID: "sha256:def456"})
					return raw, nil
				}
				return nil, fmt.Errorf("unexpected RPC %s", method)
			}
			rig.h = Router(rig.deps)
			return "/api/v1/images/nodes/" + n.UUID + "/runtime-images/inspect", `{"runtime":"docker","ref":"example.com/a:v1","identity":"sha256:def456"}`, auditCaseObject{kind: "node", id: n.UUID, name: n.Name}
		},
	}},
	"POST /api/v1/images/preview-archive-url": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			srv, _ := archiveFixture(t, []string{"example.com/vllm:v1"})
			rig.deps.Outside.AllowPrivateHosts = []string{"127.0.0.1"}
			rig.h = Router(rig.deps)
			return "/api/v1/images/preview-archive-url", fmt.Sprintf(`{"url":%q}`, srv.URL+"/image.tar"), auditCaseObject{}
		},
	}},
	"POST /api/v1/images/sync": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			channel := newTestChannel(t)
			channel.publishImageCatalog([]byte(upstreamManifest))
			rig.deps.Outside = channel.sources()
			rig.h = Router(rig.deps)
			return "/api/v1/images/sync", "", auditCaseObject{kind: "setting", id: "official_catalogs", name: "official_catalogs"}
		},
	}},
	"PATCH /api/v1/images/versions/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "patch-ver-series", "example.com/patch-ver:v1")
			return fmt.Sprintf("/api/v1/images/versions/%d", img.ID), `{"enabled":false}`, imageObject(img)
		},
	}},
	"DELETE /api/v1/images/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "del-img-series", "example.com/del-img:v1")
			return fmt.Sprintf("/api/v1/images/%d", img.ID), "", imageObject(img)
		},
	}},
	"PATCH /api/v1/images/{id}": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			series, _ := addAuditImageSeriesAndVersion(t, rig.st, "custom", "patch-series", "example.com/patch-series:v1")
			return fmt.Sprintf("/api/v1/images/%d", series.ID), `{"enabled":false}`, imageSeriesObject(series)
		},
	}},
	"DELETE /api/v1/images/{id}/nodes/{uuid}": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "rm-node-img", "example.com/rm-node:v1")
			n := addAuditNodeForModels(t, rig.st, "img-rm-node")
			rig.deps.ImageFetch.Remove = func(_ context.Context, _ uint, _ string) (*store.ImageNode, error) {
				return &store.ImageNode{State: store.ImageStateAbsent}, nil
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/images/%d/nodes/%s", img.ID, n.UUID), "", imageObject(img)
		},
	}},
	"POST /api/v1/images/{id}/nodes/{uuid}/cancel": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "cancel-node-img", "example.com/cancel-node:v1")
			n := addAuditNodeForModels(t, rig.st, "img-cancel-node")
			rig.deps.ImageFetch.Cancel = func(_ context.Context, _ uint, _ string) (*store.ImageNode, error) {
				return &store.ImageNode{State: store.ImageStateFailed, TransferID: "tx-1"}, nil
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/images/%d/nodes/%s/cancel", img.ID, n.UUID), "", imageObject(img)
		},
	}},
	"POST /api/v1/images/{id}/nodes/{uuid}/inspect": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "inspect-node-img", "example.com/inspect-node:v1")
			n := addAuditNodeForModels(t, rig.st, "img-inspect-node")
			rig.deps.InspectImage = func(_ context.Context, _ uint, _ string) (proto.ImageInspectResult, error) {
				return proto.ImageInspectResult{ImageRef: img.ImageRef, ImageID: "sha256:1234"}, nil
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/images/%d/nodes/%s/inspect", img.ID, n.UUID), "", imageObject(img)
		},
	}},
	"POST /api/v1/images/{id}/nodes/{uuid}/sync": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "sync-node-img", "example.com/sync-node:v1")
			n := addAuditNodeForModels(t, rig.st, "img-sync-node")
			rig.deps.ImageFetch.Pull = func(_ context.Context, _ uint, _ string, _ imagecatalog.FetchRequest) (*store.ImageNode, error) {
				return &store.ImageNode{State: store.ImageStatePulling, TransferID: "tx-pull"}, nil
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/images/%d/nodes/%s/sync", img.ID, n.UUID), `{}`, imageObject(img)
		},
	}},
	"POST /api/v1/images/{id}/nodes/{uuid}/sync/probe": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "probe-node-img", "example.com/probe-node:v1")
			src := addAuditNodeForModels(t, rig.st, "img-probe-src")
			dst := addAuditNodeForModels(t, rig.st, "img-probe-dst")
			rig.deps.PeerSync.ProbeImage = func(_ context.Context, _ uint, _, _ string) error { return nil }
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/images/%d/nodes/%s/sync/probe", img.ID, dst.UUID), fmt.Sprintf(`{"source_node":%q}`, src.UUID), imageObject(img)
		},
	}},
	"POST /api/v1/images/{id}/nodes/{uuid}/sync/retry": {{
		afterEffect: true,
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			_, img := addAuditImageSeriesAndVersion(t, rig.st, "custom", "retry-node-img", "example.com/retry-node:v1")
			n := addAuditNodeForModels(t, rig.st, "img-retry-node")
			rig.deps.ImageFetch.Pull = func(_ context.Context, _ uint, _ string, _ imagecatalog.FetchRequest) (*store.ImageNode, error) {
				return &store.ImageNode{State: store.ImageStatePulling, TransferID: "tx-retry"}, nil
			}
			rig.h = Router(rig.deps)
			return fmt.Sprintf("/api/v1/images/%d/nodes/%s/sync/retry", img.ID, n.UUID), `{}`, imageObject(img)
		},
	}},

	// ---- Inference Templates (7) ----
	"DELETE /api/v1/inference-templates": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditUserTemplate(t, rig.st, "acme/del-tpl", "default")
			return "/api/v1/inference-templates?model_id=" + m.ModelID, "", templateObject(m)
		},
	}},
	"POST /api/v1/inference-templates/channels/{channel}": {{
		objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
			t.Helper()
			var res dto.OnlineTemplateImported
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.TemplateID == 0 {
				t.Fatalf("online import response = %s (%v)", rec.Body, err)
			}
			return strconv.FormatUint(uint64(res.TemplateID), 10)
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pkgStore, err := packages.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			channel := newTestChannel(t)
			archive, digest := templateUpdateFixture(t)
			channel.publishTemplateCatalog(archive, digest, inferencecatalog.PackageSchemaVersion)
			rig.deps.CatalogPackages = pkgStore
			rig.deps.Outside = channel.sources()
			rig.h = Router(rig.deps)
			body := fmt.Sprintf(`{"model_id":"acme/model","spec_name":"default","package_digest":%q,"overwrite":true}`, digest)
			return "/api/v1/inference-templates/channels/nightly", body, auditCaseObject{kind: "inference_template", name: "acme/model"}
		},
	}},
	"POST /api/v1/inference-templates/clone": {{
		objectID: func(t *testing.T, rec *httptest.ResponseRecorder) string {
			t.Helper()
			var res dto.InferenceTemplate
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil || res.ID == 0 {
				t.Fatalf("clone template response = %s (%v)", rec.Body, err)
			}
			return strconv.FormatUint(uint64(res.ID), 10)
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			addAuditUserTemplate(t, rig.st, "acme/src-tpl", "default")
			body := fmt.Sprintf(`{"source_model_id":"acme/src-tpl","model_id":"acme/cloned-tpl","display_title":%q}`, auditSentinel)
			return "/api/v1/inference-templates/clone", body, auditCaseObject{kind: "inference_template", name: "acme/cloned-tpl"}
		},
	}},
	"POST /api/v1/inference-templates/import": {{
		objectID: func(t *testing.T, _ *httptest.ResponseRecorder) string {
			return "1"
		},
		customize: func(req *http.Request) {
			req.Header.Set("Content-Type", "application/yaml")
		},
		request: func(t *testing.T, _ *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/inference-templates/import", sampleUserTemplateYAML, auditCaseObject{kind: "inference_template", name: "acme/audit-imported"}
		},
	}},
	"POST /api/v1/inference-templates/official": {{
		customize: func(req *http.Request) {
			req.Header.Set("Content-Type", "application/gzip")
		},
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pkgStore, err := packages.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			rig.deps.CatalogPackages = pkgStore
			rig.h = Router(rig.deps)
			archive, _ := templateUpdateFixture(t)
			return "/api/v1/inference-templates/official", string(archive), auditCaseObject{}
		},
	}},
	"DELETE /api/v1/inference-templates/spec": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			m := addAuditUserTemplate(t, rig.st, "acme/del-spec-tpl", "default")
			return "/api/v1/inference-templates/spec?model_id=" + m.ModelID + "&spec=default", "", templateObject(m)
		},
	}},
	"POST /api/v1/inference-templates/sync": {{
		request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
			pkgStore, err := packages.New(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			channel := newTestChannel(t)
			archive, digest := templateUpdateFixture(t)
			channel.publishTemplateCatalog(archive, digest, inferencecatalog.PackageSchemaVersion)
			rig.deps.CatalogPackages = pkgStore
			rig.deps.Outside = channel.sources()
			rig.h = Router(rig.deps)
			return "/api/v1/inference-templates/sync", "", auditCaseObject{}
		},
	}},
}

// TestCatalogAuditUnchangedAndSecretSafety verifies idempotent/no-op image and
// community operations emit no phantom audit rows, and that archive/link URLs
// with embedded credentials or query tokens never leak into audit columns.
func TestCatalogAuditUnchangedAndSecretSafety(t *testing.T) {
	st, mem := auditedStore(t)
	rig := newTokenRigOn(t, st)
	series, img := addAuditImageSeriesAndVersion(t, st, "custom", "noop-series", "example.com/noop:v1")

	// Patch image series enabled=true (already true) -> unchanged.
	had, missed := len(mem.Events()), unreported(st)
	if rec := rig.do(rig.session, http.MethodPatch, fmt.Sprintf("/api/v1/images/%d", series.ID), `{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("no-op series patch = %d %s", rec.Code, rec.Body)
	}
	if len(mem.Events()) != had || unreported(st) != missed {
		t.Errorf("no-op series patch left event or unreported")
	}

	// Patch image version enabled=true (already true) -> unchanged.
	if rec := rig.do(rig.session, http.MethodPatch, fmt.Sprintf("/api/v1/images/versions/%d", img.ID), `{"enabled":true}`); rec.Code != http.StatusOK {
		t.Fatalf("no-op version patch = %d %s", rec.Code, rec.Body)
	}
	if len(mem.Events()) != had || unreported(st) != missed {
		t.Errorf("no-op version patch left event or unreported")
	}

	// Delete non-existent community stage -> 204 unchanged, 0 events, 0 unreported.
	if rec := rig.do(rig.session, http.MethodDelete, "/api/v1/community/stages/"+rand.Text(), ""); rec.Code != http.StatusNoContent {
		t.Fatalf("missing stage delete = %d %s", rec.Code, rec.Body)
	}
	if len(mem.Events()) != had || unreported(st) != missed {
		t.Errorf("missing stage delete left event or unreported")
	}

	// Archive URL preview with query token: token must never appear in audit.
	srv, _ := archiveFixture(t, []string{"example.com/secret:v1"})
	rig.deps.Outside.AllowPrivateHosts = []string{"127.0.0.1"}
	rig.h = Router(rig.deps)
	secretToken := "super-secret-archive-token-999"
	had = len(mem.Events())
	rec := rig.do(rig.session, http.MethodPost, "/api/v1/images/preview-archive-url",
		fmt.Sprintf(`{"url":%q}`, srv.URL+"/image.tar?token="+secretToken))
	if rec.Code != http.StatusOK {
		t.Fatalf("preview-archive-url = %d %s", rec.Code, rec.Body)
	}
	events := mem.Events()[had:]
	if len(events) != 1 {
		t.Fatalf("preview-archive-url left %d events, want 1", len(events))
	}
	if strings.Contains(events[0].ObjectName, secretToken) || strings.Contains(events[0].ObjectID, secretToken) {
		t.Errorf("preview-archive-url audit event leaked secret token: %+v", events[0])
	}

	// Community resolve-link with embedded userinfo and query token must not leak.
	rig.deps.Outside.Marketplace = auditResolveMarketplace{}
	rig.h = Router(rig.deps)
	linkSecret := "community-secret-token-777"
	had = len(mem.Events())
	linkReq := httptest.NewRequest(http.MethodPost, "/api/v1/community/imports/resolve-link",
		strings.NewReader(fmt.Sprintf(`{"link":"https://user:%s@market.example/import/P2/R20?token=%s"}`, linkSecret, linkSecret)))
	linkReq.Header.Set("Authorization", "Bearer "+rig.session)
	linkReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	rig.h.ServeHTTP(rec, linkReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve-link = %d %s", rec.Code, rec.Body)
	}
	events = mem.Events()[had:]
	if len(events) != 1 {
		t.Fatalf("resolve-link left %d events, want 1", len(events))
	}
	if strings.Contains(events[0].ObjectName, linkSecret) || strings.Contains(events[0].ObjectID, linkSecret) {
		t.Errorf("resolve-link audit event leaked secret token: %+v", events[0])
	}

	// Community copy delete idempotent retry -> first leaves 1 event, retry leaves 0.
	pkgStore := wireAuditMarketplace(t, rig)
	rel := seedCommunityCopy(t, st, pkgStore)
	sendDeleteCopy := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/community/copies/"+rel.CopyID, nil)
		req.Header.Set("Authorization", "Bearer "+rig.session)
		req.Header.Set("Idempotency-Key", "idemp-del-copy-1")
		req.Header.Set("If-Match", `"1"`)
		r := httptest.NewRecorder()
		rig.h.ServeHTTP(r, req)
		return r
	}
	had = len(mem.Events())
	if r := sendDeleteCopy(); r.Code != http.StatusNoContent {
		t.Fatalf("first copy delete = %d %s", r.Code, r.Body)
	}
	if got := len(mem.Events()) - had; got != 1 {
		t.Fatalf("first copy delete left %d events, want 1", got)
	}
	had, missed = len(mem.Events()), unreported(st)
	if r := sendDeleteCopy(); r.Code != http.StatusNoContent {
		t.Fatalf("retry copy delete = %d %s", r.Code, r.Body)
	}
	if len(mem.Events()) != had || unreported(st) != missed {
		t.Errorf("retry copy delete left event or unreported")
	}
}

// TestCommunityTenantAuditScoping verifies that deploy_only community imports
// emit community_stage events, and that tenant-owned community stages and
// private derived templates record into the owning tenant's audit stream.
func TestCommunityTenantAuditScoping(t *testing.T) {
	st, mem := auditedStore(t)
	rig := newTokenRigOn(t, st)
	pkgStore := wireAuditMarketplaceWith(t, rig, auditReadyInventory{})

	// 1. deploy_only community import creates a community_stage via HTTP.
	raw := communityFixture(t, filepath.Join("signed", "P2-R20.yaml"))
	prevRec := uploadCommunity(rig, rig.session, "file", raw)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview = %d %s", prevRec.Code, prevRec.Body)
	}
	var preview dto.CommunityPreview
	if err := json.Unmarshal(prevRec.Body.Bytes(), &preview); err != nil {
		t.Fatal(err)
	}
	accepted := []string{}
	for _, risk := range preview.Risks {
		if risk.Level == "high" {
			accepted = append(accepted, risk.ID)
		}
	}
	meta, _ := json.Marshal(dto.CommunityImport{
		PreviewToken:           preview.PreviewToken,
		Intent:                 "deploy_only",
		ExpectedLocalReleaseID: preview.ExpectedLocalReleaseID,
		AcceptedRiskIDs:        accepted,
	})
	ct, body := multipartCommunityBody(t, raw, meta)
	had := len(mem.Events())
	req := httptest.NewRequest(http.MethodPost, "/api/v1/community/imports", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+rig.session)
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Idempotency-Key", "stage-import-1")
	impRec := httptest.NewRecorder()
	rig.h.ServeHTTP(impRec, req)
	if impRec.Code != http.StatusOK {
		t.Fatalf("deploy_only import = %d %s", impRec.Code, impRec.Body)
	}
	var impRes dto.CommunityImportResult
	if err := json.Unmarshal(impRec.Body.Bytes(), &impRes); err != nil || impRes.StageID == "" {
		t.Fatalf("import result = %s (%v)", impRec.Body, err)
	}
	events := mem.Events()[had:]
	if len(events) != 1 || events[0].TenantID != uint(store.DefaultTenantID) || events[0].ObjectKind != "community_stage" || events[0].ObjectID != impRes.StageID {
		t.Errorf("deploy_only import events = %+v, want 1 community_stage in default tenant", events)
	}

	// 2. Deleting that community stage records community_stage.
	had = len(mem.Events())
	delStageRec := rig.do(rig.session, http.MethodDelete, "/api/v1/community/stages/"+impRes.StageID, "")
	if delStageRec.Code != http.StatusNoContent {
		t.Fatalf("delete stage = %d %s", delStageRec.Code, delStageRec.Body)
	}
	events = mem.Events()[had:]
	if len(events) != 1 || events[0].TenantID != uint(store.DefaultTenantID) || events[0].ObjectKind != "community_stage" || events[0].ObjectID != impRes.StageID {
		t.Errorf("delete stage events = %+v, want 1 community_stage in default tenant", events)
	}

	// 3. Non-default tenant handles route tenant-owned stage/private-template
	// audit events into that tenant rather than the default tenant.
	created, err := st.CreateTenant(context.Background(), store.SystemAudit(store.AuditSourceSeed, fixtureAction),
		store.NewTenant{Slug: "acme-comm", Name: "Acme"}, func() *store.TenantLimit { return nil })
	if err != nil {
		t.Fatal(err)
	}
	tid := created.Tenant.ID
	rel := seedCommunityCopy(t, st, pkgStore)
	stageID := rand.Text()
	now := time.Now().UTC()
	if err := st.DB().Create(&store.CommunityOperation{
		TenantID: tid, OwnerAccountID: 1, Operation: "stage_deployment",
		ObjectID: strconv.FormatUint(uint64(rel.ID), 10), IdempotencyKey: stageID,
		RequestSHA: "sha", Result: []byte("{}"), ConsumedAt: now, ExpiresAt: now.Add(time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	by := store.SystemAudit(store.AuditSourceSeed, "templates.manage")
	by.Tenant = tid
	had = len(mem.Events())
	if err := st.InTenant(tid).CancelCommunityStageAudited(context.Background(), by, 1, stageID); err != nil {
		t.Fatalf("CancelCommunityStageAudited: %v", err)
	}
	events = mem.Events()[had:]
	if len(events) != 1 || events[0].TenantID != uint(tid) || events[0].ObjectKind != "community_stage" || events[0].ObjectID != stageID {
		t.Errorf("tenant stage cancel events = %+v, want 1 community_stage in tenant %d", events, tid)
	}

	had = len(mem.Events())
	model := store.InferenceModel{
		ModelID: "acme/private-derived", Source: "user", DisplayTitle: "Private Derived",
		Specs: []store.InferenceSpecRow{{
			Source: "user", Name: "h20-bf16-vllm", Engine: "vllm", Image: "ghcr.io/tensor-notes/vllm-h20-custom:latest",
			Quantization: "bf16", WeightSources: `[{"provider":"huggingface","repo_id":"acme/private-derived"}]`,
			GPUs: `{"vendor":"nvidia"}`,
		}},
	}
	cloned, err := st.InTenant(tid).CommitCommunityMutationAudited(context.Background(), by, store.CopyMutation{
		CopyID: rel.CopyID, Account: 1, Key: "tenant-clone-1", Revision: 1,
	}, &model)
	if err != nil || cloned.TemplateID == 0 {
		t.Fatalf("CommitCommunityMutationAudited = (%+v, %v)", cloned, err)
	}
	events = mem.Events()[had:]
	if len(events) != 1 || events[0].TenantID != uint(tid) || events[0].ObjectKind != "inference_template" || events[0].ObjectID != strconv.FormatUint(uint64(cloned.TemplateID), 10) {
		t.Errorf("tenant private clone events = %+v, want 1 inference_template in tenant %d", events, tid)
	}
}
