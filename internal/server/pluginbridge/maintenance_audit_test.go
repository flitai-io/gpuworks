//go:build linux || darwin

package pluginbridge

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/extpkg/layout"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/extsign"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

func newAuditedWorld(t *testing.T) *world {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(func() { layout.RemoveAll(dir) })
	st, err := store.OpenWith(filepath.Join(dir, "gpuworks.db"), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	root := extsign.NewRoot(t, "1")
	return &world{t: t, dir: dir, st: st, root: root, pub: extsign.NewPublisher(t, "acme", nil, root)}
}

func derefAudit(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func pluginAuditRows(t *testing.T, st *store.Store) []store.AuditEvent {
	t.Helper()
	var rows []store.AuditEvent
	if err := st.DB().Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestPluginMaintenanceRecordsSystemAuditEvents(t *testing.T) {
	w := newAuditedWorld(t)
	ahead := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	right := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	clk := &settableClock{wall: ahead}

	b, stop := openOnClock(t, w, clk, nil)
	install(t, b, w.pkg("acme_backup", "1.0.0", func(s *extsign.Spec) {
		s.Manifest.Permissions = []string{"push:node_holds"}
		s.Manifest.Uses = map[string]int{"table.node_holds": 1}
	}), false)
	pushAs(t, w, b, "acme_backup", []string{"push:node_holds"}, []string{"ACME_HOLD"},
		`{"body":{"nodes":{"12":{"code":"ACME_HOLD"}}},"generation":1,"kind":"node_holds","schema":1}`)
	stop()

	secretReason := "secret-maintenance-ticket-9911"
	clk.set(right)
	w.record(MaintenanceEntry{
		V: MaintenanceVersion, Op: MaintenanceClockReset, At: right, By: "root", To: right, Reason: secretReason,
	})
	w.record(MaintenanceEntry{
		V: MaintenanceVersion, Op: MaintenancePstateClear, At: right, By: "root", Owner: "acme_backup", Kind: extapi.KindNodeHolds, Reason: secretReason,
	})

	_, stop = openOnClock(t, w, clk, nil)
	stop()

	rows := pluginAuditRows(t, w.st)
	if len(rows) != 2 {
		t.Fatalf("audit rows = %d, want 2: %+v", len(rows), rows)
	}
	// First: clock_reset (no plugin object).
	if rows[0].ActorKind != auditlog.ActorSystem || rows[0].ActorName != store.AuditSourcePluginMaintenance ||
		rows[0].Action != "plugins.manage" || derefAudit(rows[0].ObjectKind) != "" || derefAudit(rows[0].ObjectID) != "" || rows[0].Result != store.AuditResultOK {
		t.Errorf("clock_reset audit = %+v", rows[0])
	}
	// Second: pstate_clear (plugin object acme_backup).
	if rows[1].ActorKind != auditlog.ActorSystem || rows[1].ActorName != store.AuditSourcePluginMaintenance ||
		rows[1].Action != "plugins.manage" || derefAudit(rows[1].ObjectKind) != "plugin" || derefAudit(rows[1].ObjectID) != "acme_backup" || derefAudit(rows[1].ObjectName) != "acme_backup" || rows[1].Result != store.AuditResultOK {
		t.Errorf("pstate_clear audit = %+v", rows[1])
	}
	for _, ev := range rows {
		if strings.Contains(derefAudit(ev.ObjectName), secretReason) || strings.Contains(derefAudit(ev.ObjectID), secretReason) || strings.Contains(ev.ActorName, secretReason) {
			t.Errorf("maintenance audit leaked reason %q: %+v", secretReason, ev)
		}
	}
}

func TestPluginBootUpgradeRecoveryRecordsSystemAuditEvent(t *testing.T) {
	w := newAuditedWorld(t)
	sp := &upgradeSpawner{}
	b, stop := w.openUpgrades(sp, 100*time.Millisecond)
	install(t, b, w.pkg("acme_backup", "1.0.0", nil), true)
	banners := func(s *extsign.Spec) {
		s.Manifest.Permissions = []string{"push:banners"}
		s.Manifest.Uses = map[string]int{"table.banners": 1}
	}
	if _, err := upgrade(t, b, "acme_backup", w.pkg("acme_backup", "2.0.0", banners)); err != nil {
		t.Fatal(err)
	}
	stop()

	// Simulate crash after 2.0.0 became current while upgrade marker still exists.
	snaps, err := b.pkgs.Dir.ListSnapshots("acme_backup")
	if err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots = %v %v", snaps, err)
	}
	if err := b.pkgs.Dir.WriteUpgrade("acme_backup", layout.Upgrade{
		From: "1.0.0", To: "2.0.0", Snapshot: snaps[0].Name, Started: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	_, stop2 := w.openUpgrades(sp, time.Hour)
	stop2()

	rows := pluginAuditRows(t, w.st)
	if len(rows) != 1 {
		t.Fatalf("boot recovery audit rows = %d, want 1: %+v", len(rows), rows)
	}
	ev := rows[0]
	if ev.ActorKind != auditlog.ActorSystem || ev.ActorName != store.AuditSourcePluginMaintenance ||
		ev.Action != "plugins.manage" || derefAudit(ev.ObjectKind) != "plugin" || derefAudit(ev.ObjectID) != "acme_backup" || derefAudit(ev.ObjectName) != "acme_backup" || ev.Result != store.AuditResultOK {
		t.Errorf("boot recovery audit = %+v", ev)
	}
}
