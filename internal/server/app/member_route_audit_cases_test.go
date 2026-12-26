package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/clustermembers"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// Behavioral audit coverage for all 8 member and local routes listed in
// memberAuditedRoutes (ADR 0104 2026-12-20 revision item 5):
//   - * /admin-session (in-tx, system source admin_session, auth.sign_in)
//   - POST /_cluster/admission/member-id (in-tx, cluster_member, server.configure)
//   - POST /_cluster/enrollment-origin (in-tx, cluster_member, server.configure)
//   - POST /_cluster/certificate-renewal (afterEffect, cluster_member, server.configure)
//   - POST /_cluster/members/clear-address (afterEffect, cluster_member, server.configure)
//   - POST /_cluster/members/leave (afterEffect, cluster_member, server.configure)
//   - POST /_cluster/replacement (afterEffect, cluster_member, server.configure)
//   - POST /_cluster/upgrade (afterEffect, cluster_member, server.configure)

func openAuditedMemberStore(t *testing.T, name string) *store.Store {
	t.Helper()
	st, err := store.OpenWith(memdb.DSN(t, name), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func memberAuditEvents(t *testing.T, st *store.Store) []store.AuditEvent {
	t.Helper()
	var rows []store.AuditEvent
	if err := st.DB().Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func seedClusterAdmission(t *testing.T, st *store.Store, clusterID, key, addr string) {
	t.Helper()
	if _, err := st.InitializeClusterIdentity(t.Context(), store.ClusterIdentity{
		ClusterID: clusterID, CAFingerprint: strings.Repeat("f", 64), Protocol: store.ClusterProtocolVersion,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	_, token, err := st.IssueClusterInvitation(t.Context(), clusterID, 1, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ClaimClusterInvitation(t.Context(), clusterID, token, key, addr); err != nil {
		t.Fatal(err)
	}
}

func TestMemberRouteAdminSessionAuditInTxAndSecretSafe(t *testing.T) {
	st := openAuditedMemberStore(t, "admin-session")
	if _, _, _, err := st.EnsureAdmin(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), "admin", "gpuworks-test-password-2026"); err != nil {
		t.Fatal(err)
	}
	admin, ok := st.VerifyUser("admin", "gpuworks-test-password-2026")
	if !ok {
		t.Fatal("missing admin")
	}
	before := len(memberAuditEvents(t, st))
	rawToken, sess, err := st.CreateManagementSession(t.Context(), store.SystemAudit(store.AuditSourceAdminSession, auth.AuditSignIn), admin, 15*time.Minute, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	rows := memberAuditEvents(t, st)[before:]
	if len(rows) != 1 {
		t.Fatalf("events = %d, want 1", len(rows))
	}
	ev := rows[0]
	if ev.ActorKind != auditlog.ActorSystem || ev.ActorName != store.AuditSourceAdminSession ||
		ev.Action != auth.AuditSignIn || derefStr(ev.ObjectKind) != "user" || derefStr(ev.ObjectName) != "admin" ||
		derefStr(ev.CredentialRef) != auth.SessionRef(sess.TokenHash) || ev.Result != store.AuditResultOK {
		t.Errorf("admin-session audit = %+v", ev)
	}
	if strings.Contains(derefStr(ev.CredentialRef), rawToken) || strings.Contains(derefStr(ev.CredentialRef), sess.TokenHash) {
		t.Errorf("admin-session audit leaked secret in credential_ref: %q", derefStr(ev.CredentialRef))
	}

	// Rollback on audit failure: session is not created when audit insert aborts.
	var beforeCount int64
	if err := st.DB().Model(&store.ManagementSession{}).Count(&beforeCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := st.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateManagementSession(t.Context(), store.SystemAudit(store.AuditSourceAdminSession, auth.AuditSignIn), admin, 15*time.Minute, 15*time.Minute); err == nil {
		t.Fatal("expected CreateManagementSession to fail when audit_events insert aborts")
	}
	var afterCount int64
	if err := st.DB().Model(&store.ManagementSession{}).Count(&afterCount).Error; err != nil {
		t.Fatal(err)
	}
	if afterCount != beforeCount {
		t.Errorf("management session persisted despite audit rollback: before=%d after=%d", beforeCount, afterCount)
	}
}

func TestMemberRouteAdmissionMemberIDAndOriginAuditInTx(t *testing.T) {
	clusterID := strings.Repeat("c", 32)
	key := strings.Repeat("a", 64)
	addr := "10.0.0.2:9900"

	t.Run("admission member-id", func(t *testing.T) {
		st := openAuditedMemberStore(t, "member-id")
		seedClusterAdmission(t, st, clusterID, key, addr)
		key2 := strings.Repeat("b", 64)
		_, token2, err := st.IssueClusterInvitation(t.Context(), clusterID, 1, 10*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.ClaimClusterInvitation(t.Context(), clusterID, token2, key2, "10.0.0.3:9900"); err != nil {
			t.Fatal(err)
		}
		before := len(memberAuditEvents(t, st))

		existing := []cluster.Member{{ID: 1, Address: "10.0.0.1:9900"}}
		if err := st.SetClusterAdmissionMemberID(t.Context(), clusterID, key, 2, existing); err != nil {
			t.Fatal(err)
		}
		rows := memberAuditEvents(t, st)[before:]
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster_member" ||
			derefStr(ev.ObjectID) != key || derefStr(ev.ObjectName) != addr || ev.Result != store.AuditResultOK {
			t.Errorf("member-id audit = %+v", ev)
		}
		// Idempotent repeat leaves no extra row.
		if err := st.SetClusterAdmissionMemberID(t.Context(), clusterID, key, 2, existing); err != nil {
			t.Fatal(err)
		}
		if got := len(memberAuditEvents(t, st)) - before; got != 1 {
			t.Errorf("repeat left %d events, want 1", got)
		}
		// Rollback on audit failure.
		if err := st.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
			t.Fatal(err)
		}
		if err := st.SetClusterAdmissionMemberID(t.Context(), clusterID, key2, 3, existing); err == nil {
			t.Fatal("expected rollback error when audit_events insert aborts")
		}
		adms, err := st.ClusterAdmissionsWithWindows(t.Context(), clusterID)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range adms {
			if a.KeyFingerprint == key2 && a.MemberID != 0 {
				t.Errorf("member_id persisted despite audit rollback: %+v", a)
			}
		}
	})

	t.Run("enrollment-origin", func(t *testing.T) {
		st := openAuditedMemberStore(t, "enrollment-origin")
		seedClusterAdmission(t, st, clusterID, key, addr)
		id, err := st.ClusterIdentity(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		before := len(memberAuditEvents(t, st))

		changed, err := st.SetClusterEnrollmentOriginForVerifiedKeyChanged(t.Context(), id, key, "https://10.0.0.2:9910")
		if err != nil || !changed {
			t.Fatalf("changed=%v err=%v", changed, err)
		}
		rows := memberAuditEvents(t, st)[before:]
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster_member" ||
			derefStr(ev.ObjectID) != key || derefStr(ev.ObjectName) != addr || ev.Result != store.AuditResultOK {
			t.Errorf("enrollment-origin audit = %+v", ev)
		}
		// Repeat with same origin leaves no extra row.
		changed, err = st.SetClusterEnrollmentOriginForVerifiedKeyChanged(t.Context(), id, key, "https://10.0.0.2:9910")
		if err != nil || changed {
			t.Fatalf("repeat changed=%v err=%v", changed, err)
		}
		if got := len(memberAuditEvents(t, st)) - before; got != 1 {
			t.Errorf("repeat left %d events, want 1", got)
		}
		// Rollback on audit failure.
		if err := st.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetClusterEnrollmentOriginForVerifiedKeyChanged(t.Context(), id, key, "https://10.0.0.9:9910"); err == nil {
			t.Fatal("expected rollback error when audit_events insert aborts")
		}
		adm, _, err := st.ClusterCertificateAuthorization(t.Context(), clusterID, key)
		if err != nil {
			t.Fatal(err)
		}
		if adm.EnrollmentOrigin != "https://10.0.0.2:9910" {
			t.Errorf("enrollment_origin changed despite audit rollback: %q", adm.EnrollmentOrigin)
		}
	})
}

func TestMemberRoutesAfterEffectAudit(t *testing.T) {
	clusterID := strings.Repeat("c", 32)
	key1, key2, key3, key4 := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64), strings.Repeat("4", 64)
	addr1, addr2, addr3, addr4 := "10.0.0.1:9900", "10.0.0.2:9900", "10.0.0.3:9900", "10.0.0.4:9900"

	t.Run("certificate-renewal", func(t *testing.T) {
		st := openAuditedMemberStore(t, "cert-renewal")
		st.AppendClusterMemberAudit(t.Context(), addr2, key2, addr2)
		rows := memberAuditEvents(t, st)
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr2 ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster_member" ||
			derefStr(ev.ObjectID) != key2 || derefStr(ev.ObjectName) != addr2 || ev.Result != store.AuditResultOK {
			t.Errorf("certificate-renewal audit = %+v", ev)
		}
	})

	t.Run("clear-address", func(t *testing.T) {
		st := openAuditedMemberStore(t, "clear-address")
		revoked := time.Now().Add(-time.Hour)
		node := &fakeClusterNode{
			self:    1,
			leader:  cluster.Member{ID: 1, Address: addr1, Role: "voter"},
			members: []cluster.Member{{ID: 1, Address: addr1, Role: "voter"}, {ID: 9, Address: addr2, Role: "spare"}},
		}
		adms := []clustermembers.Admission{
			{KeyFingerprint: key1, Address: addr1, MemberID: 1},
			{KeyFingerprint: key2, Address: addr2}, // active holder of addr2, not bound to stale member 9
			{KeyFingerprint: key3, Address: addr2, MemberID: 9, RevokedAt: &revoked},
		}
		svc := clustermembers.New(clusterID, node, func(context.Context) ([]clustermembers.Admission, error) { return adms, nil }, &fakeClusterChange{}, nil).
			WithAudit(st.AppendClusterMemberAudit)
		if err := svc.ClearAddress(t.Context(), key2, 9); err != nil {
			t.Fatal(err)
		}
		rows := memberAuditEvents(t, st)
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr2 ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster_member" ||
			derefStr(ev.ObjectID) != "9" || derefStr(ev.ObjectName) != addr2 || ev.Result != store.AuditResultOK {
			t.Errorf("clear-address audit = %+v", ev)
		}
	})

	t.Run("leave", func(t *testing.T) {
		st := openAuditedMemberStore(t, "leave")
		node := &fakeClusterNode{
			self:    1,
			leader:  cluster.Member{ID: 1, Address: addr1, Role: "voter"},
			members: []cluster.Member{{ID: 1, Address: addr1, Role: "voter"}, {ID: 2, Address: addr2, Role: "spare"}},
		}
		adms := []clustermembers.Admission{
			{KeyFingerprint: key1, Address: addr1, MemberID: 1},
			{KeyFingerprint: key2, Address: addr2, MemberID: 2},
		}
		svc := clustermembers.New(clusterID, node, func(context.Context) ([]clustermembers.Admission, error) { return adms, nil }, &fakeClusterChange{}, nil).
			WithAudit(st.AppendClusterMemberAudit)
		if err := svc.Leave(t.Context(), key2, 2); err != nil {
			t.Fatal(err)
		}
		rows := memberAuditEvents(t, st)
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr2 ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster_member" ||
			derefStr(ev.ObjectID) != key2 || derefStr(ev.ObjectName) != addr2 || ev.Result != store.AuditResultOK {
			t.Errorf("leave audit = %+v", ev)
		}
	})

	t.Run("replacement", func(t *testing.T) {
		st := openAuditedMemberStore(t, "replacement")
		now := time.Now().UTC()
		readEnd := now.Add(time.Hour)
		node := &fakeClusterNode{
			self:   1,
			leader: cluster.Member{ID: 1, Address: addr1, Role: "voter"},
			members: []cluster.Member{
				{ID: 1, Address: addr1, Role: "voter"},
				{ID: 2, Address: addr2, Role: "voter"},
				{ID: 3, Address: addr3, Role: "voter"},
				{ID: 4, Address: addr4, Role: "spare"},
			},
		}
		adms := []clustermembers.Admission{
			{KeyFingerprint: key1, Address: addr1, MemberID: 1, AdmittedAt: now.Add(-2 * time.Hour)},
			{KeyFingerprint: key2, Address: addr2, MemberID: 2, AdmittedAt: now.Add(-2 * time.Hour)},
			{KeyFingerprint: key3, Address: addr3, MemberID: 3, AdmittedAt: now.Add(-2 * time.Hour)},
			{KeyFingerprint: key4, Address: addr4, MemberID: 4, AdmittedAt: now, ReadWindowEndsAt: &readEnd, ReplacesKeyFingerprint: key3},
		}
		svc := clustermembers.New(clusterID, node, func(context.Context) ([]clustermembers.Admission, error) { return adms, nil }, &fakeClusterChange{}, nil).
			WithAudit(st.AppendClusterMemberAudit)
		resp, err := svc.AdvanceReplacement(t.Context(), key4, 4, now)
		if err != nil || resp.Stage != clustermembers.ReplacementStageCompleted {
			t.Fatalf("AdvanceReplacement = %+v, %v", resp, err)
		}
		rows := memberAuditEvents(t, st)
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr4 ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster_member" ||
			derefStr(ev.ObjectID) != key3 || derefStr(ev.ObjectName) != addr3 || ev.Result != store.AuditResultOK {
			t.Errorf("replacement audit = %+v", ev)
		}
	})

	t.Run("upgrade", func(t *testing.T) {
		st := openAuditedMemberStore(t, "upgrade")
		st.AppendClusterUpgradeAudit(t.Context(), addr1, clusterID)
		rows := memberAuditEvents(t, st)
		if len(rows) != 1 {
			t.Fatalf("events = %d, want 1", len(rows))
		}
		ev := rows[0]
		if ev.ActorKind != store.AuditActorClusterMember || ev.ActorName != addr1 ||
			ev.Action != auth.ActionServerConfigure.Name() || derefStr(ev.ObjectKind) != "cluster" ||
			derefStr(ev.ObjectID) != clusterID || derefStr(ev.ObjectName) != clusterID || ev.Result != store.AuditResultOK {
			t.Errorf("upgrade audit = %+v", ev)
		}
		// Drop audit_events to simulate a pre-audit schema during initial upgrade:
		// AppendClusterUpgradeAudit must be a clean no-op without panic.
		if err := st.DB().Exec(`DROP TABLE audit_events`).Error; err != nil {
			t.Fatal(err)
		}
		st.AppendClusterUpgradeAudit(t.Context(), addr1, clusterID)
	})
}

type fakeClusterNode struct {
	self    uint64
	leader  cluster.Member
	members []cluster.Member
}

func (n *fakeClusterNode) Self() uint64                                      { return n.self }
func (n *fakeClusterNode) Members(context.Context) ([]cluster.Member, error) { return n.members, nil }
func (n *fakeClusterNode) Leader(context.Context) (cluster.Member, error)    { return n.leader, nil }
func (n *fakeClusterNode) Answers(context.Context, string) error             { return nil }

type fakeClusterChange struct{}

func (c *fakeClusterChange) Remove(context.Context, uint64, string, bool) error          { return nil }
func (c *fakeClusterChange) Replace(context.Context, uint64, uint64, string, bool) error { return nil }
func (c *fakeClusterChange) DemoteUnresponsiveVoter(context.Context, uint64) error       { return nil }
func (c *fakeClusterChange) PromoteSpareToVoter(context.Context, uint64) error           { return nil }
func (c *fakeClusterChange) TransferLeadershipAway(context.Context, uint64, uint64) (cluster.Member, bool, error) {
	return cluster.Member{}, false, nil
}
