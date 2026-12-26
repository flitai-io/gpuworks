package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/cluster"
)

// Partway through an installation: one member has published its manifest, a
// pointer under another member's ID carries a key that is not that member's,
// and one member is not a voter. The progress read answers with one source and
// every receipt; the bootstrap reader still refuses the same database. The
// database is the store's SQL fixture; the member list is given.
func TestRemoteMaterialProgressAnswersWithPartialManifests(t *testing.T) {
	st, id, admissions := membershipFixture(t)
	live := []cluster.Member{
		{ID: 1, Address: admissions[0].Address, Role: "voter"},
		{ID: 2, Address: admissions[1].Address, Role: "voter"},
		{ID: 3, Address: admissions[2].Address, Role: "stand-by"},
	}
	provider, requester := admissions[0].KeyFingerprint, admissions[1].KeyFingerprint
	digest := func(i int) string {
		sum := sha256.Sum256([]byte(fmt.Sprintf("progress material %d", i)))
		return hex.EncodeToString(sum[:])
	}
	now := time.Now().UTC()
	for _, pointer := range []MaterialManifestRecord{
		{SourceMemberID: 1, ClusterID: id.ClusterID, SourceKey: provider, Digest: digest(0), Bytes: 10, RecordedAt: now},
		{SourceMemberID: 2, ClusterID: id.ClusterID, SourceKey: strings.Repeat("9", 64), Digest: digest(1), Bytes: 10, RecordedAt: now},
	} {
		if err := st.db.Create(&pointer).Error; err != nil {
			t.Fatal(err)
		}
	}
	for i := range 5 {
		if err := st.RecordMaterialRemoteReceipt(t.Context(), digest(10+i), uint64(2+i%2), int64(20+i)); err != nil {
			t.Fatal(err)
		}
	}
	read := func(requesterKey string) (int, int64, error) {
		pool, err := st.db.DB()
		if err != nil {
			t.Fatal(err)
		}
		tx, err := pool.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback() }()
		return readClosedClusterMaterialProgress(t.Context(), tx, id, live[0], provider, requesterKey, live, false)
	}
	sources, receipts, err := read(requester)
	if err != nil || sources != 1 || receipts != 5 {
		t.Fatalf("progress with one published source: sources=%d receipts=%d err=%v", sources, receipts, err)
	}
	pool, err := st.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = readClosedClusterMaterials(t.Context(), tx, id, live[0], provider, requester, live, false)
	_ = tx.Rollback()
	if err == nil {
		t.Fatal("the bootstrap reader accepted partial manifests and a non-voter")
	}

	// A requester that is not admitted is refused, as by the bootstrap reader.
	if _, _, err := read(strings.Repeat("8", 64)); !errors.Is(err, ErrClusterAdmissionRejected) {
		t.Fatalf("unknown requester: %v", err)
	}
	if _, err := st.RevokeClusterAdmission(t.Context(), id.ClusterID, admissions[2].KeyFingerprint); err != nil {
		t.Fatal(err)
	}
	// The revoked stand-by leaves the binding; the read still answers.
	if sources, receipts, err := read(requester); err != nil || sources != 1 || receipts != 5 {
		t.Fatalf("progress beside a revoked member: sources=%d receipts=%d err=%v", sources, receipts, err)
	}
	if err := st.db.Exec("UPDATE maintenance_phase SET phase='freezing', revision=revision+1").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := read(requester); !errors.Is(err, ErrMaintenanceNotServing) {
		t.Fatalf("progress while not serving: %v", err)
	}
}

func TestRemoteMaterialReadsEnforceAuditCompatibility(t *testing.T) {
	st := newAuditStore(t)
	id := ClusterIdentity{ID: 1, ClusterID: strings.Repeat("a", 32), CAFingerprint: strings.Repeat("b", 64), Protocol: ClusterProtocolVersion}
	if err := st.db.Create(&id).Error; err != nil {
		t.Fatal(err)
	}
	seed, err := st.InitializeClusterSeedAdmission(t.Context(), id.ClusterID, strings.Repeat("1", 64), "127.0.0.1:4101")
	if err != nil {
		t.Fatal(err)
	}
	admin := User{TenantID: 1, Username: "audit-admin", PasswordHash: "x", Role: "admin"}
	if err := st.db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	_, token, err := st.IssueClusterInvitation(t.Context(), id.ClusterID, admin.ID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := st.ClaimClusterInvitation(t.Context(), id.ClusterID, token, strings.Repeat("2", 64), "127.0.0.1:4102")
	if err != nil {
		t.Fatal(err)
	}
	live := []cluster.Member{
		{ID: 1, Address: seed.Address, Role: "voter"},
		{ID: 2, Address: peer.Address, Role: "voter"},
	}
	pool, err := st.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	// Non-audit reader is refused with AUDIT_REQUIRED.
	if _, _, err := readClosedClusterMaterialProgress(t.Context(), tx, id, live[0], seed.KeyFingerprint, peer.KeyFingerprint, live, false); refusalCode(err) != "AUDIT_REQUIRED" {
		t.Fatalf("progress with audit=false: err=%v, want AUDIT_REQUIRED", err)
	}
	if _, _, _, err := readClosedClusterMaterials(t.Context(), tx, id, live[0], seed.KeyFingerprint, peer.KeyFingerprint, live, false); refusalCode(err) != "AUDIT_REQUIRED" {
		t.Fatalf("materials with audit=false: err=%v, want AUDIT_REQUIRED", err)
	}
	// Audit-capable reader succeeds.
	if sources, receipts, err := readClosedClusterMaterialProgress(t.Context(), tx, id, live[0], seed.KeyFingerprint, peer.KeyFingerprint, live, true); err != nil || sources != 0 || receipts != 0 {
		t.Fatalf("progress with audit=true: sources=%d receipts=%d err=%v", sources, receipts, err)
	}
}
