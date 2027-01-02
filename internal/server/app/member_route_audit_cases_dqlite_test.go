//go:build linux && dqlite

package app

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/enrollment"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/testport"
)

func TestDqliteAdminSessionAndCertificateRenewalHandlersRecordAudit(t *testing.T) {
	t.Run("admin-session handler", func(t *testing.T) {
		st := openAuditedMemberStore(t, "dqlite-admin-session")
		if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "gpuworks-test-password-2026"); err != nil {
			t.Fatal(err)
		}
		h := adminSessionHandler(st, func() string { return "member-1" }, nil, nil, slog.New(slog.DiscardHandler))
		before := len(memberAuditEvents(t, st))
		req := httptest.NewRequest(http.MethodPost, "/admin-session", strings.NewReader(`{"user":"admin","actor":"root"}`))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("admin-session = %d %s", rec.Code, rec.Body)
		}
		var out LocalAdminSessionResult
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		rows := memberAuditEvents(t, st)[before:]
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != auditlog.ActorSystem || ev.ActorName != store.AuditSourceAdminSession ||
			ev.Action != auth.AuditSignIn || derefStr(ev.ObjectKind) != "user" || derefStr(ev.ObjectName) != "admin" ||
			derefStr(ev.CredentialRef) != auth.SessionRef(store.HashToken(out.Token)) {
			t.Errorf("admin-session audit = %+v", ev)
		}
		if strings.Contains(derefStr(ev.CredentialRef), out.Token) {
			t.Errorf("admin-session audit leaked raw token")
		}
	})

	t.Run("certificate-renewal handler", func(t *testing.T) {
		st := openAuditedMemberStore(t, "dqlite-cert-renewal")
		now := time.Now().UTC()
		clusterID := strings.Repeat("c", 32)
		ca, caKey, err := identity.NewAuthority(clusterID, now)
		if err != nil {
			t.Fatal(err)
		}
		pin, err := identity.CertificateFingerprint(ca)
		if err != nil {
			t.Fatal(err)
		}
		authority, err := identity.LoadAuthority(ca, caKey, clusterID, pin, now)
		if err != nil {
			t.Fatal(err)
		}
		trust, err := identity.NewTrust(ca, clusterID, pin, now)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.InitializeClusterIdentity(t.Context(), store.ClusterIdentity{
			ClusterID: clusterID, CAFingerprint: pin, Protocol: store.ClusterProtocolVersion,
		}); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "gpuworks-test-password-2026"); err != nil {
			t.Fatal(err)
		}
		keyPEM, err := identity.NewMemberKey()
		if err != nil {
			t.Fatal(err)
		}
		csrPEM, err := identity.NewMemberCSR(keyPEM)
		if err != nil {
			t.Fatal(err)
		}
		fp, err := identity.CSRKeyFingerprint(csrPEM)
		if err != nil {
			t.Fatal(err)
		}
		addr := "10.0.0.2:9900"
		_, token, err := st.IssueClusterInvitation(t.Context(), clusterID, 1, 10*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ClaimClusterInvitation(t.Context(), clusterID, token, fp, addr); err != nil {
			t.Fatal(err)
		}
		certPEM, err := authority.IssueMemberCertificate(csrPEM, fp, addr, "", now)
		if err != nil {
			t.Fatal(err)
		}
		block, _ := pem.Decode(certPEM)
		leaf, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}

		r := chi.NewRouter()
		bundle := &enrollmentBundle{info: EnrollmentInfo{ClusterID: clusterID, CAFingerprint: pin, Protocol: store.ClusterProtocolVersion}, trust: trust, issuer: authority}
		registerCertificateRenewal(r, bundle, st, nil)

		before := len(memberAuditEvents(t, st))
		body, _ := json.Marshal(enrollment.ClusterCertificateRenewalRequest{CSRPEM: string(csrPEM)})
		req := httptest.NewRequest(http.MethodPost, enrollment.ClusterCertificateRenewalPath, strings.NewReader(string(body)))
		req.TLS = &tls.ConnectionState{
			HandshakeComplete: true,
			PeerCertificates:  []*x509.Certificate{leaf},
			VerifiedChains:    [][]*x509.Certificate{{leaf}},
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("certificate-renewal = %d %s", rec.Code, rec.Body)
		}
		rows := memberAuditEvents(t, st)[before:]
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster_member" ||
			derefStr(ev.ObjectID) != fp || derefStr(ev.ObjectName) != addr || ev.Result != store.AuditResultOK {
			t.Errorf("certificate-renewal audit = %+v", ev)
		}
	})

	t.Run("live-expand adopt and promote handlers", func(t *testing.T) {
		st := openAuditedMemberStore(t, "dqlite-live-expand-audit")
		var adopted, active bool
		dbAddr := testport.Address(t)
		enrollAddr := testport.Address(t)
		auditFn := func(ctx context.Context, action, obj string, err error) {
			if err == nil {
				st.AppendClusterMemberAudit(ctx, "admin-session.sock", obj, action)
			}
		}
		hooks := liveexpand.NewOrchestrator(
			liveexpand.AdoptDeps{
				Capabilities: func(context.Context) liveexpand.Capabilities {
					return liveexpand.Capabilities{OnlineExpand: true, HasClusterIdentity: adopted, RuntimeActive: active, DatabaseAddress: dbAddr}
				},
				Adopt: func(context.Context, liveexpand.AdoptRequest, string) (liveexpand.AdoptResult, error) {
					adopted = true
					return liveexpand.AdoptResult{ClusterID: "cid-audit-1", CAFingerprint: "pin-1", MemberID: 1, Address: dbAddr}, nil
				},
				Activate: func() error { active = true; return nil },
				Audit:    auditFn,
			},
			liveexpand.PromoteDeps{
				Promote: func(context.Context) (int, error) { return 3, nil },
				Audit:   auditFn,
			},
		)
		r := chi.NewRouter()
		liveexpand.RegisterHandlers(r, hooks)

		// Failed promote before adopt must leave 0 audit events.
		before := len(memberAuditEvents(t, st))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/expand/promote", strings.NewReader(`{}`)))
		if rec.Code != http.StatusConflict {
			t.Fatalf("pre-adopt promote = %d %s, want 409", rec.Code, rec.Body)
		}
		if got := len(memberAuditEvents(t, st)) - before; got != 0 {
			t.Fatalf("failed promote emitted %d audit events, want 0", got)
		}

		// Successful POST /expand/adopt records 1 audit event.
		adoptBody, _ := json.Marshal(liveexpand.AdoptRequest{Listen: enrollAddr, PublicURL: "https://" + enrollAddr, DatabaseAddress: dbAddr})
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/expand/adopt", strings.NewReader(string(adoptBody))))
		if rec.Code != http.StatusOK {
			t.Fatalf("adopt = %d %s", rec.Code, rec.Body)
		}
		rows := memberAuditEvents(t, st)[before:]
		if len(rows) != 1 || rows[0].ActorKind != store.AuditActorClusterMember || rows[0].ActorName != "admin-session.sock" ||
			rows[0].Action != auth.ActionServerConfigure.Name() || derefStr(rows[0].ObjectKind) != "cluster_member" || derefStr(rows[0].ObjectID) != "cid-audit-1" {
			t.Fatalf("adopt audit rows = %+v", rows)
		}

		// Successful POST /expand/promote records 1 audit event.
		beforePromote := len(memberAuditEvents(t, st))
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/expand/promote", strings.NewReader(`{}`)))
		if rec.Code != http.StatusOK {
			t.Fatalf("promote = %d %s", rec.Code, rec.Body)
		}
		pRows := memberAuditEvents(t, st)[beforePromote:]
		if len(pRows) != 1 || pRows[0].ActorKind != store.AuditActorClusterMember || pRows[0].ActorName != "admin-session.sock" ||
			pRows[0].Action != auth.ActionServerConfigure.Name() || derefStr(pRows[0].ObjectKind) != "cluster_member" || derefStr(pRows[0].ObjectID) != dbAddr {
			t.Fatalf("promote audit rows = %+v", pRows)
		}
	})
}
