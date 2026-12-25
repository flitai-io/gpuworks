package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/batch"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func init() {
	auditCases["POST /api/v1/batches"] = consoleBatchCreateCases()
	auditCases["POST /api/v1/batches/{id}/cancel"] = consoleBatchCancelCases()
	auditCases["POST /v1/batches"] = v1BatchCreateCases()
	auditCases["POST /v1/batches/{id}/cancel"] = v1BatchCancelCases()
	auditCases["POST /v1/files"] = v1FileUploadCases()
	auditCases["DELETE /v1/files/{id}"] = v1FileDeleteCases()
}

const batchMultipartBoundary = "auditbatchboundary7f3a"

func batchJSONLLine() string {
	return `{"custom_id":"req-1","method":"POST","url":"/v1/chat/completions","body":{"model":"m","messages":[{"role":"user","content":"hi"}]}}` + "\n"
}

func multipartBatchBody(field, filename, content string, extra map[string]string) string {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.SetBoundary(batchMultipartBoundary)
	for k, v := range extra {
		_ = mw.WriteField(k, v)
	}
	fw, _ := mw.CreateFormFile(field, filename)
	_, _ = io.WriteString(fw, content)
	_ = mw.Close()
	return buf.String()
}

type auditBatchConsoleAdapter struct{ svc *batch.Service }

func (a auditBatchConsoleAdapter) owner(c BatchCaller) batch.Owner {
	return batch.Owner{
		TenantID: uint(c.Tenant), UserID: c.UserID, All: c.All,
		ChoosesPriorityClass: c.ChoosesPriorityClass,
		Audit: batch.Audit{
			TenantID: uint(c.Audit.Tenant), ActorKind: c.Audit.ActorKind, ActorUserID: c.Audit.ActorUserID,
			ActorName: c.Audit.ActorName, OnBehalfOf: c.Audit.OnBehalfOf, Action: c.Audit.Action,
			RequestID: c.Audit.RequestID, ClientAddr: c.Audit.ClientAddr, PeerAddr: c.Audit.PeerAddr,
			CredentialRef: c.Audit.CredentialRef, Mark: c.Audit.Mark,
		},
	}
}

func (a auditBatchConsoleAdapter) List(BatchCaller, []string, int, int) (dto.BatchPage, error) {
	return dto.BatchPage{}, nil
}
func (a auditBatchConsoleAdapter) Get(BatchCaller, string) (dto.Batch, error) {
	return dto.Batch{}, nil
}
func (a auditBatchConsoleAdapter) Dictionary(BatchCaller) (dto.BatchDictionary, error) {
	return dto.BatchDictionary{}, nil
}
func (a auditBatchConsoleAdapter) Download(context.Context, BatchCaller, string, string) (BatchDownload, error) {
	return BatchDownload{}, nil
}
func (a auditBatchConsoleAdapter) Cancel(c BatchCaller, id string) (dto.Batch, error) {
	b, err := a.svc.Cancel(a.owner(c), id)
	if err != nil {
		return dto.Batch{}, err
	}
	return dto.Batch{ID: b.ID, Status: b.Status}, nil
}
func (a auditBatchConsoleAdapter) CreateFromUpload(ctx context.Context, c BatchCaller, form *multipart.Reader) (dto.Batch, error) {
	b, err := a.svc.CreateFromUpload(ctx, a.owner(c), form)
	if err != nil {
		return dto.Batch{}, err
	}
	return dto.Batch{ID: b.ID, Status: b.Status}, nil
}

type auditBatchNoopSender struct{}

func (auditBatchNoopSender) Send(context.Context, batch.Owner, string, []byte) batch.Reply {
	return batch.Reply{Status: http.StatusOK, Body: []byte(`{}`)}
}

func withBatchServices(t *testing.T, d *Deps) {
	dir := t.TempDir()
	authFn := func(r *http.Request) (batch.Owner, auth.Claims, error) {
		raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		key, err := d.Store.ResolveAPIKey(raw)
		if err != nil {
			return batch.Owner{}, auth.Claims{}, err
		}
		claims := auth.Claims{UserID: key.UserID, Username: key.Username, TenantID: uint(key.TenantID), Role: auth.RoleAdmin}
		return batch.Owner{TenantID: uint(key.TenantID), UserID: key.UserID, APIKeyID: key.KeyID, APIKeyPrefix: key.Prefix}, claims, nil
	}
	svc := batch.New(d.Store.BatchRepo(), auditBatchNoopSender{}, batch.Config{Dir: dir})
	d.Batches = auditBatchConsoleAdapter{svc: svc}
	d.ProxyV1 = svc.V1Handler(authFn)
}

func consoleBatchCreateCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage:     label,
			contentType: "multipart/form-data; boundary=" + batchMultipartBoundary,
			depsT:       withBatchServices,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				body := multipartBatchBody("file", "input.jsonl", batchJSONLLine(), nil)
				return "/api/v1/batches", body, auditCaseObject{kind: "batch", tenant: tenant}
			},
			objectID: jsonFieldID("id"),
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func consoleBatchCancelCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			depsT:   withBatchServices,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				b := seedAuditBatch(t, rig.st, tenant, ownerID, "batch_cancel_console")
				return "/api/v1/batches/" + b.ID + "/cancel", "", auditCaseObject{kind: "batch", id: b.ID, tenant: tenant}
			},
		}
	}
	return []auditCase{one("default tenant", false)}
}

func v1BatchCreateCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			action:  auth.ActionBatchesSubmit.Name(),
			depsT:   withBatchServices,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				f := seedAuditBatchFile(t, rig.st, tenant, ownerID, "file-v1-in")
				body := fmt.Sprintf(`{"input_file_id":%q,"endpoint":"/v1/chat/completions","completion_window":"24h","metadata":{"note":%q}}`, f.ID, auditSentinel)
				return "/v1/batches", body, auditCaseObject{kind: "batch", tenant: tenant}
			},
			apiKey:   issueAuditAPIKey(secondTenant),
			objectID: jsonFieldID("id"),
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func v1BatchCancelCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			action:  auth.ActionBatchesSubmit.Name(),
			depsT:   withBatchServices,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				b := seedAuditBatch(t, rig.st, tenant, ownerID, "batch_v1_cancel")
				return "/v1/batches/" + b.ID + "/cancel", "", auditCaseObject{kind: "batch", id: b.ID, tenant: tenant}
			},
			apiKey: issueAuditAPIKey(secondTenant),
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func v1FileUploadCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage:     label,
			action:      auth.ActionBatchesSubmit.Name(),
			contentType: "multipart/form-data; boundary=" + batchMultipartBoundary,
			depsT:       withBatchServices,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, _ := auditTenantActor(t, rig, secondTenant)
				body := multipartBatchBody("file", "jobs.jsonl", batchJSONLLine(), map[string]string{"purpose": "batch"})
				return "/v1/files", body, auditCaseObject{kind: "batch_file", name: "jobs.jsonl", tenant: tenant}
			},
			apiKey:   issueAuditAPIKey(secondTenant),
			objectID: jsonFieldID("id"),
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func v1FileDeleteCases() []auditCase {
	one := func(label string, secondTenant bool) auditCase {
		return auditCase{
			storage: label,
			action:  auth.ActionBatchesSubmit.Name(),
			depsT:   withBatchServices,
			request: func(t *testing.T, rig *tokenRig) (string, string, auditCaseObject) {
				tenant, ownerID := auditTenantActor(t, rig, secondTenant)
				f := seedAuditBatchFile(t, rig.st, tenant, ownerID, "file-v1-del")
				return "/v1/files/" + f.ID, "", auditCaseObject{kind: "batch_file", id: f.ID, name: f.Filename, tenant: tenant}
			},
			apiKey: issueAuditAPIKey(secondTenant),
		}
	}
	return []auditCase{one("default tenant", false), one("second tenant", true)}
}

func issueAuditAPIKey(secondTenant bool) func(*testing.T, *tokenRig) auditAPIKey {
	return func(t *testing.T, rig *tokenRig) auditAPIKey {
		t.Helper()
		claims, err := rig.signer.Verify(rig.session)
		if err != nil {
			t.Fatal(err)
		}
		var u store.User
		if err := rig.st.DB().First(&u, claims.UserID).Error; err != nil {
			t.Fatal(err)
		}
		full, err := rig.st.InTenant(u.TenantID).CreateAPIKey(fixtureAudit(), "audit-batch-key", u.ID)
		if err != nil {
			t.Fatal(err)
		}
		key, err := rig.st.ResolveAPIKey(full)
		if err != nil {
			t.Fatal(err)
		}
		return auditAPIKey{fullKey: full, prefix: key.Prefix, userID: key.UserID, username: key.Username}
	}
}

func seedAuditBatchFile(t *testing.T, st *store.Store, tenant store.TenantID, userID uint, id string) *store.BatchFile {
	t.Helper()
	f := &store.BatchFile{
		ID: id, TenantID: tenant, UserID: userID, Purpose: store.BatchFilePurposeInput,
		Filename: "input.jsonl", Endpoint: "/v1/chat/completions", Bytes: int64(len(batchJSONLLine())),
		Lines: 1, CreatedAt: time.Now().UTC(),
	}
	if err := st.InTenant(tenant).CreateBatchFile(fixtureAudit(), f); err != nil {
		t.Fatal(err)
	}
	return f
}

func seedAuditBatch(t *testing.T, st *store.Store, tenant store.TenantID, userID uint, id string) *store.Batch {
	t.Helper()
	f := seedAuditBatchFile(t, st, tenant, userID, "file-for-"+id)
	now := time.Now().UTC()
	b := &store.Batch{
		ID: id, TenantID: tenant, UserID: userID, Endpoint: "/v1/chat/completions",
		InputFileID: f.ID, CompletionWindow: "24h", Status: store.BatchInProgress,
		Total: 1, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour),
	}
	if err := st.InTenant(tenant).CreateBatch(fixtureAudit(), b, nil); err != nil {
		t.Fatal(err)
	}
	return b
}

func jsonFieldID(field string) func(*testing.T, *httptest.ResponseRecorder) string {
	return func(t *testing.T, rec *httptest.ResponseRecorder) string {
		t.Helper()
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode %s: %v", rec.Body, err)
		}
		return fmt.Sprint(body[field])
	}
}
