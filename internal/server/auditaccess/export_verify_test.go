package auditaccess

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auditlog/auditlogtest"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

type stubExportSource struct {
	reader auditlog.Reader
	fromID uint64
	toID   uint64
	pages  map[uint64]struct {
		rows     []ChainRow
		oldestID uint64
	}
}

func (s stubExportSource) AuditReader() (auditlog.Reader, error) { return s.reader, nil }
func (s stubExportSource) ResolveAuditExportRange(context.Context, int64, int64, time.Time) (uint64, uint64, error) {
	return s.fromID, s.toID, nil
}
func (s stubExportSource) ReadAuditChainRange(_ context.Context, fromID, _ uint64, _ int) ([]ChainRow, uint64, error) {
	p := s.pages[fromID]
	return p.rows, p.oldestID, nil
}

type chainedStubReader struct{ auditlog.Reader }

func (chainedStubReader) Capabilities() auditlog.Capabilities {
	return auditlog.Capabilities{Transactional: true, Chain: true, TrimBySize: true}
}

func platformAdminCtx() context.Context {
	return auth.WithClaims(context.Background(), auth.Claims{UserID: 1, Username: "admin", Role: "admin", TenantID: 1})
}

func tenantAdminCtx(tenant uint) context.Context {
	return auth.WithClaims(context.Background(), auth.Claims{UserID: 2, Username: "carol", Role: "admin", TenantID: tenant})
}

func TestExportTrimOverrunAbortsWithoutSummary(t *testing.T) {
	src := stubExportSource{
		reader: chainedStubReader{&auditlogtest.Memory{}},
		fromID: 10,
		toID:   12,
		pages: map[uint64]struct {
			rows     []ChainRow
			oldestID uint64
		}{
			// Trim deleted row 10 before export read it: oldestID is now 11.
			10: {rows: []ChainRow{{ID: 11, Hash: strings.Repeat("a", 64)}}, oldestID: 11},
		},
	}
	var out bytes.Buffer
	started, err := Export(platformAdminCtx(), src, ExportFilter{}, ExportFormatNDJSON, &out, time.Now())
	if !started || !errors.Is(err, ErrExportTrimOverrun) {
		t.Fatalf("Export = started:%v err:%v, want started:true ErrExportTrimOverrun", started, err)
	}
	if strings.Contains(out.String(), `"summary"`) {
		t.Fatalf("summary line must not be written on trim overrun: %s", out.String())
	}
}

func TestExportNonChainStorageAndTenantCSV(t *testing.T) {
	mem := &auditlogtest.Memory{}
	base := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	if err := mem.Append(context.Background(), []auditlog.Event{
		{At: base.UnixMilli(), TenantID: 1, ActorKind: auditlog.ActorSession, ActorUserID: 1, ActorName: "admin", Action: "settings.manage", Result: auditlog.ResultOK, PeerAddr: "10.0.0.1"},
		{At: base.Add(time.Second).UnixMilli(), TenantID: 2, ActorKind: auditlog.ActorSession, ActorUserID: 2, ActorName: "carol", Action: "deployments.create", Result: auditlog.ResultOK, PeerAddr: "10.0.0.2"},
	}); err != nil {
		t.Fatal(err)
	}
	src := stubExportSource{reader: mem}

	// Non-chain platform NDJSON export has no chain columns and count-only summary.
	var ndjson bytes.Buffer
	started, err := Export(platformAdminCtx(), src, ExportFilter{}, ExportFormatNDJSON, &ndjson, base.Add(time.Minute))
	if !started || err != nil {
		t.Fatalf("non-chain platform NDJSON = %v, %v", started, err)
	}
	lines := strings.Split(strings.TrimSpace(ndjson.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 2 events + 1 summary line, got %d:\n%s", len(lines), ndjson.String())
	}
	var summary map[string]any
	if err := json.Unmarshal([]byte(lines[2]), &summary); err != nil {
		t.Fatal(err)
	}
	if summary["summary"] != true || summary["count"] != float64(2) || summary["from_id"] != nil || summary["last_hash"] != nil {
		t.Fatalf("unexpected non-chain summary: %v", summary)
	}

	// Tenant admin CSV export includes only tenant 2 and omits tenant_id/peer_addr.
	var csvBuf bytes.Buffer
	started, err = Export(tenantAdminCtx(2), src, ExportFilter{}, ExportFormatCSV, &csvBuf, base.Add(time.Minute))
	if !started || err != nil {
		t.Fatalf("tenant CSV = %v, %v", started, err)
	}
	recs, err := csv.NewReader(&csvBuf).ReadAll()
	if err != nil || len(recs) != 2 {
		t.Fatalf("tenant CSV records = %v, %v", recs, err)
	}
	for _, col := range recs[0] {
		if col == "tenant_id" || col == "peer_addr" || col == "hash" || col == "id" {
			t.Errorf("tenant CSV leaked forbidden column %q", col)
		}
	}
	if recs[1][3] != "carol" {
		t.Errorf("tenant CSV exported wrong actor: %v", recs[1])
	}

	// Tenant admin passing tenant_id or client_addr is refused with FIELD_INVALID.
	for _, f := range []ExportFilter{
		{TenantID: 2},
		{ClientAddr: "1.2.3.4"},
		{CredentialRef: "s:123"},
	} {
		var p *messages.ProductError
		if started, err := Export(tenantAdminCtx(2), src, f, ExportFormatNDJSON, &bytes.Buffer{}, base); started || !errors.As(err, &p) || p.Code() != messages.ErrorFieldInvalid {
			t.Errorf("tenant filter %+v = started:%v err:%v, want FIELD_INVALID", f, started, err)
		}
	}
}

func TestVerifyCursorAndLimit(t *testing.T) {
	hash := bytes.Repeat([]byte{0xab}, 32)
	cur := FormatVerifyCursor(42, hash)
	id, got, err := ParseVerifyCursor(cur)
	if err != nil || id != 42 || !bytes.Equal(got, hash) {
		t.Fatalf("round-trip = %d %x %v", id, got, err)
	}
	for _, bad := range []string{"bad", "0:" + strings.Repeat("a", 64), "1:short", "1:" + strings.Repeat("z", 64)} {
		var p *messages.ProductError
		if _, _, err := ParseVerifyCursor(bad); !errors.As(err, &p) || p.Code() != messages.ErrorFieldInvalid {
			t.Errorf("ParseVerifyCursor(%q) = %v, want FIELD_INVALID", bad, err)
		}
	}
	if lim, err := CheckVerifyLimit(0, 100_000); err != nil || lim != 100_000 {
		t.Fatalf("limit 0 = %d, %v", lim, err)
	}
	var p *messages.ProductError
	if _, err := CheckVerifyLimit(100_001, 100_000); !errors.As(err, &p) || p.Code() != messages.ErrorFieldInvalid {
		t.Fatalf("limit 100001 = %v, want FIELD_INVALID", err)
	}
}
