package store

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
)

// cardNode is a node with two cards: a healthy one (3f) and one whose health
// the test sets (40) — the report a status loop would send.
func cardNode(t *testing.T, s *Store, uuid string) func(code string, foreign bool) {
	t.Helper()
	if _, err := s.RegisterNode(uuid, HashToken(uuid), uuid); err != nil {
		t.Fatal(err)
	}
	ok := true
	return func(code string, foreign bool) {
		t.Helper()
		second := proto.GPUInfo{Index: 1, UUID: "GPU-40", Vendor: "nvidia", PCIeBDF: "0000:40:00.0", MemoryTotalBytes: 24 << 30,
			HealthCode: code, HealthStatus: accelerator.HealthLevel(code), Healthy: accelerator.HealthSchedulable(accelerator.HealthLevel(code))}
		if foreign {
			second.ForeignProcesses = []proto.CardProcess{{PID: 42, Name: "python3"}}
		}
		cards := []proto.GPUInfo{{Index: 0, UUID: "GPU-3f", Vendor: "nvidia", PCIeBDF: "0000:3f:00.0", MemoryTotalBytes: 24 << 30, Healthy: true}, second}
		if err := s.UpdateNodeStatus(uuid, proto.NodeStatus{GPUProbeOK: &ok, GPUs: cards, Sys: proto.SysInfo{RuntimeDriver: "docker"}}); err != nil {
			t.Fatal(err)
		}
	}
}

func cardOf(t *testing.T, s *Store, nodeUUID, bdf string) GPU {
	t.Helper()
	node, err := s.NodeWithGPUs(nodeUUID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range node.GPUs {
		if g.PCIeBDF == bdf {
			return g
		}
	}
	t.Fatalf("no card %s on %s", bdf, nodeUUID)
	return GPU{}
}

var card40 = accelerator.CardIdent("GPU-40", "0000:40:00.0")

// An operator's stop holds whatever the reports say, and only they lift it.
// The reports neither undo it nor rewrite the row for it.
func TestAnOperatorsCardStopHoldsUntilTheyLiftIt(t *testing.T) {
	s := newTestStore(t)
	report := cardNode(t, s, "n-stop")
	report("", false)
	if _, err := s.SetCardScheduling("n-stop", card40, CardSchedulingStopped); err != nil {
		t.Fatal(err)
	}
	c := cardOf(t, s, "n-stop", "0000:40:00.0")
	if c.CanTakeWork() || !c.SchedulingStopped || fmt.Sprint(c.SchedulingActions()) != "[schedulable]" {
		t.Fatalf("stopped card = can=%v stopped=%v actions=%v", c.CanTakeWork(), c.SchedulingStopped, c.SchedulingActions())
	}
	before := c.UpdatedAt
	for i := 0; i < 3; i++ {
		report("", false)
	}
	c = cardOf(t, s, "n-stop", "0000:40:00.0")
	if c.CanTakeWork() || !c.SchedulingStopped {
		t.Fatal("a report lifted the operator's stop")
	}
	if !c.UpdatedAt.Equal(before) {
		t.Fatal("unchanged reports rewrote the stopped card's row")
	}
	if other := cardOf(t, s, "n-stop", "0000:3f:00.0"); !other.CanTakeWork() {
		t.Fatal("stopping one card stopped another")
	}
	if _, err := s.SetCardScheduling("n-stop", card40, CardSchedulingSchedulable); err != nil {
		t.Fatal(err)
	}
	if c := cardOf(t, s, "n-stop", "0000:40:00.0"); !c.CanTakeWork() || c.SchedulingStopped {
		t.Fatalf("after lifting: %+v", c)
	}
}

func TestSetCardSchedulingRefusals(t *testing.T) {
	s := newTestStore(t)
	report := cardNode(t, s, "n-refuse")
	report("", false)
	if _, err := s.SetCardScheduling("n-refuse", card40, "paused"); !errors.Is(err, ErrInvalidCardScheduling) {
		t.Fatalf("invalid = %v", err)
	}
	if _, err := s.SetCardScheduling("n-refuse", "pci:0000:99:00.0", CardSchedulingStopped); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown card = %v", err)
	}
	if _, err := s.SetCardScheduling("n-missing", card40, CardSchedulingStopped); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown node = %v", err)
	}
	if err := s.db.Model(&GPU{}).Where("ident = ?", card40).Update("ownership", accelerator.CardPassedThrough).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCardScheduling("n-refuse", card40, CardSchedulingSchedulable); !errors.Is(err, ErrCardNotOwned) {
		t.Fatalf("lent card = %v", err)
	}
	if c := cardOf(t, s, "n-refuse", "0000:40:00.0"); c.SchedulingActions() != nil {
		t.Fatalf("a lent card offers %v", c.SchedulingActions())
	}
}

// The fleet's capacity counts read the operator's decisions too.
func TestFleetCountsReadTheOperatorsCardDecisions(t *testing.T) {
	s := newTestStore(t)
	report := cardNode(t, s, "n-fleet")
	report(accelerator.HealthRuntimeUnusable, false)
	count := func() (cards, unusable int) {
		groups, err := s.OnlineGPUGroups()
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range groups {
			cards, unusable = cards+g.Cards, unusable+g.Unusable
		}
		return
	}
	if c, u := count(); c != 1 || u != 1 {
		t.Fatalf("faulty: cards=%d unusable=%d", c, u)
	}
	if _, err := s.SetCardScheduling("n-fleet", card40, CardSchedulingSchedulable); err != nil {
		t.Fatal(err)
	}
	if c, u := count(); c != 2 || u != 0 {
		t.Fatalf("allowed: cards=%d unusable=%d", c, u)
	}
	if _, err := s.SetCardScheduling("n-fleet", accelerator.CardIdent("GPU-3f", "0000:3f:00.0"), CardSchedulingStopped); err != nil {
		t.Fatal(err)
	}
	if c, u := count(); c != 1 || u != 1 {
		t.Fatalf("one stopped: cards=%d unusable=%d", c, u)
	}
}

func TestGPUOperatorSchedulingMigration(t *testing.T) {
	s := newTestStore(t)
	db := s.db
	m := migrationByName(t, "gpu_operator_scheduling")
	for _, c := range []string{"SchedulingStopped", "SchedulingAllowedAt"} {
		if !db.Migrator().HasColumn(&GPU{}, c) {
			t.Fatalf("%s missing after migrations", c)
		}
	}
	// Applying it again changes nothing.
	if err := m.Apply(db); err != nil {
		t.Fatalf("second application: %v", err)
	}
	// From before the columns: they arrive with nothing decided.
	t.Run("from an older schema", func(t *testing.T) {
		old := nodesOnlyDB(t, "")
		if err := old.Exec(`CREATE TABLE gpus (id INTEGER PRIMARY KEY, node_id INTEGER, ident TEXT)`).Error; err != nil {
			t.Fatal(err)
		}
		if err := old.Exec(`INSERT INTO gpus (node_id, ident) VALUES (1, 'pci:0000:3f:00.0')`).Error; err != nil {
			t.Fatal(err)
		}
		if err := migrateDB(old, []migration{m}); err != nil {
			t.Fatal(err)
		}
		var row struct {
			SchedulingStopped   bool
			SchedulingAllowedAt *time.Time
		}
		if err := old.Raw(`SELECT scheduling_stopped, scheduling_allowed_at FROM gpus`).Scan(&row).Error; err != nil || row.SchedulingStopped || row.SchedulingAllowedAt != nil {
			t.Fatalf("existing card = %+v, %v", row, err)
		}
	})
	t.Run("rollback", func(t *testing.T) {
		failing := nodesOnlyDB(t, "")
		if err := failing.Exec(`CREATE TABLE gpus (id INTEGER PRIMARY KEY, node_id INTEGER, ident TEXT)`).Error; err != nil {
			t.Fatal(err)
		}
		if err := failing.Exec(fmt.Sprintf(`CREATE TRIGGER fail_marker BEFORE INSERT ON schema_migrations WHEN NEW.version=%d BEGIN SELECT RAISE(ABORT, 'injected'); END`, m.Version)).Error; err != nil {
			t.Fatal(err)
		}
		if err := migrateDB(failing, []migration{m}); err == nil {
			t.Fatal("injected marker failure did not fail the migration")
		}
		if failing.Migrator().HasColumn("gpus", "scheduling_stopped") {
			t.Fatal("the column survived a failed migration")
		}
	})
}

func TestKunlunDeviceFaultBlocksGrantWhileOperatorEnablePersists(t *testing.T) {
	s := newTestStore(t)
	const uuid = "kunlun-grant"
	if _, err := s.RegisterNode(uuid, HashToken(uuid), uuid); err != nil {
		t.Fatal(err)
	}
	const bdf = "0000:21:00.0"
	ident := accelerator.CardIdent("", bdf)
	report := func(code string) GPU {
		t.Helper()
		level := accelerator.HealthLevel(code)
		card := proto.GPUInfo{Index: 1, Name: "P800 PCIe", Vendor: accelerator.VendorKunlunxin, PCIeBDF: bdf, MemoryTotalBytes: 96 << 30,
			HealthStatus: level, HealthCode: code, Healthy: accelerator.HealthSchedulable(level)}
		ok := true
		if err := s.UpdateNodeStatus(uuid, proto.NodeStatus{GPUProbeOK: &ok, GPUs: []proto.GPUInfo{card}, Sys: proto.SysInfo{OS: "linux", Arch: "amd64", RuntimeDriver: "docker"}}); err != nil {
			t.Fatal(err)
		}
		return cardOf(t, s, uuid, bdf)
	}
	if c := report(accelerator.HealthVendorFault); c.CanTakeWork() {
		t.Fatal("a faulted card with automatic scheduling accepts work")
	}
	report("")
	for _, decision := range []CardScheduling{CardSchedulingStopped, CardSchedulingSchedulable} {
		if _, err := s.SetCardScheduling(uuid, ident, decision); err != nil {
			t.Fatal(err)
		}
	}
	c := report(accelerator.HealthVendorFault)
	if c.CanTakeWork() || c.SchedulingAllowedAt == nil {
		t.Errorf("faulted card: schedulable=%v, enabled=%v, health=%s/%s", c.CanTakeWork(), c.SchedulingAllowedAt != nil, c.HealthStatus, c.HealthCode)
	}
	if actions := fmt.Sprint(c.SchedulingActions()); actions != "[stopped]" {
		t.Errorf("faulted card must not offer enablement: %v", actions)
	}
	legacy := c
	legacy.Vendor, legacy.ArchID = "", "kl3"
	if legacy.CanTakeWork() {
		t.Error("a card identified from its architecture must refuse the same device fault")
	}
	legacy.Name, legacy.ArchID, legacy.ComputeCapability = "", "", ""
	node := Node{Framework: "xre", OS: "linux", Arch: "amd64", RuntimeDriver: "docker"}
	if node.CardTakesWork(legacy) || fmt.Sprint(node.CardSchedulingActions(legacy)) != "[stopped]" {
		t.Fatalf("framework-only Kunlun fault is actionable: allowed=%v actions=%v", node.CardTakesWork(legacy), node.CardSchedulingActions(legacy))
	}
	if _, err := s.SetCardScheduling(uuid, ident, CardSchedulingSchedulable); !errors.Is(err, ErrCardGrantBlocked) {
		t.Errorf("enable during a device grant fault: %v", err)
	}
	groups, err := s.OnlineGPUGroups()
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].Cards != 0 || groups[0].Unusable != 1 {
		t.Errorf("fleet advertised a card the device grant refuses: %+v", groups)
	}
	for _, code := range []string{accelerator.HealthMemoryUncorrectable, accelerator.HealthInventoryInvalid} {
		if g := report(code); g.CanTakeWork() || fmt.Sprint(g.SchedulingActions()) != "[stopped]" {
			t.Errorf("%s must prevent manual re-enablement", code)
		}
	}
	if c := report(accelerator.HealthTelemetryUnavailable); !c.CanTakeWork() {
		t.Error("a telemetry warning must not block device grants")
	}
	if c := report(""); !c.CanTakeWork() || c.SchedulingAllowedAt == nil {
		t.Error("recovery lost the operator's enable decision")
	}
}
