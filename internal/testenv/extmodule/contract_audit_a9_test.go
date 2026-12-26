package extmodule

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/auditaccess"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

type a9AuditModule struct{ host *app.Host }

func (*a9AuditModule) Name() string    { return "auditui" }
func (*a9AuditModule) UsesAuditStore() {}

func (m *a9AuditModule) Init(_ context.Context, h *app.Host) error {
	m.host = h
	h.MountAPI(m)
	return nil
}

func (m *a9AuditModule) Routes(mt api.Mounter) {
	writeErr := func(w http.ResponseWriter, read bool, err error) {
		status := http.StatusInternalServerError
		var p *messages.ProductError
		if errors.As(err, &p) {
			switch p.Code() {
			case messages.ErrorFieldInvalid:
				status = http.StatusBadRequest
			case messages.ErrorActionNotAllowed:
				status = http.StatusForbidden
			case messages.ErrorAuditNotEnabled, messages.ErrorAuditStorageUnsupported:
				status = http.StatusConflict
			}
		}
		if read {
			api.WriteReadError(w, status, err)
		} else {
			api.WriteError(w, status, err)
		}
	}
	route := func(method, path string, h http.HandlerFunc) {
		mt.Handle(api.RouteSpec{Method: method, Pattern: "/x/auditui/" + path, Action: "auditui." + path, Community: true, Scope: api.RouteScopeTenant}, h)
	}
	route(http.MethodPost, "note", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	route(http.MethodGet, "export", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		var f auditaccess.ExportFilter
		if v := q.Get("tenant_id"); v != "" {
			id, _ := strconv.ParseUint(v, 10, 64)
			f.TenantID = uint(id)
		}
		if v := q.Get("from"); v != "" {
			ms, _ := strconv.ParseInt(v, 10, 64)
			f.From = time.UnixMilli(ms).UTC()
		}
		if v := q.Get("to"); v != "" {
			ms, _ := strconv.ParseInt(v, 10, 64)
			f.To = time.UnixMilli(ms).UTC()
		}
		f.Action = q.Get("action")
		format := auditaccess.ExportFormat(q.Get("format"))
		var buf bytes.Buffer
		if err := m.host.ExportAuditEvents(r.Context(), f, format, &buf); err != nil {
			writeErr(w, true, err)
			return
		}
		_, _ = w.Write(buf.Bytes())
	})
	route(http.MethodPost, "verify", func(w http.ResponseWriter, r *http.Request) {
		lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		res, err := m.host.VerifyAuditChain(r.Context(), r.URL.Query().Get("cursor"), lim)
		if err != nil {
			writeErr(w, false, err)
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	})
	route(http.MethodGet, "retention", func(w http.ResponseWriter, r *http.Request) {
		res, err := m.host.AuditRetention(r.Context())
		if err != nil {
			writeErr(w, true, err)
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	})
	route(http.MethodPut, "retention", func(w http.ResponseWriter, r *http.Request) {
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		res, err := m.host.SetAuditRetention(r.Context(), days)
		if err != nil {
			writeErr(w, false, err)
			return
		}
		_ = json.NewEncoder(w).Encode(res)
	})
}

func (sv *gateServer) callRaw(t *testing.T, bearer, method, path string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, sv.url+path, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

// verifyStandaloneNDJSON independently verifies an unfiltered platform NDJSON
// export using only the exported lines and canonical v1 encoding (ADR 0104
// decision 10).
func verifyStandaloneNDJSON(t *testing.T, raw []byte) (count int64, fromID, toID, firstID, lastID uint64, firstPrev, lastHash string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) == 0 {
		t.Fatal("empty export")
	}
	var sum struct {
		Summary  bool   `json:"summary"`
		Count    int64  `json:"count"`
		FromID   uint64 `json:"from_id"`
		ToID     uint64 `json:"to_id"`
		FirstID  uint64 `json:"first_id"`
		LastID   uint64 `json:"last_id"`
		LastHash string `json:"last_hash"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &sum); err != nil || !sum.Summary {
		t.Fatalf("missing summary line: %s", lines[len(lines)-1])
	}
	eventLines := lines[:len(lines)-1]
	if int64(len(eventLines)) != sum.Count {
		t.Fatalf("line count %d != summary count %d", len(eventLines), sum.Count)
	}
	var prevID uint64
	var prevHash string
	for i, line := range eventLines {
		var r struct {
			ID                  uint64  `json:"id"`
			At                  int64   `json:"at"`
			TenantID            uint    `json:"tenant_id"`
			ActorKind           string  `json:"actor_kind"`
			ActorUserID         *uint   `json:"actor_user_id"`
			ActorName           string  `json:"actor_name"`
			OnBehalfOf          *string `json:"on_behalf_of"`
			Action              string  `json:"action"`
			ObjectKind          *string `json:"object_kind"`
			ObjectID            *string `json:"object_id"`
			ObjectName          *string `json:"object_name"`
			Result              string  `json:"result"`
			Code                *string `json:"code"`
			RetentionDaysBefore *int    `json:"retention_days_before"`
			RetentionDaysAfter  *int    `json:"retention_days_after"`
			RequestID           *string `json:"request_id"`
			ClientAddr          *string `json:"client_addr"`
			PeerAddr            *string `json:"peer_addr"`
			CredentialRef       *string `json:"credential_ref"`
			AnchorHash          *string `json:"anchor_hash"`
			HashVersion         int     `json:"hash_version"`
			PrevHash            string  `json:"prev_hash"`
			Hash                string  `json:"hash"`
		}
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("line %d: %v", i, err)
		}
		if r.HashVersion != 1 {
			t.Fatalf("line %d: hash_version=%d", i, r.HashVersion)
		}
		if i == 0 {
			firstID = r.ID
			firstPrev = r.PrevHash
		} else {
			if r.ID != prevID+1 || r.PrevHash != prevHash {
				t.Fatalf("line %d: broken link id=%d prev=%s want id=%d prev=%s", i, r.ID, r.PrevHash, prevID+1, prevHash)
			}
		}
		// Recompute v1 canonical encoding + SHA-256 independently.
		prevBytes, err := hex.DecodeString(r.PrevHash)
		if err != nil || len(prevBytes) != 32 {
			t.Fatalf("line %d: bad prev_hash", i)
		}
		enc := []byte{1}
		enc = binary.BigEndian.AppendUint64(enc, r.ID)
		enc = binary.BigEndian.AppendUint64(enc, uint64(r.At))
		enc = binary.BigEndian.AppendUint64(enc, uint64(r.TenantID))
		encText := func(b []byte, s string) []byte {
			return append(binary.BigEndian.AppendUint32(b, uint32(len(s))), s...)
		}
		encOptStr := func(b []byte, p *string) []byte {
			if p == nil {
				return append(b, 0)
			}
			return encText(append(b, 1), *p)
		}
		enc = encText(enc, r.ActorKind)
		if r.ActorUserID == nil {
			enc = append(enc, 0)
		} else {
			enc = binary.BigEndian.AppendUint64(append(enc, 1), uint64(*r.ActorUserID))
		}
		enc = encText(enc, r.ActorName)
		enc = encOptStr(enc, r.OnBehalfOf)
		enc = encText(enc, r.Action)
		enc = encOptStr(enc, r.ObjectKind)
		enc = encOptStr(enc, r.ObjectID)
		enc = encOptStr(enc, r.ObjectName)
		enc = encText(enc, r.Result)
		enc = encOptStr(enc, r.Code)
		for _, p := range []*int{r.RetentionDaysBefore, r.RetentionDaysAfter} {
			if p == nil {
				enc = append(enc, 0)
			} else {
				enc = binary.BigEndian.AppendUint64(append(enc, 1), uint64(*p))
			}
		}
		enc = encOptStr(enc, r.RequestID)
		enc = encOptStr(enc, r.ClientAddr)
		enc = encOptStr(enc, r.PeerAddr)
		enc = encOptStr(enc, r.CredentialRef)
		if r.AnchorHash == nil {
			enc = append(enc, 0)
		} else {
			ab, err := hex.DecodeString(*r.AnchorHash)
			if err != nil || len(ab) != 32 {
				t.Fatalf("line %d: bad anchor_hash", i)
			}
			enc = append(append(enc, 1), ab...)
		}
		h := sha256.New()
		h.Write(prevBytes)
		h.Write(enc)
		gotHash := hex.EncodeToString(h.Sum(nil))
		if gotHash != r.Hash {
			t.Fatalf("line %d (id=%d): computed hash %s != stored %s", i, r.ID, gotHash, r.Hash)
		}
		prevID, prevHash = r.ID, r.Hash
	}
	if sum.Count > 0 && (firstID != sum.FirstID || prevID != sum.LastID || prevHash != sum.LastHash) {
		t.Fatalf("summary mismatch: got (%d..%d %s) want (%d..%d %s)", firstID, prevID, prevHash, sum.FirstID, sum.LastID, sum.LastHash)
	}
	return sum.Count, sum.FromID, sum.ToID, sum.FirstID, sum.LastID, firstPrev, sum.LastHash
}

func TestAuditRetentionExportVerifyAndAcrossTenantsContract(t *testing.T) {
	mod := &a9AuditModule{}
	sv := newGateSite(t, mod).boot()
	st := sv.a.Store()
	tokens := secondTenantTokens(t, st)

	// Generate events across both tenants.
	for range 3 {
		if got := sv.answer(t, sv.admin, http.MethodPost, "/api/v1/x/auditui/note"); got != "204 -" {
			t.Fatalf("admin note = %s", got)
		}
		if got := sv.answer(t, tokens["carol"], http.MethodPost, "/api/v1/x/auditui/note"); got != "204 -" {
			t.Fatalf("carol note = %s", got)
		}
	}

	// 1) Host.AuditEventsAcrossTenants (privileged background read, ascending by id).
	all, err := mod.host.AuditEventsAcrossTenants(context.Background(), 0, 200)
	if err != nil || len(all) < 6 {
		t.Fatalf("AuditEventsAcrossTenants = %d, %v", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i].ID != all[i-1].ID+1 || all[i].PrevHash != all[i-1].Hash {
			t.Fatalf("chain discontinuity at %d: %+v -> %+v", i, all[i-1], all[i])
		}
	}

	// 2) Host.AuditRetention & Host.SetAuditRetention (self-audit deduplication + no-op).
	code, body := sv.callRaw(t, sv.admin, http.MethodGet, "/api/v1/x/auditui/retention")
	if code != http.StatusOK {
		t.Fatalf("GET retention = %d %s", code, body)
	}
	var ret dto.AuditRetentionStatus
	if err := json.Unmarshal(body, &ret); err != nil {
		t.Fatal(err)
	}
	if ret.RetentionDays != 180 || ret.Rows == nil || *ret.Rows != int64(len(all)) || ret.LimitRows == nil || *ret.LimitRows != store.AuditMaxRows || ret.EstimatedBytes == nil || *ret.EstimatedBytes <= 0 {
		t.Fatalf("unexpected retention status: %+v", ret)
	}
	if got := sv.answer(t, tokens["carol"], http.MethodGet, "/api/v1/x/auditui/retention"); got != "403 ACTION_NOT_ALLOWED audit.read" {
		t.Errorf("tenant admin GET retention = %s", got)
	}
	if got := sv.answer(t, tokens["carol"], http.MethodPut, "/api/v1/x/auditui/retention?days=90"); got != "403 ACTION_NOT_ALLOWED audit.retention_set" {
		t.Errorf("tenant admin PUT retention = %s", got)
	}

	// Unchanged set (180 -> 180) must leave NO audit event (no route-level ok!).
	beforeCount := len(all)
	code, body = sv.callRaw(t, sv.admin, http.MethodPut, "/api/v1/x/auditui/retention?days=180")
	if code != http.StatusOK {
		t.Fatalf("no-op PUT retention = %d %s", code, body)
	}
	afterNoop, _ := mod.host.AuditEventsAcrossTenants(context.Background(), 0, 200)
	if len(afterNoop) != beforeCount {
		t.Fatalf("no-op PUT retention added %d events, want 0", len(afterNoop)-beforeCount)
	}

	// Changed set (180 -> 90) writes EXACTLY ONE audit.retention_set event (no duplicate route-level ok!).
	code, body = sv.callRaw(t, sv.admin, http.MethodPut, "/api/v1/x/auditui/retention?days=90")
	if code != http.StatusOK {
		t.Fatalf("PUT retention 90 = %d %s", code, body)
	}
	afterSet, _ := mod.host.AuditEventsAcrossTenants(context.Background(), 0, 200)
	if len(afterSet) != beforeCount+1 {
		t.Fatalf("PUT retention added %d events, want 1", len(afterSet)-beforeCount)
	}
	last := afterSet[len(afterSet)-1]
	if last.Action != auditlog.ActionRetentionSet || last.RetentionDaysBefore == nil || *last.RetentionDaysBefore != 180 || last.RetentionDaysAfter == nil || *last.RetentionDaysAfter != 90 {
		t.Fatalf("unexpected retention_set event: %+v", last)
	}

	// 3) Host.ExportAuditEvents: standalone verifiable NDJSON + adjacent ranges + self-audit dedup.
	midAt := afterSet[len(afterSet)/2].At.UnixMilli()
	code, seg1 := sv.callRaw(t, sv.admin, http.MethodGet, "/api/v1/x/auditui/export?to="+strconv.FormatInt(midAt, 10))
	if code != http.StatusOK {
		t.Fatalf("export seg1 = %d %s", code, seg1)
	}
	c1, _, toID1, _, _, _, lastHash1 := verifyStandaloneNDJSON(t, seg1)
	code, seg2 := sv.callRaw(t, sv.admin, http.MethodGet, "/api/v1/x/auditui/export?from="+strconv.FormatInt(midAt, 10))
	if code != http.StatusOK {
		t.Fatalf("export seg2 = %d %s", code, seg2)
	}
	c2, fromID2, _, _, _, firstPrev2, _ := verifyStandaloneNDJSON(t, seg2)
	if c1 == 0 || c2 == 0 || fromID2 != toID1 || firstPrev2 != lastHash1 {
		t.Fatalf("adjacent export segments do not join: seg1(c=%d to=%d hash=%s) seg2(c=%d from=%d prev=%s)", c1, toID1, lastHash1, c2, fromID2, firstPrev2)
	}
	// Two exports added exactly two audit.read events (no route-level ok).
	afterExport, _ := mod.host.AuditEventsAcrossTenants(context.Background(), uint64(len(afterSet)), 200)
	if len(afterExport) != 2 || afterExport[0].Action != "audit.read" || afterExport[1].Action != "audit.read" {
		t.Fatalf("expected 2 audit.read self-audit events, got %+v", afterExport)
	}

	// Tenant admin export only returns tenant 2 and omits chain & peer_addr.
	code, tBody := sv.callRaw(t, tokens["carol"], http.MethodGet, "/api/v1/x/auditui/export")
	if code != http.StatusOK {
		t.Fatalf("tenant export = %d %s", code, tBody)
	}
	if strings.Contains(string(tBody), `"prev_hash"`) || strings.Contains(string(tBody), `"peer_addr"`) || strings.Contains(string(tBody), `"tenant_id"`) {
		t.Fatalf("tenant export leaked forbidden fields:\n%s", tBody)
	}
	if got := sv.answer(t, sv.admin, http.MethodGet, "/api/v1/x/auditui/export?action=auditui.note"); got != "400 FIELD_INVALID" {
		t.Errorf("unscoped action export = %s, want 400 FIELD_INVALID", got)
	}

	// 4) Host.VerifyAuditChain: paged verification + tampered row self-audit deduplication.
	if got := sv.answer(t, tokens["carol"], http.MethodPost, "/api/v1/x/auditui/verify"); got != "403 ACTION_NOT_ALLOWED audit.verify" {
		t.Errorf("tenant admin verify = %s", got)
	}
	code, vBody := sv.callRaw(t, sv.admin, http.MethodPost, "/api/v1/x/auditui/verify?limit=4")
	if code != http.StatusOK {
		t.Fatalf("verify page 1 = %d %s", code, vBody)
	}
	var vr dto.AuditVerifyResult
	if err := json.Unmarshal(vBody, &vr); err != nil || vr.Checked != 4 || vr.Done || vr.NextCursor == "" || len(vr.Broken) != 0 {
		t.Fatalf("verify page 1 = %+v, %v", vr, err)
	}
	code, vBody = sv.callRaw(t, sv.admin, http.MethodPost, "/api/v1/x/auditui/verify?cursor="+vr.NextCursor)
	if code != http.StatusOK {
		t.Fatalf("verify page 2 = %d %s", code, vBody)
	}
	if err := json.Unmarshal(vBody, &vr); err != nil || !vr.Done || len(vr.Broken) != 0 || vr.HeadID == 0 || len(vr.HeadHash) != 64 {
		t.Fatalf("verify page 2 = %+v, %v", vr, err)
	}

	// Tamper with row 2: VerifyAuditChain returns 200 with broken=[{AUDIT_CHAIN_BROKEN, 2}],
	// records ONE failed audit.verify event, and NO duplicate route-level ok!
	preTamper, _ := mod.host.AuditEventsAcrossTenants(context.Background(), 0, 200)
	if err := st.DB().Exec("UPDATE audit_events SET actor_name = 'tampered' WHERE id = 2").Error; err != nil {
		t.Fatal(err)
	}
	code, vBody = sv.callRaw(t, sv.admin, http.MethodPost, "/api/v1/x/auditui/verify")
	if code != http.StatusOK {
		t.Fatalf("verify tampered = %d %s", code, vBody)
	}
	if err := json.Unmarshal(vBody, &vr); err != nil || len(vr.Broken) != 1 || vr.Broken[0].ID != 2 || vr.Broken[0].Code != messages.ErrorAuditChainBroken {
		t.Fatalf("verify tampered = %+v, %v", vr, err)
	}
	postTamper, _ := mod.host.AuditEventsAcrossTenants(context.Background(), uint64(len(preTamper)), 200)
	if len(postTamper) != 1 || postTamper[0].Action != "audit.verify" || postTamper[0].Result != auditlog.ResultFailed || postTamper[0].Code != messages.ErrorAuditChainBroken {
		t.Fatalf("expected exactly 1 failed audit.verify event (no duplicate ok), got %+v", postTamper)
	}
}
