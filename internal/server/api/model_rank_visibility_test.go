package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// registerLocalRank leaves the links a local deployment keeps after deletion. Use the
// same registration and binding transactions as store/model_rank_link_test.go.
func registerLocalRank(t *testing.T, st *store.Store, node *store.Node) (*store.Model, *store.Model) {
	t.Helper()
	lib, err := st.StorageByID(st.DefaultLocalStorageID())
	if err != nil {
		t.Fatal(err)
	}
	root, file, err := st.RegisterLocalModel(&store.Model{Source: "local", SourceID: "acme/ranked", Revision: "local", Name: "ranked", WeightBytes: 42},
		store.FileRef{StorageID: lib.ID, NodeID: node.ID}, filepath.Join(lib.Path, "ranked"), 42, false)
	if err != nil {
		t.Fatal(err)
	}
	rank := &store.Model{Source: root.Source, SourceID: root.SourceID, Revision: root.Revision, Name: root.Name, ArtifactSubfolder: "rank0", WeightBytes: root.WeightBytes}
	spec := store.TemplateDeploymentSpec{
		PrimaryModel: rank,
		LocalRanks:   &store.LocalRankPlan{Root: root, Files: []store.ModelFile{*file}, Models: []*store.Model{rank}},
		BindSnapshot: func() (string, error) {
			return fmt.Sprintf(`{"rank_weights":[{"rank":0,"store_model_id":%d,"subfolder":"rank0","local_root_id":%d,"local_bytes":42}]}`, rank.ID, root.ID), nil
		},
	}
	dep, err := st.InTenant(store.DefaultTenantID).CreateDeploymentFromTemplate(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"),
		&store.Deployment{Name: "ranked", ServedName: "ranked", NodeID: node.ID, OwnerAccountID: 1}, nil, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDeployment(dep.ID); err != nil {
		t.Fatal(err)
	}
	return root, rank
}

// ADR 0101: even the distinction between an internal artifact and a
// registration is unavailable to a caller lacking the route action.
func TestModelRankVisibilityFollowsActionAuthorization(t *testing.T) {
	rig := newTokenRig(t, func(d *Deps) {
		d.Extensions.Restrictions = func() *auth.ActionRestrictions {
			return auth.NewActionRestrictions([]auth.RestrictionRow{{TenantID: uint(store.DefaultTenantID), Allow: []string{"deployments.read"}}})
		}
		d.CallNode = func(_ context.Context, node, method string, _ any) (json.RawMessage, error) {
			t.Errorf("unexpected RPC %s on %s", method, node)
			return nil, errUnexpectedTransfer
		}
		d.ModelTransfers = &fakeTransfers{}
	})
	t.Cleanup(func() { _ = rig.st.Close() })
	if err := rig.st.DB().Create(&store.Tenant{ID: 2, Slug: "second", Name: "Second"}).Error; err != nil {
		t.Fatal(err)
	}
	member := tenantSession(t, rig, store.DefaultTenantID, "restricted", "user")
	other := tenantSession(t, rig, 2, "second-admin", auth.RoleAdmin)
	source := addAuditNodeForModels(t, rig.st, "rank-source")
	target := addAuditNodeForModels(t, rig.st, "rank-target")
	root, rank := registerLocalRank(t, rig.st, source)
	files, err := rig.st.ModelFilesForModel(rank.ID)
	if err != nil || len(files) != 1 {
		t.Fatalf("borrowed files: %+v %v", files, err)
	}
	base := func(id uint) string { return "/api/v1/models/" + itoa(id) }
	const config = `{"operations":[{"type":"openai.chat"}],"input_modalities":["text"]}`
	storage := itoa(files[0].StorageID)
	dest := "/nodes/" + target.UUID
	copyBody := fmt.Sprintf(`{"source":{"storage_id":%s,"node_uuid":%q},"target":{"storage_id":%s,"node_uuid":%q}}`, storage, source.UUID, storage, target.UUID)
	registerBody := fmt.Sprintf(`{"node_uuid":%q,"path":"/models/weights"}`, target.UUID)
	borrowed := "/nodes/" + source.UUID + confirmedFileQuery(t, rig.st, rank.ID, source.ID) + "&storage_id=" + storage
	var reads int
	if err := rig.st.DB().Callback().Query().Before("gorm:query").Register("test:rank-access", func(db *gorm.DB) {
		switch db.Statement.Table {
		case "local_rank_links", "models", "model_files":
			reads++
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []uint{root.ID, rank.ID, rank.ID + 1} {
		for _, tc := range []struct{ token, method, path, body, code string }{
			{member, "GET", base(id), "", ErrorActionNotAllowed},
			{member, "DELETE", base(id), "", ErrorAdministratorRequired},
			{member, "PATCH", base(id) + "/inference-config", config, ErrorActionNotAllowed},
			{other, "DELETE", base(id), "", ErrorActionNotAllowed},
			{other, "PATCH", base(id) + "/inference-config", config, ErrorActionNotAllowed},
			{other, "POST", base(id) + dest + "/sync", "{}", ErrorActionNotAllowed},
			{other, "POST", base(id) + "/copy", copyBody, ErrorActionNotAllowed},
			{other, "POST", base(id) + "/register-path", registerBody, ErrorActionNotAllowed},
			{other, "POST", batchDeletePath, fmt.Sprintf(`{"ids":[%d]}`, id), ErrorActionNotAllowed},
			{other, "DELETE", base(id) + borrowed, "", ErrorActionNotAllowed},
		} {
			reads = 0
			rec := rig.do(tc.token, tc.method, tc.path, tc.body)
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`) || reads != 0 {
				t.Errorf("unauthorized %s %s: %d %s, model reads=%d", tc.method, tc.path, rec.Code, rec.Body, reads)
			}
		}
	}
	for _, token := range []string{rig.session, other} {
		for id, status := range map[uint]int{root.ID: http.StatusOK, rank.ID: http.StatusNotFound, rank.ID + 1: http.StatusNotFound} {
			reads = 0
			if rec := rig.do(token, http.MethodGet, base(id), ""); rec.Code != status || reads == 0 {
				t.Errorf("authorized GET %d: %d %s, reads=%d", id, rec.Code, rec.Body, reads)
			}
		}
	}
	for _, tc := range []struct{ method, suffix, body string }{
		{"GET", "/logo", ""},
		{"DELETE", "", ""},
		{"PATCH", "", `{"source_id":"acme/moved"}`},
		{"PATCH", "/inference-config", config},
		// Visibility precedes handler validation even when the store
		// independently refuses the write.
		{"PATCH", "/inference-config", `{"operations":"invalid"}`},
		{"POST", "/metadata/refresh", "{}"},
		{"POST", "/download", fmt.Sprintf(`{"node_uuid":%q}`, target.UUID)},
		{"POST", "/download/cancel", fmt.Sprintf(`{"node_uuid":%q}`, target.UUID)},
		{"POST", "/copy", copyBody},
		{"POST", dest + "/cache/retry", "{}"},
		{"DELETE", "/storages/" + storage, ""},
		{"POST", "/register-path", registerBody},
		{"POST", dest + "/sync", "{}"},
		{"POST", dest + "/sync/probe", fmt.Sprintf(`{"source_node":%q}`, source.UUID)},
		{"POST", dest + "/sync/cancel", ""},
		{"DELETE", borrowed, ""},
	} {
		rec := rig.do(rig.session, tc.method, base(rank.ID)+tc.suffix, tc.body)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d %s", tc.method, tc.suffix, rec.Code, rec.Body)
		}
	}
	rec := rig.do(rig.session, http.MethodPost, batchDeletePath, fmt.Sprintf(`{"ids":[%d]}`, rank.ID))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != fmt.Sprintf(`{"total":1,"deleted":0,"not_found":1,"failed":0,"items":[{"id":%d,"status":"not_found"}]}`, rank.ID) {
		t.Errorf("batch delete: %d %s", rec.Code, rec.Body)
	}
	if after, err := rig.st.ModelFilesForModel(rank.ID); err != nil || !reflect.DeepEqual(files, after) {
		t.Fatalf("borrowed files changed: %+v %v", after, err)
	}
	for _, m := range []*store.Model{root, rank} {
		if got, err := rig.st.GetModel(m.ID); err != nil || got.SourceID != m.SourceID || got.Operations != m.Operations || got.InputModalities != m.InputModalities {
			t.Fatalf("model %d changed: %+v %v", m.ID, got, err)
		}
	}
	if rec := rig.do(rig.session, http.MethodPatch, base(root.ID)+"/inference-config", config); rec.Code != http.StatusOK {
		t.Fatalf("root update: %d %s", rec.Code, rec.Body)
	}
	if got, err := rig.st.GetModel(rank.ID); err != nil || got.InputModalities != `["text"]` {
		t.Fatalf("root update did not reach artifact: %+v %v", got, err)
	}
}
