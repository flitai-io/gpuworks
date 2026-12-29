//go:build linux && dqlite

package app_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/testenv"
)

func memberDatabaseTLS(t *testing.T, m *servedMember) *tls.Config {
	t.Helper()
	dir := filepath.Join(m.cfg.DataDir, "cluster-enrollment")
	caPEM, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
	if err != nil {
		t.Fatalf("%s read ca.pem: %v", m.name, err)
	}
	certPEM, err := os.ReadFile(filepath.Join(dir, "server.pem"))
	if err != nil {
		t.Fatalf("%s read server.pem: %v", m.name, err)
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, "server.key"))
	if err != nil {
		t.Fatalf("%s read server.key: %v", m.name, err)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("%s keypair: %v", m.name, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatalf("%s invalid ca.crt", m.name)
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		RootCAs:      pool,
		Certificates: []tls.Certificate{pair},
		NextProtos:   []string{identity.SQLConnectionProtocol},
	}
}

func dialMemberProgress(cfg *tls.Config) func(context.Context, string) (net.Conn, error) {
	return func(ctx context.Context, addr string) (net.Conn, error) {
		raw, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		if err != nil {
			return nil, err
		}
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		c := cfg.Clone()
		c.ServerName = host
		conn := tls.Client(raw, c)
		if err := conn.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, err
		}
		return conn, nil
	}
}

func readMemberProgress(ctx context.Context, dial func(context.Context, string) (net.Conn, error), m *servedMember, id uint64) (cluster.RaftProgress, error) {
	return cluster.ReadRaftProgress(ctx, m.database, id, dial)
}

func memberIDs(t *testing.T, via *servedMember, members ...*servedMember) map[*servedMember]uint64 {
	t.Helper()
	list := via.clusterMembers(t)
	byAddr := make(map[string]uint64, len(list.Members))
	for _, entry := range list.Members {
		id, err := strconv.ParseUint(entry.ID, 10, 64)
		if err != nil {
			t.Fatalf("parse member id %q for %s: %v", entry.ID, entry.Address, err)
		}
		byAddr[entry.Address] = id
	}
	out := make(map[*servedMember]uint64, len(members))
	for _, m := range members {
		id := byAddr[m.database]
		if id == 0 {
			t.Fatalf("member %s (%s) missing from cluster list: %+v", m.name, m.database, list.Members)
		}
		out[m] = id
	}
	return out
}

func readyzCodeAndRefusal(m *servedMember) (int, string) {
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Get(m.base() + "/api/v1/readyz")
	if err != nil {
		return 0, ""
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header.Get(proto.RefusalHeader)
}

func commitSettingsWrites(t *testing.T, via *servedMember, n int) {
	t.Helper()
	for i := range n {
		val := strconv.Itoa(30 + (i % 2))
		code, body := via.call(t, http.MethodPut, "/api/v1/settings/gateway_timeout_seconds", map[string]string{"value": val})
		if code != http.StatusOK {
			t.Fatalf("write %d via %s failed: %d %s", i, via.name, code, body)
		}
	}
}

// A restarted voter's readyz never answers 200 before its own applied index
// reaches the last entry the test itself observed committed before the restart
// (ADR 0109 decision 20).
//
//	GPUWORKS_DQLITE_BIN=<gpuworks-dqlite> GPUWORKS_TEST_STRICT=1 CGO_ENABLED=0 \
//	  go test -tags dqlite,nosqlite3 -count=1 -v -run '^TestRestartedMemberReadyzWaitsUntilAppliedReachesCommittedEntry$' ./internal/server/app
func TestRestartedMemberReadyzWaitsUntilAppliedReachesCommittedEntry(t *testing.T) {
	requireServedDatabaseHelper(t)
	t.Setenv("GPUWORKS_MASTER_SECRET", "")
	start, end := testenv.ReserveEnginePorts(t)
	ports := proto.PortRange{Start: start, End: end}
	first, second, third := newServedMember(t, "first", ports), newServedMember(t, "second", ports), newServedMember(t, "third", ports)
	first.seed(t)
	formServedCluster(t, first, second, third)

	ids := memberIDs(t, first, first, second, third)
	dial := dialMemberProgress(memberDatabaseTLS(t, first))

	// Find a leader and a follower.
	var leader, follower *servedMember
	for _, m := range []*servedMember{first, second, third} {
		p, err := readMemberProgress(t.Context(), dial, m, ids[m])
		if err != nil {
			t.Fatalf("read progress of %s: %v", m.name, err)
		}
		if p.State == cluster.RaftStateLeader {
			leader = m
		} else if follower == nil {
			follower = m
		}
	}
	if leader == nil || follower == nil {
		t.Fatalf("could not identify leader (%v) and follower (%v)", leader, follower)
	}

	// Stop the follower and commit writes on the leader so the follower has
	// a real backlog to catch up on restart.
	follower.stop(t)
	commitSettingsWrites(t, leader, 120)

	leaderBeforeRestart, err := readMemberProgress(t.Context(), dial, leader, ids[leader])
	if err != nil {
		t.Fatalf("read leader progress before restart: %v", err)
	}
	committedBeforeRestart := leaderBeforeRestart.Commit
	if committedBeforeRestart == 0 {
		t.Fatalf("unexpected zero commit index on leader: %+v", leaderBeforeRestart)
	}
	t.Logf("leader %s before restart: %+v", leader.name, leaderBeforeRestart)

	// Start the follower again and poll readyz closely until it answers 200.
	// The moment readyz first answers 200, the follower's own applied index
	// must already be >= committedBeforeRestart.
	follower.run(t)
	deadline := time.Now().Add(time.Minute)
	sawRefusal := map[string]int{}
	for {
		status, refusal := readyzCodeAndRefusal(follower)
		if status == http.StatusOK {
			got, pErr := readMemberProgress(t.Context(), dial, follower, ids[follower])
			if pErr != nil {
				t.Fatalf("follower %s answered readyz 200, but its own progress could not be read: %v", follower.name, pErr)
			}
			t.Logf("follower %s first readyz 200: progress=%+v committed_before_restart=%d refusals_seen=%v",
				follower.name, got, committedBeforeRestart, sawRefusal)
			if got.Applied < committedBeforeRestart {
				t.Fatalf("follower %s answered readyz 200 at applied=%d before reaching test-observed committed=%d",
					follower.name, got.Applied, committedBeforeRestart)
			}
			break
		}
		if refusal != "" {
			sawRefusal[refusal]++
		}
		if time.Now().After(deadline) {
			t.Fatalf("follower %s never became ready (refusals=%v)", follower.name, sawRefusal)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// Cold start of all three members with a backlog near 1000 entries: every
// member may answer 503 database_catching_up until its replay finishes, there
// is no deadlock, and all three become ready within the fixed limit
// (ADR 0109 decision 20).
//
//	GPUWORKS_DQLITE_BIN=<gpuworks-dqlite> GPUWORKS_TEST_STRICT=1 CGO_ENABLED=0 \
//	  go test -tags dqlite,nosqlite3 -count=1 -v -run '^TestColdStartOfAllThreeMembersWithLargeBacklog$' ./internal/server/app
func TestColdStartOfAllThreeMembersWithLargeBacklog(t *testing.T) {
	requireServedDatabaseHelper(t)
	t.Setenv("GPUWORKS_MASTER_SECRET", "")
	start, end := testenv.ReserveEnginePorts(t)
	ports := proto.PortRange{Start: start, End: end}
	first, second, third := newServedMember(t, "first", ports), newServedMember(t, "second", ports), newServedMember(t, "third", ports)
	first.seed(t)
	formServedCluster(t, first, second, third)

	ids := memberIDs(t, first, first, second, third)
	dial := dialMemberProgress(memberDatabaseTLS(t, first))

	// Find the current leader and advance the Raft log close to the 1024-entry
	// snapshot threshold (aiming for ~900 entries since the last snapshot,
	// without crossing 1024 so every member has a large uncompacted backlog).
	var leader *servedMember
	var leaderProg cluster.RaftProgress
	for _, m := range []*servedMember{first, second, third} {
		p, err := readMemberProgress(t.Context(), dial, m, ids[m])
		if err != nil {
			t.Fatalf("read progress of %s: %v", m.name, err)
		}
		if p.State == cluster.RaftStateLeader {
			leader = m
			leaderProg = p
			break
		}
	}
	if leader == nil {
		t.Fatal("no leader found before backlog writes")
	}
	// Each settings PUT adds ~2 Raft entries (tx + barrier/audit/etc); step in
	// small batches until commit%1024 sits in [820, 960] so replay is near 1000
	// entries without triggering a snapshot right before shutdown.
	const targetModLow = 820
	for batch := 0; batch < 120; batch++ {
		mod := leaderProg.Commit % 1024
		if mod >= targetModLow && mod <= 980 {
			break
		}
		writes := 20
		if mod > 980 {
			writes = 40
		} else if rem := int(targetModLow - mod); rem < 40 {
			writes = max(rem/2, 5)
		}
		commitSettingsWrites(t, leader, writes)
		p, err := readMemberProgress(t.Context(), dial, leader, ids[leader])
		if err != nil {
			t.Fatalf("read leader progress after batch %d: %v", batch, err)
		}
		leaderProg = p
	}
	t.Logf("cold-start backlog prepared: leader=%s commit=%d stored=%d applied=%d (mod1024=%d)",
		leader.name, leaderProg.Commit, leaderProg.Stored, leaderProg.Applied, leaderProg.Commit%1024)

	// Wait briefly for all followers to receive the backlog on disk before stopping.
	servedEventually(t, "all members store the backlog", 20*time.Second, func() bool {
		for _, m := range []*servedMember{first, second, third} {
			p, err := readMemberProgress(t.Context(), dial, m, ids[m])
			if err != nil || p.Stored < leaderProg.Commit {
				return false
			}
		}
		return true
	})

	// Stop all three members, then cold-start all three together.
	for _, m := range []*servedMember{first, second, third} {
		m.stop(t)
	}

	const coldStartLimit = 30 * time.Second
	started := time.Now()
	for _, m := range []*servedMember{first, second, third} {
		m.run(t)
	}
	readyAt := make(map[string]time.Duration, 3)
	for len(readyAt) < 3 {
		for _, m := range []*servedMember{first, second, third} {
			if _, ok := readyAt[m.name]; ok {
				continue
			}
			if status, _ := readyzCodeAndRefusal(m); status == http.StatusOK {
				readyAt[m.name] = time.Since(started).Round(time.Millisecond)
			}
		}
		if len(readyAt) == 3 {
			break
		}
		if time.Since(started) > coldStartLimit {
			statuses := make([]string, 0, 3)
			for _, m := range []*servedMember{first, second, third} {
				code, ref := readyzCodeAndRefusal(m)
				statuses = append(statuses, fmt.Sprintf("%s=%d(%s)", m.name, code, ref))
			}
			t.Fatalf("cold start of all three members exceeded %s (ready=%v, current=%v)", coldStartLimit, readyAt, statuses)
		}
		time.Sleep(100 * time.Millisecond)
	}
	total := time.Since(started).Round(time.Millisecond)
	t.Logf("COLD_START_ALL_READY total=%s per_member=%v backlog_commit=%d", total, readyAt, leaderProg.Commit)
	for _, m := range []*servedMember{first, second, third} {
		p, err := readMemberProgress(t.Context(), dial, m, ids[m])
		if err != nil {
			t.Fatalf("read progress of %s after cold start: %v", m.name, err)
		}
		if p.Applied < leaderProg.Commit {
			t.Fatalf("member %s ready after cold start at applied=%d < commit=%d", m.name, p.Applied, leaderProg.Commit)
		}
	}
}

// With one member already lost, restarting one of the two remaining voters
// still catches up and becomes ready once the two form a majority again
// (ADR 0109 decision 20).
//
//	GPUWORKS_DQLITE_BIN=<gpuworks-dqlite> GPUWORKS_TEST_STRICT=1 CGO_ENABLED=0 \
//	  go test -tags dqlite,nosqlite3 -count=1 -v -run '^TestRestartedMemberBecomesReadyWithOneMemberLost$' ./internal/server/app
func TestRestartedMemberBecomesReadyWithOneMemberLost(t *testing.T) {
	requireServedDatabaseHelper(t)
	t.Setenv("GPUWORKS_MASTER_SECRET", "")
	start, end := testenv.ReserveEnginePorts(t)
	ports := proto.PortRange{Start: start, End: end}
	first, second, third := newServedMember(t, "first", ports), newServedMember(t, "second", ports), newServedMember(t, "third", ports)
	first.seed(t)
	formServedCluster(t, first, second, third)

	// Take third down for the remainder of the test (one member lost).
	third.stop(t)
	for _, m := range []*servedMember{first, second} {
		m.awaitReady(t)
	}
	commitSettingsWrites(t, first, 40)

	// Restart second while third stays stopped; both survivors must become ready.
	second.stop(t)
	second.start(t)
	first.awaitReady(t)
}
