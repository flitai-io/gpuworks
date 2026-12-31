package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

const (
	scaleWSNodes     = 1000
	scaleWSCards     = 8
	scaleWSRunning   = 2900
	scaleWSWaiting   = 100
	scaleWSInstances = 3000
)

// seedComputeContainerFleet is 1000 nodes of 8 cards, 2900 running compute
// containers on cards 0 to 2, 100 waiting ones for whole nodes, and 3000
// instances on cards 3 to 5.
func seedComputeContainerFleet(t *testing.T) (ccFixture, []ccrow.Candidate) {
	t.Helper()
	f := newWSFixture(t, scaleWSCards)
	db := f.s.DB().Session(&gorm.Session{Logger: logger.Discard})
	batch := func(rows any) {
		t.Helper()
		if err := db.CreateInBatches(rows, 200).Error; err != nil {
			t.Fatal(err)
		}
	}
	first := *f.nodes[0]
	cards := first.GPUs
	nodes := make([]Node, scaleWSNodes-1)
	for i := range nodes {
		n := first
		n.ID, n.GPUs, n.Token = 0, nil, ""
		n.UUID = fmt.Sprintf("scale-node-%d", i)
		n.TokenHash = HashToken(n.UUID)
		nodes[i] = n
	}
	batch(&nodes)
	all := []uint{first.ID}
	var gpus []GPU
	for _, n := range nodes {
		all = append(all, n.ID)
		for _, g := range cards {
			g.ID, g.NodeID, g.UUID = 0, n.ID, fmt.Sprintf("GPU-%d-%d", n.ID, g.Index)
			gpus = append(gpus, g)
		}
	}
	batch(&gpus)

	now := time.Now().UTC()
	var computeContainers []ComputeContainer
	var claims []CardClaim
	var bound []ComputeContainerBoundCard
	for i := range scaleWSRunning + scaleWSWaiting {
		id := fmt.Sprintf("cc-%012d", i)
		w := ComputeContainer{ID: id, TenantID: DefaultTenantID, UserID: f.alice, Name: id, Desired: proto.ComputeContainerDesiredRunning,
			State: proto.ComputeContainerRunning, Generation: 1, Binding: 1, StartSeq: 1, Created: true, Image: "x", CreatedAt: now, UpdatedAt: now}
		if i < scaleWSRunning {
			node, index := all[i%scaleWSNodes], i/scaleWSNodes
			w.NodeID, w.WantVendor, w.WantModel, w.WantCount, w.StartedAt = node, "nvidia", "H100", 1, &now
			ident := fmt.Sprintf("GPU-%d-%d", node, index)
			claims = append(claims, CardClaim{ComputeContainerID: id, GPUIndex: index, Held: true, NodeID: node, Ident: ident})
			bound = append(bound, ComputeContainerBoundCard{ComputeContainerID: id, GPUIndex: index, Ident: ident})
		} else {
			since := now.Add(time.Duration(i) * time.Millisecond)
			w.State, w.Created, w.WaitSince = proto.ComputeContainerWaiting, false, &since
			w.WantVendor, w.WantModel, w.WantCount, w.WaitNodeID = "nvidia", "H100", 8, all[i-scaleWSRunning]
		}
		computeContainers = append(computeContainers, w)
	}
	batch(&computeContainers)
	batch(&claims)
	batch(&bound)
	instances := make([]Instance, scaleWSInstances)
	for i := range instances {
		instances[i] = Instance{TenantID: DefaultTenantID, UUID: fmt.Sprintf("scale-i-%d", i), DeploymentID: 1,
			NodeID: all[i%scaleWSNodes], State: proto.InstRunning, GPUIndexes: fmt.Sprintf("[%d]", 3+i/scaleWSNodes)}
	}
	batch(&instances)
	candidates := make([]ccrow.Candidate, len(all))
	for i, id := range all {
		candidates[i] = ccrow.Candidate{NodeID: id, MemoryBytes: 1 << 30, NodeMemoryBytes: 1 << 40}
	}
	return f, candidates
}

// The paths that run per claim, node, container or sweep at the largest site
// read no table whole. The times are logged, not judged.
//
// A fleet-scale case: the nightly l2-fleet-redeploy-churn job runs it.
//
//	make test-fleet-scale-in-process
func TestComputeContainerStoreAtScale(t *testing.T) {
	if os.Getenv("GPUWORKS_TEST_PERF") != "1" {
		t.Skip("fleet-scale case; make test-fleet-scale-in-process runs it")
	}
	f, candidates := seedComputeContainerFleet(t)
	ten := f.tenant(DefaultTenantID)
	node := candidates[500].NodeID
	running, err := f.s.GetComputeContainerAcrossTenants("cc-000000000500")
	if err != nil {
		t.Fatal(err)
	}
	claim := func(name string, count int, on []ccrow.Candidate, wantErr bool) func() error {
		return func() error {
			_, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: name, Image: "x"}, nil,
				ccrow.Claim{Want: ccrow.Want{Vendor: "nvidia", Model: "H100", Count: count}, Candidates: on})
			var busy *ccrow.BusyError
			if wantErr && errors.As(err, &busy) {
				return nil
			}
			return err
		}
	}
	// The server serves the fleet from a snapshot; reading it anew is the
	// controller's cost, not placement's.
	f.s.EnableFleetNodeSnapshot(nil)
	if _, err := f.s.FleetNodes(); err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	if _, err := f.s.ComputeContainerNodes(context.Background()); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	t.Logf("fleet read: %d allocations, %d MiB", after.Mallocs-before.Mallocs, (after.TotalAlloc-before.TotalAlloc)>>20)
	// The first 100 nodes are kept by the waiting ones.
	open := candidates[scaleWSWaiting:]
	changed := reportOf(running, proto.ComputeContainerRunning)
	changed.Code = proto.ErrorComputeContainerStart
	// pass asks about the 100 waiting, all of whole nodes but the last, which
	// wants count cards, and expects claimable of them.
	pass := func(count, claimable int) error {
		claims := map[string]ccrow.Claim{}
		for i := range scaleWSWaiting {
			claims[fmt.Sprintf("cc-%012d", scaleWSRunning+i)] = ccrow.Claim{Want: ccrow.Want{Vendor: "nvidia", Model: "H100", Count: 8}, Candidates: candidates}
		}
		last := fmt.Sprintf("cc-%012d", scaleWSRunning+scaleWSWaiting-1)
		claims[last] = ccrow.Claim{Want: ccrow.Want{Vendor: "nvidia", Model: "H100", Count: count}, Candidates: candidates}
		got, err := f.s.ClaimableComputeContainersAcrossTenants(claims)
		if err == nil && len(got) != claimable {
			err = fmt.Errorf("claimable = %v", got)
		}
		return err
	}
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"fleet for placement", func() error { _, err := f.s.ComputeContainerNodes(context.Background()); return err }},
		{"claim taken by the first candidate", claim("one", 1, open, false)},
		{"claim no node of 1000 satisfies", claim("none", 8, candidates, true)},
		{"waiting claim nothing satisfies", func() error {
			_, err := ten.ClaimWaitingComputeContainer(fmt.Sprintf("cc-%012d", scaleWSRunning+1),
				ccrow.Claim{Want: ccrow.Want{Vendor: "nvidia", Model: "H100", Count: 8}, Candidates: candidates})
			var busy *ccrow.BusyError
			if !errors.As(err, &busy) {
				return fmt.Errorf("claim = %v", err)
			}
			return nil
		}},
		{"a pass over 100 waiting", func() error { return pass(8, 0) }},
		{"a pass with one waiter for one card", func() error { return pass(1, 1) }},
		{"a start that joins the queue", func() error {
			until := time.Now().Add(time.Hour)
			_, err := ten.CreateComputeContainer(ccrow.ComputeContainer{UserID: f.bob, Name: "queued", Image: "x"}, nil,
				ccrow.Claim{Want: ccrow.Want{Vendor: "nvidia", Model: "H100", Count: 8}, Candidates: candidates, Wait: &until})
			return err
		}},
		{"report without a change", func() error {
			return f.s.ApplyComputeContainerReportAcrossTenants(reportOf(running, proto.ComputeContainerRunning))
		}},
		{"report with a change", func() error { return f.s.ApplyComputeContainerReportAcrossTenants(changed) }},
		{"node set", func() error { _, err := f.s.NodeComputeContainersAcrossTenants(node); return err }},
		{"card claims by node", func() error { _, err := f.s.CardClaimsByNode(); return err }},
		{"running list", func() error { _, err := f.s.RunningComputeContainersAcrossTenants(); return err }},
		{"waiting list", func() error { _, err := f.s.WaitingComputeContainersAcrossTenants(); return err }},
		{"page of 50", func() error { _, _, err := f.s.ListComputeContainersAcrossTenants(ccrow.Filter{Limit: 50}); return err }},
		{"idle sweep writing all", func() error {
			since := map[string]*time.Time{}
			now := time.Now()
			for i := range scaleWSRunning {
				since[fmt.Sprintf("cc-%012d", i)] = &now
			}
			return f.s.SetComputeContainersIdleAcrossTenants(since)
		}},
	} {
		var queries []string
		trace := &queryRecorder{Interface: logger.Discard, queries: &queries}
		db, readDB := f.s.db, f.s.readDB
		f.s.db, f.s.readDB = db.Session(&gorm.Session{Logger: trace}), readDB.Session(&gorm.Session{Logger: trace})
		start := time.Now()
		err := step.run()
		took := time.Since(start)
		f.s.db, f.s.readDB = db, readDB
		if err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		t.Logf("%-36s %10v %5d statements", step.name, took.Round(10*time.Microsecond), len(queries))
		assertNoTableScans(t, db, step.name, queries)
	}
}

// assertNoTableScans fails for a read or write of queries that goes through a
// whole table rather than an index.
func assertNoTableScans(t *testing.T, db *gorm.DB, name string, queries []string) {
	t.Helper()
	seen := map[string]bool{}
	for _, query := range queries {
		verb, _, _ := strings.Cut(query, " ")
		if verb != "SELECT" && verb != "UPDATE" && verb != "DELETE" {
			continue
		}
		var plan []struct{ Detail string }
		if err := db.Session(&gorm.Session{Logger: logger.Discard}).Raw("EXPLAIN QUERY PLAN " + query).Scan(&plan).Error; err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		for _, step := range plan {
			table, scan := strings.CutPrefix(step.Detail, "SCAN ")
			if scan && !strings.Contains(step.Detail, "INDEX") && !seen[table] {
				seen[table] = true
				t.Errorf("%s reads %s whole: %.200s", name, table, query)
			}
		}
	}
}
