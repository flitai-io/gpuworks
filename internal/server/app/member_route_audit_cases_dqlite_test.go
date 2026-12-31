//go:build linux && dqlite

package app

import (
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
	"gpuworks.ai/gpuworks/internal/server/store"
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
}
