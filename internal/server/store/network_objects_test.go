package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestNetworkCRUDAndAttachments(t *testing.T) {
	s := newTestStore(t)
	node, err := s.RegisterNode("uuid-net", HashToken("tok"), "h20-01")
	if err != nil {
		t.Fatal(err)
	}
	ib, err := s.CreateNetwork(&Network{Name: "ib-a", Type: "rdma", Roles: EncodeStringList([]string{"compute"}), CIDR: "10.20.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNetwork(&Network{Name: "IB-A", Type: "ethernet"}); !errors.Is(err, ErrNetworkNameTaken) {
		t.Fatalf("duplicate name (case-insensitive) err = %v", err)
	}
	other, err := s.CreateNetwork(&Network{Name: "storage", Type: "ethernet", Roles: "[]"})
	if err != nil {
		t.Fatal(err)
	}
	other.Name = "ib-a"
	if _, err := s.UpdateNetwork(other); !errors.Is(err, ErrNetworkNameTaken) {
		t.Fatalf("rename onto existing err = %v", err)
	}
	ib.Description, ib.CIDR = "fabric A", "10.20.0.0/16"
	updated, err := s.UpdateNetwork(ib)
	if err != nil || updated.Description != "fabric A" || updated.CIDR != "10.20.0.0/16" || updated.Name != "ib-a" {
		t.Fatalf("update = %#v, %v", updated, err)
	}
	if _, err := s.UpdateNetwork(&Network{ID: 999, Name: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update missing err = %v", err)
	}

	byLabel, err := s.CreateNetworkAttachment(&NetworkAttachment{NetworkID: ib.ID, LabelKey: "pool", LabelValue: "h20-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNetworkAttachment(&NetworkAttachment{NetworkID: ib.ID, LabelKey: "pool", LabelValue: "h20-a"}); !errors.Is(err, ErrNetworkAttachmentExists) {
		t.Fatalf("duplicate label attachment err = %v", err)
	}
	byNode, err := s.CreateNetworkAttachment(&NetworkAttachment{NetworkID: ib.ID, NodeID: node.ID, HCAs: "[]"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateNetworkAttachment(&NetworkAttachment{NetworkID: ib.ID, NodeID: node.ID}); !errors.Is(err, ErrNetworkAttachmentExists) {
		t.Fatalf("duplicate node attachment err = %v", err)
	}
	if _, err := s.CreateNetworkAttachment(&NetworkAttachment{NetworkID: 999, NodeID: node.ID}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("attach to missing network err = %v", err)
	}
	if _, err := s.CreateNetworkAttachment(&NetworkAttachment{NetworkID: other.ID, NodeID: node.ID}); err != nil {
		t.Fatal(err)
	}

	got, err := s.UpdateNetworkAttachmentOverrides(ib.ID, byNode.ID, "bond0", "10.20.1.11", []string{"mlx5_0", "mlx5_1"})
	if err != nil || got.Interface != "bond0" || got.IP != "10.20.1.11" || got.HCAs != `["mlx5_0","mlx5_1"]` {
		t.Fatalf("override = %#v, %v", got, err)
	}
	if _, err := s.UpdateNetworkAttachmentOverrides(other.ID, byNode.ID, "", "", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("override through the wrong network err = %v", err)
	}
	if err := s.DeleteNetworkAttachment(other.ID, byLabel.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("detach through the wrong network err = %v", err)
	}
	if err := s.DeleteNetworkAttachment(ib.ID, byLabel.ID); err != nil {
		t.Fatal(err)
	}
	all, err := s.ListNetworkAttachments()
	if err != nil || len(all) != 2 || all[0].ID != byNode.ID {
		t.Fatalf("attachments = %#v, %v", all, err)
	}

	if err := s.DeleteNetwork(ib.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNetwork(ib.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete err = %v", err)
	}
	all, _ = s.ListNetworkAttachments()
	if len(all) != 1 || all[0].NetworkID != other.ID {
		t.Fatalf("attachments after network delete = %#v", all)
	}
	if err := s.DeleteNode(node.UUID); err != nil {
		t.Fatal(err)
	}
	all, _ = s.ListNetworkAttachments()
	if len(all) != 0 {
		t.Fatalf("attachments after node delete = %#v", all)
	}
	networks, _ := s.ListNetworks()
	if len(networks) != 1 || networks[0].Name != "storage" {
		t.Fatalf("networks = %#v", networks)
	}
}

func TestUpdateNodeStatusKeepsInventoryFromOlderAgents(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.RegisterNode("uuid-inv", HashToken("tok"), "h"); err != nil {
		t.Fatal(err)
	}
	inv := proto.NetInventory{
		Interfaces: []proto.NetInterface{{Name: "eth0", State: "up", Addrs: []string{"10.0.0.2/24"}}},
		RDMAPorts:  []proto.RDMAPort{{Device: "mlx5_0", Port: 1, State: "ACTIVE", LinkLayer: "InfiniBand", RateGbps: 400}},
	}
	if err := s.UpdateNodeStatus("uuid-inv", proto.NodeStatus{Network: &inv}); err != nil {
		t.Fatal(err)
	}
	read := func() proto.NetInventory {
		t.Helper()
		n, err := s.NodeByUUID("uuid-inv")
		if err != nil {
			t.Fatal(err)
		}
		var got proto.NetInventory
		if err := json.Unmarshal([]byte(n.NetworkInventory), &got); err != nil {
			t.Fatalf("inventory %q: %v", n.NetworkInventory, err)
		}
		return got
	}
	if got := read(); len(got.Interfaces) != 1 || got.RDMAPorts[0].RateGbps != 400 {
		t.Fatalf("inventory = %#v", got)
	}
	// An agent without the field (nil) must not erase the last inventory.
	if err := s.UpdateNodeStatus("uuid-inv", proto.NodeStatus{}); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got.Interfaces) != 1 {
		t.Fatalf("inventory erased by old agent: %#v", got)
	}
	empty := proto.NetInventory{Interfaces: []proto.NetInterface{}, RDMAPorts: []proto.RDMAPort{}}
	if err := s.UpdateNodeStatus("uuid-inv", proto.NodeStatus{Network: &empty}); err != nil {
		t.Fatal(err)
	}
	if got := read(); len(got.Interfaces) != 0 || got.RDMAPorts == nil {
		t.Fatalf("empty inventory not stored: %#v", got)
	}
}

func TestNetworkObjectsMigrationAddsSchemaAndIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(memdb.DSN(t, "network-objects-migration")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}, &Node{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ALTER TABLE nodes DROP COLUMN network_inventory").Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByVersion(t, 96)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn(&Node{}, "NetworkInventory") || !db.Migrator().HasTable(&Network{}) || !db.Migrator().HasTable(&NetworkAttachment{}) {
		t.Fatal("network schema missing after migration")
	}
	var marker SchemaMigration
	if err := db.First(&marker, 96).Error; err != nil || marker.Name != "network_objects" {
		t.Fatalf("migration marker = %+v, err=%v", marker, err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("migration is not idempotent: %v", err)
	}
}

func TestNetworkObjectsMigrationRollsBackWithItsMarker(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(memdb.DSN(t, "network-objects-migration-rollback")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}); err != nil {
		t.Fatal(err)
	}
	m := migrationByVersion(t, 96)
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected failure")
	}}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("migration succeeded despite injected failure")
	}
	if db.Migrator().HasTable(&Network{}) || db.Migrator().HasTable(&NetworkAttachment{}) {
		t.Fatal("network tables survived a rolled-back migration")
	}
	var count int64
	db.Model(&SchemaMigration{}).Where("version = ?", 96).Count(&count)
	if count != 0 {
		t.Fatal("marker recorded for a failed migration")
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("retry after rollback: %v", err)
	}
}

func TestServingForwardStatus(t *testing.T) {
	s := newTestStore(t)
	with, err := s.RegisterNode("with-token", HashToken("t1"), "a")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := NodeServingForward(""); ok {
		t.Fatal("empty status decoded")
	}
	first := ServingForwardStatus{Mode: ServingForwardUnreachable, Reason: "dial timeout", At: time.Unix(100, 0).UTC()}
	if err := s.SetNodeServingForward(with.UUID, first); err != nil {
		t.Fatal(err)
	}
	// Same mode and reason: the first timestamp stays.
	if err := s.SetNodeServingForward(with.UUID, ServingForwardStatus{Mode: ServingForwardUnreachable, Reason: "dial timeout", At: time.Unix(200, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	node, _ := s.NodeByUUID(with.UUID)
	if got, ok := NodeServingForward(node.ServingForward); !ok || !got.At.Equal(first.At) {
		t.Fatalf("status = %#v", got)
	}
	if err := s.SetNodeServingForward(with.UUID, ServingForwardStatus{Mode: ServingForwardDirect, At: time.Unix(300, 0).UTC()}); err != nil {
		t.Fatal(err)
	}
	node, _ = s.NodeByUUID(with.UUID)
	if got, _ := NodeServingForward(node.ServingForward); got.Mode != ServingForwardDirect || got.Reason != "" {
		t.Fatalf("status = %#v", got)
	}
	if err := s.SetNodeServingForward("missing", first); err == nil {
		t.Fatal("status for a missing node accepted")
	}
}

func TestServingForwardStatusMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(memdb.DSN(t, "serving-forward-migration")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}, &Node{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ALTER TABLE nodes DROP COLUMN serving_forward").Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByVersion(t, 98)
	failing := migration{Version: 98, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected failure")
	}}
	if err := migrateDB(db, []migration{failing}); err == nil || db.Migrator().HasColumn(&Node{}, "ServingForward") {
		t.Fatalf("failed migration left the column (err=%v)", err)
	}
	if err := migrateDB(db, []migration{m}); err != nil || !db.Migrator().HasColumn(&Node{}, "ServingForward") {
		t.Fatalf("migration err = %v", err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}
}

func TestNetworkTypeRDMAMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(memdb.DSN(t, "network-type-rdma-migration")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&SchemaMigration{}, &Network{}); err != nil {
		t.Fatal(err)
	}
	for i, typ := range []string{"roce", "ib", "ethernet"} {
		db.Create(&Network{Name: typ, Type: typ, Roles: "[]", ID: uint(i + 1)})
	}
	m := migrationByVersion(t, 99)
	failing := migration{Version: 99, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return errors.New("injected failure")
	}}
	if err := migrateDB(db, []migration{failing}); err == nil {
		t.Fatal("injected failure did not fail the migration")
	}
	var unchanged int64
	db.Model(&Network{}).Where("type IN ?", []string{"roce", "ib"}).Count(&unchanged)
	if unchanged != 2 {
		t.Fatalf("rolled-back migration changed %d rows", 2-unchanged)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	var types []string
	db.Model(&Network{}).Order("id").Pluck("type", &types)
	if !reflect.DeepEqual(types, []string{"rdma", "rdma", "ethernet"}) {
		t.Fatalf("types = %v", types)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}
}

func TestPlaintextTokenIgnoresThePlaceholder(t *testing.T) {
	s := newTestStore(t)
	legacy, err := s.RegisterNode("legacy-node", HashToken("x"), "h")
	if err != nil {
		t.Fatal(err)
	}
	if token, ok := legacy.PlaintextToken(); ok || token != "" {
		t.Fatalf("placeholder read as a token: %q", token)
	}
	pending, plain, err := s.CreateNodePending("p")
	if err != nil {
		t.Fatal(err)
	}
	if token, ok := pending.PlaintextToken(); !ok || token != plain {
		t.Fatalf("token = %q, %v", token, ok)
	}
	if _, ok := (Node{}).PlaintextToken(); ok {
		t.Fatal("empty token accepted")
	}
}

func TestConcurrentNetworkLabelEditsClaimSelectorOnce(t *testing.T) {
	s := newTestStore(t)
	network, err := s.CreateNetwork(&Network{Name: "training", Type: "ethernet"})
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, key := range []string{"pool", "site"} {
		a, err := s.CreateNetworkAttachment(&NetworkAttachment{NetworkID: network.ID, LabelKey: key})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			results <- s.UpdateNetworkAttachmentLabel(network.ID, a.ID, "location", "west")
		}()
	}
	close(start)
	var ok, conflict int
	for range 2 {
		switch err := <-results; {
		case err == nil:
			ok++
		case errors.Is(err, ErrNetworkAttachmentExists):
			conflict++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("success=%d conflicts=%d", ok, conflict)
	}
}

func TestNetworkNameReservesManagement(t *testing.T) {
	s := newTestStore(t)
	audit := SystemAudit(AuditSourceSeed, "tests.network")
	existing, err := s.CreateNetwork(&Network{Name: "storage", Type: "host_ethernet", Roles: EncodeStringList([]string{"storage_sync"})})
	if err != nil {
		t.Fatal(err)
	}
	for _, reserved := range []string{"management", "MANAGEMENT", "Management", " management "} {
		if _, err := s.CreateNetwork(&Network{Name: reserved, Type: "host_ethernet", Roles: "[]"}); !errors.Is(err, ErrNetworkNameTaken) {
			t.Fatalf("CreateNetwork(%q) err = %v, want ErrNetworkNameTaken", reserved, err)
		}
		if _, err := s.CreateNetworkAudited(context.Background(), audit, &Network{Name: reserved, Type: "host_ethernet", Roles: "[]"}); !errors.Is(err, ErrNetworkNameTaken) {
			t.Fatalf("CreateNetworkAudited(%q) err = %v, want ErrNetworkNameTaken", reserved, err)
		}
		rename := *existing
		rename.Name = reserved
		if _, err := s.UpdateNetwork(&rename); !errors.Is(err, ErrNetworkNameTaken) {
			t.Fatalf("UpdateNetwork(%q) err = %v, want ErrNetworkNameTaken", reserved, err)
		}
		if _, err := s.UpdateNetworkAudited(context.Background(), audit, &rename); !errors.Is(err, ErrNetworkNameTaken) {
			t.Fatalf("UpdateNetworkAudited(%q) err = %v, want ErrNetworkNameTaken", reserved, err)
		}
	}
	if _, err := s.UpdateNetwork(&Network{ID: 999, Name: "management"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateNetwork missing id err = %v, want ErrNotFound", err)
	}
	if _, err := s.UpdateNetworkAudited(context.Background(), audit, &Network{ID: 999, Name: "management"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateNetworkAudited missing id err = %v, want ErrNotFound", err)
	}
}

func TestConcurrentNetworkCreateAndRenameMapUniqueConflict(t *testing.T) {
	s := newTestStore(t)
	audit := SystemAudit(AuditSourceSeed, "tests.network")

	// Direct SQLite UNIQUE constraint error (2067) must map to ErrNetworkNameTaken.
	first, err := s.CreateNetwork(&Network{Name: "direct-dup", Type: "host_ethernet", Roles: "[]"})
	if err != nil {
		t.Fatal(err)
	}
	rawErr := s.db.Create(&Network{Name: "direct-dup", Type: "host_ethernet", Roles: "[]"}).Error
	if rawErr == nil {
		t.Fatal("expected SQLite UNIQUE error on direct duplicate insert")
	}
	if err := networkWriteError(rawErr); !errors.Is(err, ErrNetworkNameTaken) {
		t.Fatalf("networkWriteError(%v) = %v, want ErrNetworkNameTaken", rawErr, err)
	}
	// Real SQLite non-UNIQUE constraint (1555 SQLITE_CONSTRAINT_PRIMARYKEY) must
	// NOT be misclassified as ErrNetworkNameTaken.
	rawPKErr := s.db.Create(&Network{ID: first.ID, Name: "distinct-pk-collision", Type: "host_ethernet", Roles: "[]"}).Error
	if rawPKErr == nil {
		t.Fatal("expected SQLite PRIMARY KEY constraint error on duplicate ID insert")
	}
	if got := networkWriteError(rawPKErr); errors.Is(got, ErrNetworkNameTaken) || !errors.Is(got, rawPKErr) {
		t.Fatalf("networkWriteError(%v) = %v, want original primary-key error", rawPKErr, got)
	}
	if err := networkWriteError(gorm.ErrDuplicatedKey); !errors.Is(err, ErrNetworkNameTaken) {
		t.Fatalf("networkWriteError(ErrDuplicatedKey) = %v, want ErrNetworkNameTaken", err)
	}
	unrelated := errors.New("boom")
	if err := networkWriteError(unrelated); !errors.Is(err, unrelated) {
		t.Fatalf("networkWriteError(unrelated) = %v, want %v", err, unrelated)
	}

	// Concurrent CreateNetwork & CreateNetworkAudited with identical and case-variant names.
	for round := range 4 {
		for _, audited := range []bool{false, true} {
			name := fmt.Sprintf("race-%d-%t", round, audited)
			names := []string{name, name, "RACE-" + name[5:], name}
			start := make(chan struct{})
			errs := make([]error, len(names))
			var wg sync.WaitGroup
			for i, candidate := range names {
				wg.Add(1)
				go func(idx int, nm string) {
					defer wg.Done()
					<-start
					row := &Network{Name: nm, Type: "host_ethernet", Roles: EncodeStringList([]string{"compute"})}
					if audited {
						_, errs[idx] = s.CreateNetworkAudited(context.Background(), audit, row)
					} else {
						_, errs[idx] = s.CreateNetwork(row)
					}
				}(i, candidate)
			}
			close(start)
			wg.Wait()
			var ok, taken int
			for _, err := range errs {
				switch {
				case err == nil:
					ok++
				case errors.Is(err, ErrNetworkNameTaken):
					taken++
				default:
					t.Fatalf("round %d audited=%t unexpected err: %v", round, audited, err)
				}
			}
			if ok != 1 || taken != len(names)-1 {
				t.Fatalf("round %d audited=%t: ok=%d taken=%d", round, audited, ok, taken)
			}
		}
	}

	// Concurrent UpdateNetwork / UpdateNetworkAudited renaming two networks to one name.
	for _, audited := range []bool{false, true} {
		a, err := s.CreateNetwork(&Network{Name: fmt.Sprintf("ren-a-%t", audited), Type: "host_ethernet", Roles: "[]"})
		if err != nil {
			t.Fatal(err)
		}
		b, err := s.CreateNetwork(&Network{Name: fmt.Sprintf("ren-b-%t", audited), Type: "host_ethernet", Roles: "[]"})
		if err != nil {
			t.Fatal(err)
		}
		target := fmt.Sprintf("ren-target-%t", audited)
		start := make(chan struct{})
		results := make(chan error, 2)
		for _, net := range []*Network{a, b} {
			go func(row Network) {
				<-start
				row.Name = target
				var err error
				if audited {
					_, err = s.UpdateNetworkAudited(context.Background(), audit, &row)
				} else {
					_, err = s.UpdateNetwork(&row)
				}
				results <- err
			}(*net)
		}
		close(start)
		var ok, taken int
		for range 2 {
			switch err := <-results; {
			case err == nil:
				ok++
			case errors.Is(err, ErrNetworkNameTaken):
				taken++
			default:
				t.Fatalf("rename audited=%t unexpected err: %v", audited, err)
			}
		}
		if ok != 1 || taken != 1 {
			t.Fatalf("rename audited=%t: ok=%d taken=%d", audited, ok, taken)
		}
	}
}
