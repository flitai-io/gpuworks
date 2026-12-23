package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestNVLinkGroupReservationLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "grants.db")
	s, err := Open(path, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			_ = s.Close()
		}
	})
	node, err := s.RegisterNode("nvlink", HashToken("t"), "host")
	if err != nil {
		t.Fatal(err)
	}
	ok := true
	cards := []proto.GPUInfo{card(0, "0000:01:00.0"), card(1, "0000:02:00.0"), card(2, "0000:03:00.0")}
	if err := s.UpdateNodeStatus(node.UUID, proto.NodeStatus{GPUProbeOK: &ok, GPUs: cards}); err != nil {
		t.Fatal(err)
	}
	one, err := s.CreateDeployment(&Deployment{ModelID: 1, NodeID: node.ID, State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	two, err := s.CreateDeployment(&Deployment{TenantID: 2, ModelID: 1, NodeID: node.ID, State: "active"})
	if err != nil {
		t.Fatal(err)
	}
	ids := reportedCardIdents(cards)
	group := []string{ids[0], ids[1]}
	instance := func(name string, dep uint, idx int, grant []string) *Instance {
		spec := proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{NVLinkCards: grant}}
		return &Instance{UUID: name, NodeID: node.ID, DeploymentID: dep, GPUIndexes: fmt.Sprintf("[%d]", idx),
			NVLinkGrantActive: len(grant) != 0, DesiredStateJSON: jsonOf(t, spec)}
	}
	create := func(name string, dep uint, idx int, grant []string, want bool) {
		t.Helper()
		_, err := s.CreateInstance(instance(name, dep, idx, grant))
		if (err == nil) != want {
			t.Fatalf("create %s: %v, want success %t", name, err, want)
		}
	}
	stop := func(name string) {
		t.Helper()
		if err := s.UpdateInstanceStatusFromNode(node.ID, proto.InstanceStatus{UUID: name, State: proto.InstStopped}); err != nil {
			t.Fatal(err)
		}
	}
	// A rolled-back generation must not leave even its first rank reserved.
	err = s.CreateInstances(t.Context(), []*Instance{instance("r", one.ID, 0, group), instance("r", one.ID, 1, group)}, nil)
	if err == nil {
		t.Fatal("duplicate generation committed")
	}
	start := make(chan struct{})
	type outcome struct {
		group bool
		err   error
	}
	done := make(chan outcome, 2)
	for _, isGroup := range []bool{true, false} {
		go func() {
			<-start
			i := instance("racer-ordinary", two.ID, 1, nil)
			if isGroup {
				i = instance("racer-group", one.ID, 0, group)
			}
			_, err := s.CreateInstance(i)
			done <- outcome{isGroup, err}
		}()
	}
	close(start)
	a, b := <-done, <-done
	if (a.err == nil) == (b.err == nil) {
		t.Fatalf("competing writers: %+v %+v", a, b)
	}
	if a.err != nil {
		a = b
	}
	if a.group {
		stop("racer-group")
	} else {
		stop("racer-ordinary")
	}
	create("preexisting", two.ID, 1, nil, true)
	if err := s.SetInstanceFailed("preexisting", proto.RuntimeFailure{Code: proto.ErrorContainerExited}, "failed before first container report"); err != nil {
		t.Fatal(err)
	}
	// A failed ordinary row without a sleep claim is free in both the ledger and admission.
	create("p", one.ID, 0, group, true)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	held, err := s.AwakeGPUHolders()
	if err != nil || !held[node.ID][0] || !held[node.ID][1] || held[node.ID][2] {
		t.Fatalf("pool ranking after restart: %v err=%v", held, err)
	}
	stale := instance("stale-index", two.ID, 1, nil)
	stale.GPUIdents = jsonOf(t, []string{ids[2]})
	if _, err := s.CreateInstance(stale); err == nil {
		t.Fatal("accepted an index rebound onto the active group")
	}
	_, conflict := s.CreateInstance(instance("peer-in-gap", two.ID, 1, nil))
	var busy *messages.ProductError
	if !errors.As(conflict, &busy) || busy.Code() != messages.ErrorPDNVLinkOtherTenant || busy.Params()["deployment"] != nil || busy.Params()["count"] != 1 {
		t.Fatalf("cross-tenant conflict disclosed its owner or lost its count: %v", conflict)
	}
	create("different-deployment", two.ID, 1, group, false)
	create("duplicate-compute", one.ID, 0, group, false)
	_, conflict = s.CreateInstance(instance("same-dep-ordinary", one.ID, 1, nil))
	if !errors.As(conflict, &busy) || busy.Code() != messages.ErrorPDNVLinkBusy || busy.Params()["deployment"] != one.ID {
		t.Fatalf("same-tenant conflict lost its deployment: %v", conflict)
	}
	create("outside", two.ID, 2, nil, true)
	for _, tc := range []struct {
		name string
		card string
		code string
	}{
		{"p", ids[2], messages.ErrorPDNVLinkRebindRefused},
		{"outside", ids[1], messages.ErrorPDNVLinkOtherTenant},
	} {
		err := s.UpdateInstanceStatusFromNode(node.ID, proto.InstanceStatus{UUID: tc.name, State: proto.InstRunning, GPUIdents: []string{tc.card}})
		var refusal *messages.ProductError
		if !errors.As(err, &refusal) || refusal.Code() != tc.code {
			t.Fatalf("rebind %s: got %v, want %s", tc.name, err, tc.code)
		}
	}
	create("d", one.ID, 1, group, true)
	if err := s.SetInstanceFailed("p", proto.RuntimeFailure{Code: proto.ErrorContainerExited}, "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteInstance("p"); err == nil {
		t.Fatal("released without teardown")
	}
	if err := s.UpdateInstanceStatusFromNode(node.ID+100, proto.InstanceStatus{UUID: "p", State: proto.InstStopped}); err == nil {
		t.Fatal("accepted a different node's teardown")
	}
	ds, err := s.DesiredStateForNode(node.ID)
	if err != nil {
		t.Fatal(err)
	}
	var retryCleanup bool
	for _, w := range ds.Instances {
		if w.UUID == "p" && w.DesiredState == "stopped" {
			retryCleanup = true
		}
	}
	if !retryCleanup {
		t.Fatal("grant cleanup missing from desired-state replay")
	}
	stop("p")
	create("peer-after-p-exit", two.ID, 0, nil, false)
	create("p-replacement", one.ID, 0, group, true)
	reportRunning := func(id string) {
		t.Helper()
		if err := s.UpdateInstanceStatusFromNode(node.ID, proto.InstanceStatus{UUID: "d", State: proto.InstRunning, ContainerID: id, RuntimeObservation: observedContainer(id)}); err != nil {
			t.Fatal(err)
		}
	}
	reportRunning(endedContainer)
	oldWorker, err := s.InstanceByUUID("d")
	if err != nil {
		t.Fatal(err)
	}
	reportRunning(runningContainer)
	if err := s.updateInstanceStatus(oldWorker, terminalReport("d", proto.InstStopped, endedContainer)); !errors.Is(err, errInstanceAttemptMoved) {
		t.Fatalf("stale stop: got %v, want a reread", err)
	}
	live, err := s.InstanceByUUID("d")
	if err != nil || !live.NVLinkGrantActive || live.GPUCleanupConfirmed || live.ContainerID != runningContainer {
		t.Fatalf("stale stop changed the replacement's grant: %+v, err=%v", live, err)
	}
	if err := s.UpdateInstanceStatusFromNode(node.ID, terminalReport("d", proto.InstStopped, runningContainer)); err != nil {
		t.Fatal(err)
	}
	live, err = s.InstanceByUUID("d")
	if err != nil || live.NVLinkGrantActive || !live.GPUCleanupConfirmed || live.State != proto.InstStopped {
		t.Fatalf("current stop did not release the grant: %+v, err=%v", live, err)
	}
	create("peer-after-d-exit", two.ID, 1, nil, false)
	stop("p-replacement")
	create("new-owner", two.ID, 1, nil, true)
}

// Start with the last mainline schema from before NVLink was developed.
func TestNVLinkMigrationFromMainline(t *testing.T) {
	path, db := nvlinkDatabaseThrough266(t)
	for _, stmt := range []string{
		"INSERT INTO deployments (id, tenant_id, owner_account_id, name, served_name) VALUES (7, 1, 0, 'chat', 'chat')",
		"INSERT INTO instances (id, tenant_id, uuid, deployment_id, state, gp_uindexes) VALUES (11, 1, 'old-failure', 7, 'failed', '[0]')",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("seed mainline database: %v", err)
		}
	}
	m := migrationByVersion(t, 335)
	for range 2 {
		if err := migrateDB(db, []migration{m}); err != nil {
			t.Fatal(err)
		}
		assertNVLinkMigration(t, db, m, true)
	}
	closeGorm(t, db)
	s, err := Open(path, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	node, err := s.RegisterNode("legacy-nvlink", HashToken("token"), "host")
	if err != nil {
		t.Fatal(err)
	}
	ok := true
	cards := []proto.GPUInfo{card(0, "0000:01:00.0"), card(1, "0000:02:00.0")}
	if err := s.UpdateNodeStatus(node.UUID, proto.NodeStatus{GPUProbeOK: &ok, GPUs: cards}); err != nil {
		t.Fatal(err)
	}
	if err := acrossTenants(s.DB()).db.Model(&Instance{}).Where("id = ?", 11).Update("node_id", node.ID).Error; err != nil {
		t.Fatal(err)
	}
	ids := reportedCardIdents(cards)
	spec := proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{NVLinkCards: []string{ids[0], ids[1]}}}
	if _, err := s.CreateInstance(&Instance{UUID: "after-upgrade", NodeID: node.ID, DeploymentID: 7, GPUIndexes: "[0]", NVLinkGrantActive: true, DesiredStateJSON: jsonOf(t, spec)}); err != nil {
		t.Fatalf("legacy ordinary failed instance held the group: %v", err)
	}
}

func TestNVLinkMigrationRollsBackSchemaAndMarker(t *testing.T) {
	_, db := nvlinkDatabaseThrough266(t)
	t.Cleanup(func() { closeGorm(t, db) })
	m := migrationByVersion(t, 335)
	injected := errors.New("injected migration failure")
	failing := m
	failing.Apply = func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}
	if err := migrateDB(db, []migration{failing}); !errors.Is(err, injected) {
		t.Fatalf("migration error = %v, want %v", err, injected)
	}
	assertNVLinkMigration(t, db, m, false)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	assertNVLinkMigration(t, db, m, true)
}

// Migration 265 rebuilds instances from today's entity. Remove the two
// additive columns to match a real 266 database built before NVLink existed.
func nvlinkDatabaseThrough266(t *testing.T) (string, *gorm.DB) {
	t.Helper()
	path, db := databaseThrough(t, 266)
	for _, column := range []string{"nvlink_grant_active", "gpu_cleanup_confirmed"} {
		if db.Migrator().HasColumn(&Instance{}, column) {
			if err := dropColumn(db, "instances", column); err != nil {
				t.Fatal(err)
			}
		}
	}
	return path, db
}

func assertNVLinkMigration(t *testing.T, db *gorm.DB, m migration, applied bool) {
	t.Helper()
	for _, column := range []string{"NVLinkGrantActive", "GPUCleanupConfirmed"} {
		if got := db.Migrator().HasColumn(&Instance{}, column); got != applied {
			t.Fatalf("column %s exists = %t, want %t", column, got, applied)
		}
	}
	if got := db.Migrator().HasIndex(&Instance{}, "idx_instance_nvlink_active"); got != applied {
		t.Fatalf("index exists = %t, want %t", got, applied)
	}
	var marker SchemaMigration
	err := db.First(&marker, m.Version).Error
	if (applied && (err != nil || marker.Name != m.Name)) || (!applied && !errors.Is(err, gorm.ErrRecordNotFound)) {
		t.Fatalf("marker = %+v, err = %v, want applied = %t", marker, err, applied)
	}
}

func TestNVLinkOnlyRetiringTheNodeCanDiscardAnUnconfirmedGrant(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "retired.db"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	node, err := s.RegisterNode("retired", HashToken("t"), "host")
	if err != nil {
		t.Fatal(err)
	}
	cards := []proto.GPUInfo{card(0, "0000:01:00.0"), card(1, "0000:02:00.0")}
	ok := true
	if err := s.UpdateNodeStatus(node.UUID, proto.NodeStatus{GPUProbeOK: &ok, GPUs: cards}); err != nil {
		t.Fatal(err)
	}
	dep, err := s.CreateDeployment(&Deployment{ModelID: 1, NodeID: node.ID, State: DeployStopped})
	if err != nil {
		t.Fatal(err)
	}
	ids := reportedCardIdents(cards)
	spec := proto.InstanceDesiredState{ResolvedLaunch: proto.ResolvedLaunch{NVLinkCards: []string{ids[0], ids[1]}}}
	_, err = s.CreateInstance(&Instance{UUID: "no-ack", NodeID: node.ID, DeploymentID: dep.ID, GPUIndexes: "[0]", NVLinkGrantActive: true, State: proto.InstRemoving, DesiredStateJSON: jsonOf(t, spec)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNodeState(node.UUID, NodeStateOffline); err != nil {
		t.Fatal(err)
	}
	if err := s.SetInstanceState("no-ack", proto.InstRemoving, "node offline"); err != nil {
		t.Fatal(err)
	}
	var busy *messages.ProductError
	if err := s.DeleteDeployment(dep.ID); !errors.As(err, &busy) || busy.Code() != messages.ErrorPDNVLinkBusy {
		t.Fatalf("deleted before acknowledgement: %v", err)
	}
	if err := s.DeleteNode(node.UUID); err == nil {
		t.Fatal("deleted a referenced node without confirmation")
	}
	if i, err := s.InstanceByUUID("no-ack"); err != nil || !i.NVLinkGrantActive {
		t.Fatalf("refused deletion lost the grant: %v", err)
	}
	if _, err := s.DeleteNodeAndDeployments(node.UUID, true, PlatformProcess); err != nil {
		t.Fatal(err)
	}
	if _, err := s.InstanceByUUID("no-ack"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("retired worker still present: %v", err)
	}
}
