package store

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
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
	create("unsafe-group", one.ID, 0, group, false)
	stop("preexisting")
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
	create("peer-in-gap", two.ID, 1, nil, false)
	create("different-deployment", two.ID, 1, group, false)
	create("duplicate-compute", one.ID, 0, group, false)
	create("same-dep-ordinary", one.ID, 1, nil, false)
	create("outside", two.ID, 2, nil, true)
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

func TestNVLinkPreviewMigrationPreservesOnlyOutstandingGrants(t *testing.T) {
	t.Run("original grant column", func(t *testing.T) { testNVLinkPreviewUpgrade(t, 0) })
	t.Run("previous snapshot at 259", func(t *testing.T) { testNVLinkPreviewUpgrade(t, 259) })
	t.Run("previous snapshot at 265", func(t *testing.T) { testNVLinkPreviewUpgrade(t, 265) })
	t.Run("previous snapshot at 267", func(t *testing.T) { testNVLinkPreviewUpgrade(t, 267) })
}

func testNVLinkPreviewUpgrade(t *testing.T, snapshotVersion int) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "preview.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"CREATE TABLE image_versions (id INTEGER PRIMARY KEY)",
		"CREATE TABLE deployments (id INTEGER PRIMARY KEY)",
		"CREATE TABLE inference_specs (id INTEGER PRIMARY KEY)",
		"CREATE TABLE instances (id INTEGER PRIMARY KEY, node_id INTEGER, spec TEXT, nvlink_cards TEXT, gpu_cleanup_confirmed BOOLEAN NOT NULL DEFAULT false)",
		"CREATE INDEX idx_instance_nvlink_grant ON instances(node_id) WHERE nvlink_cards <> ''",
		`INSERT INTO instances VALUES (1, 1, '{"launch":{"templated":true},"uuid":"kept"}', '["card-a","card-b"]', 0)`,
		`INSERT INTO instances VALUES (2, 1, '{"launch":{"nvlink_cards":["card-a","card-b"]}}', '', 1)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&SchemaMigration{Version: 258, Name: "instance_nvlink_grants"}).Error; err != nil {
		t.Fatal(err)
	}
	if snapshotVersion != 0 {
		if err := migrateDB(db, []migration{{Version: snapshotVersion, Name: "instance_nvlink_grant_snapshot", Apply: migrateNVLinkGrants}}); err != nil {
			t.Fatal(err)
		}
	}
	upgrade := []migration{migrationByVersion(t, 258), migrationByVersion(t, 259), migrationByVersion(t, 265), migrationByVersion(t, 266), migrationByVersion(t, 291)}
	for range 2 {
		if err := migrateDB(db, upgrade); err != nil {
			t.Fatal(err)
		}
	}
	var marker SchemaMigration
	if err := db.First(&marker, 258).Error; err != nil || marker.Name != "image_kv_offload" || !db.Migrator().HasColumn(&Image{}, "KVMemoryTier") {
		t.Fatalf("image migration was skipped: marker=%+v err=%v", marker, err)
	}
	var limitsMarker SchemaMigration
	if err := db.First(&limitsMarker, 259).Error; err != nil || limitsMarker.Name != "container_resource_limits" {
		t.Fatalf("container limits migration was skipped: marker=%+v err=%v", limitsMarker, err)
	}
	for _, model := range []any{&Deployment{}, &InferenceSpecRow{}} {
		if !db.Migrator().HasColumn(model, "CPULimitMillis") || !db.Migrator().HasColumn(model, "MemoryLimitBytes") {
			t.Fatalf("missing container resource limits for %T", model)
		}
	}
	var grantMarker SchemaMigration
	if err := db.First(&grantMarker, 291).Error; err != nil || grantMarker.Name != "instance_nvlink_grant_snapshot" {
		t.Fatalf("NVLink migration was skipped: marker=%+v err=%v", grantMarker, err)
	}
	var rows []Instance
	if err := db.Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].TenantID != DefaultTenantID || rows[1].TenantID != DefaultTenantID || !rows[0].NVLinkGrantActive || rows[1].NVLinkGrantActive || !rows[1].GPUCleanupConfirmed {
		t.Fatalf("unexpected grant state after migration: %+v", rows)
	}
	spec, err := rows[0].DesiredState()
	if err != nil || spec.UUID != "kept" || !slices.Equal(spec.NVLinkCards, []string{"card-a", "card-b"}) {
		t.Fatalf("lost launch or GPU identities: %+v, %v", spec, err)
	}
}
