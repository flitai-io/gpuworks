//go:build linux && dqlite

package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/canonical/go-dqlite/v3/client"
	"gopkg.in/yaml.v3"

	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
)

func validSparseProofFixture() (SparseMembershipProof, uint64, string, string) {
	clusterID := strings.Repeat("a", 32)
	pin := strings.Repeat("b", 64)
	k1, k2, k3, k4 := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64), strings.Repeat("4", 64)
	proof := SparseMembershipProof{
		ClusterID:          clusterID,
		CAFingerprint:      pin,
		Protocol:           ClusterProtocolVersion,
		Term:               5,
		Index:              42,
		ConfigurationIndex: 17,
		LeaderID:           10,
		Members: []ClusterTransportMember{
			{ID: 10, Address: "127.0.0.1:9001", Role: "voter", KeyFingerprint: k1},
			{ID: 20, Address: "127.0.0.1:9002", Role: "voter", KeyFingerprint: k2},
			{ID: 30, Address: "127.0.0.1:9003", Role: "voter", KeyFingerprint: k3},
			{ID: 40, Address: "127.0.0.1:9004", Role: "spare", KeyFingerprint: k4},
		},
	}
	return proof, 40, "127.0.0.1:9004", k4
}

func TestValidateSparseMembershipProofAcceptsAdmittedSpareAndOrdersVotersFirst(t *testing.T) {
	proof, selfID, selfAddr, selfKey := validSparseProofFixture()
	// Add a second non-voter peer before voters to verify voter-first ordering.
	k5 := strings.Repeat("5", 64)
	proof.Members = append([]ClusterTransportMember{
		{ID: 50, Address: "127.0.0.1:9005", Role: "spare", KeyFingerprint: k5},
	}, proof.Members...)
	seeds, err := ValidateSparseMembershipProof(proof, selfID, selfAddr, selfKey)
	if err != nil {
		t.Fatalf("ValidateSparseMembershipProof: %v", err)
	}
	want := []string{"127.0.0.1:9001", "127.0.0.1:9002", "127.0.0.1:9003", "127.0.0.1:9005"}
	if !slices.Equal(seeds, want) {
		t.Fatalf("seeds = %v, want %v", seeds, want)
	}
}

func TestValidateSparseMembershipProofRefusesNonSpareAndMismatchedMembers(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*SparseMembershipProof)
		wantErr error
	}{
		{
			name: "wiped voter refused",
			mutate: func(p *SparseMembershipProof) {
				p.Members[3].Role = "voter"
			},
			wantErr: ErrSparseNonSpareDirectory,
		},
		{
			name: "wiped stand-by refused",
			mutate: func(p *SparseMembershipProof) {
				p.Members[3].Role = "stand-by"
			},
			wantErr: ErrSparseNonSpareDirectory,
		},
		{
			name: "self as leader refused",
			mutate: func(p *SparseMembershipProof) {
				p.LeaderID = 40
				p.Members[3].Role = "voter"
			},
			wantErr: ErrSparseNonSpareDirectory,
		},
		{
			name: "removed member refused",
			mutate: func(p *SparseMembershipProof) {
				p.Members = p.Members[:3]
			},
			wantErr: ErrClusterAdmissionRejected,
		},
		{
			name: "address mismatch for local ID",
			mutate: func(p *SparseMembershipProof) {
				p.Members[3].Address = "127.0.0.1:9999"
			},
			wantErr: ErrClusterIdentityConflict,
		},
		{
			name: "key mismatch for local ID",
			mutate: func(p *SparseMembershipProof) {
				p.Members[3].KeyFingerprint = strings.Repeat("9", 64)
			},
			wantErr: ErrClusterIdentityConflict,
		},
		{
			name: "split identity across two entries",
			mutate: func(p *SparseMembershipProof) {
				p.Members[3].KeyFingerprint = strings.Repeat("9", 64)
				p.Members = append(p.Members, ClusterTransportMember{
					ID: 50, Address: "127.0.0.1:9005", Role: "spare", KeyFingerprint: strings.Repeat("4", 64),
				})
			},
			wantErr: ErrClusterIdentityConflict,
		},
		{
			name: "leader is not a voter",
			mutate: func(p *SparseMembershipProof) {
				p.Members[0].Role = "spare"
			},
			wantErr: ErrClusterIdentityConflict,
		},
		{
			name: "leader missing from members",
			mutate: func(p *SparseMembershipProof) {
				p.LeaderID = 99
			},
			wantErr: ErrClusterIdentityConflict,
		},
		{
			name: "configuration index exceeds commit index",
			mutate: func(p *SparseMembershipProof) {
				p.ConfigurationIndex = p.Index + 1
			},
			wantErr: ErrClusterIdentityConflict,
		},
		{
			name: "zero term",
			mutate: func(p *SparseMembershipProof) {
				p.Term = 0
			},
			wantErr: ErrClusterIdentityConflict,
		},
		{
			name: "duplicate member address",
			mutate: func(p *SparseMembershipProof) {
				p.Members[2].Address = p.Members[1].Address
			},
			wantErr: ErrClusterIdentityConflict,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proof, selfID, selfAddr, selfKey := validSparseProofFixture()
			tc.mutate(&proof)
			seeds, err := ValidateSparseMembershipProof(proof, selfID, selfAddr, selfKey)
			if !errors.Is(err, tc.wantErr) || seeds != nil {
				t.Fatalf("got seeds=%v err=%v, want %v", seeds, err, tc.wantErr)
			}
		})
	}
}

func TestMergeUniqueSeedsDeduplicatesAndExcludesSelf(t *testing.T) {
	got := mergeUniqueSeeds("127.0.0.1:9004",
		[]string{"127.0.0.1:9001", "127.0.0.1:9004", "127.0.0.1:9002"},
		[]string{"", "127.0.0.1:9002", "127.0.0.1:9003", "127.0.0.1:9004"},
	)
	want := []string{"127.0.0.1:9001", "127.0.0.1:9002", "127.0.0.1:9003"}
	if !slices.Equal(got, want) {
		t.Fatalf("mergeUniqueSeeds = %v, want %v", got, want)
	}
}

func TestSparseJoinedCandidateRefreshesTransportPolicyWhileAwaitingProof(t *testing.T) {
	now := time.Now().UTC()
	clusterID := strings.Repeat("a", 32)
	caPEM, caKeyPEM, err := identity.NewAuthority(clusterID, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := identity.CertificateFingerprint(caPEM)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := identity.LoadAuthority(caPEM, caKeyPEM, clusterID, pin, now)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, err := identity.NewMemberKey()
	if err != nil {
		t.Fatal(err)
	}
	csr, err := identity.NewMemberCSR(keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := identity.CSRKeyFingerprint(csr)
	if err != nil {
		t.Fatal(err)
	}
	addr := "127.0.0.1:19904"
	certPEM, err := authority.IssueMember(csr, fp, addr, now, time.Hour)
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := os.Chmod(root, 0o700); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(root, "gpuworks.db")
	joinDir := dbPath + ".join"
	raftDir := dbPath + ".dqlite"
	if err := os.MkdirAll(joinDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(raftDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(joinDir, "member.key"), keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	cfgRaw, err := json.Marshal(map[string]any{
		"cluster_id":        clusterID,
		"ca_fingerprint":    pin,
		"protocol":          ClusterProtocolVersion,
		"enrollment_url":    "https://127.0.0.1:19901/api/v1/cluster/enrollment/certificate",
		"enrollment_origin": "https://127.0.0.1:19904",
		"enrollment_listen": "127.0.0.1:19904",
		"address":           addr,
		"key_fingerprint":   fp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(joinDir, "config.json"), cfgRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath+".maintenance", []byte("cluster-join "+fp+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	peerKey1 := strings.Repeat("1", 64)
	peerKey2 := strings.Repeat("2", 64)
	allowed := []string{fp, peerKey1}
	slices.Sort(allowed)
	initialPolicy := identity.TransportPolicy{
		ClusterID:      clusterID,
		CAFingerprint:  pin,
		Revision:       1,
		SourceRevision: 1,
		AllowedKeys:    allowed,
		RevokedKeys:    []string{},
	}
	if err := identity.PublishTransportPolicy(filepath.Join(joinDir, "transport-policy.json"), 0, initialPolicy); err != nil {
		t.Fatal(err)
	}
	infoRaw, err := yaml.Marshal(client.NodeInfo{ID: 40, Address: addr})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raftDir, "info.yaml"), infoRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	clusterRaw, err := yaml.Marshal([]client.NodeInfo{
		{ID: 10, Address: "127.0.0.1:19901", Role: client.Voter},
		{ID: 40, Address: addr, Role: client.Spare},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(raftDir, "cluster.yaml"), clusterRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	session, err := OpenSparseJoinedRaftCandidate(t.Context(), dbPath, addr, clusterID, pin, caPEM, certPEM, keyPEM)
	if err != nil {
		t.Fatalf("OpenSparseJoinedRaftCandidate: %v", err)
	}
	defer func() {
		if err := session.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()
	if !session.AwaitingMembershipProof() {
		t.Fatal("expected AwaitingMembershipProof() == true")
	}

	snap, err := session.TransportPolicySnapshot()
	if err != nil {
		t.Fatalf("TransportPolicySnapshot: %v", err)
	}
	if snap.SourceRevision != 1 || !slices.Equal(snap.AllowedKeys, allowed) {
		t.Fatalf("initial snapshot = %+v", snap)
	}

	nextAllowed := []string{fp, peerKey1, peerKey2}
	slices.Sort(nextAllowed)
	applied, err := session.ApplyTransportPolicySnapshot(identity.TransportPolicy{
		ClusterID:      clusterID,
		CAFingerprint:  pin,
		SourceRevision: 2,
		AllowedKeys:    nextAllowed,
		RevokedKeys:    []string{},
	})
	if err != nil {
		t.Fatalf("ApplyTransportPolicySnapshot: %v", err)
	}
	if applied.SourceRevision != 2 || applied.Revision != 2 || !slices.Contains(applied.AllowedKeys, peerKey2) {
		t.Fatalf("applied snapshot = %+v", applied)
	}
	if !session.AwaitingMembershipProof() {
		t.Fatal("refreshing transport policy must not mark sparse candidate started")
	}
}
