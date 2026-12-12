package store

import (
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// Migration 318 adds the routing columns. Existing deployments follow the
// platform's rules ("") and existing instances route as before (not paused,
// no limit); the columns and the marker commit together, a failure leaves
// neither, and a restart after it applies the migration.
func TestRoutingControlsMigration(t *testing.T) {
	open := func(name string) *gorm.DB {
		db, err := gorm.Open(sqlite.Open(memdb.DSN(t, name)), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&SchemaMigration{}, &Deployment{}, &Instance{}); err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{} {
			if err := db.Exec(stmt).Error; err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
		for _, column := range deploymentRoutingColumns {
			if err := db.Exec("ALTER TABLE deployments DROP COLUMN " + column).Error; err != nil {
				t.Fatal(err)
			}
		}
		for _, stmt := range []string{
			"ALTER TABLE instances DROP COLUMN route_paused",
			"ALTER TABLE instances DROP COLUMN route_max_inflight",
			"INSERT INTO deployments (id, tenant_id, owner_account_id, name) VALUES (7, 1, 1, 'old')",
			"INSERT INTO instances (id, tenant_id, uuid, deployment_id, state) VALUES (9, 1, 'old-inst', 7, 'running')",
		} {
			if err := db.Exec(stmt).Error; err != nil {
				t.Fatalf("%s: %v", stmt, err)
			}
		}
		return db
	}
	columns := func(db *gorm.DB) (deployment, paused, limit bool) {
		deployment = true
		for _, column := range deploymentRoutingColumns {
			deployment = deployment && db.Migrator().HasColumn(&Deployment{}, column)
		}
		return deployment, db.Migrator().HasColumn(&Instance{}, "RoutePaused"), db.Migrator().HasColumn(&Instance{}, "RouteMaxInflight")
	}
	m := migrationByVersion(t, 318)
	if m.Name != "routing_controls" {
		t.Fatalf("migration 318 is %q", m.Name)
	}

	db := open("routing-controls")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if d, p, l := columns(db); !d || !p || !l {
		t.Fatalf("columns after migration: deployment=%v route_paused=%v route_max_inflight=%v", d, p, l)
	}
	var dep Deployment
	if err := db.First(&dep, 7).Error; err != nil || dep.Routing != (deploymentRoutingRules{}) {
		t.Fatalf("existing deployment rules = %+v err=%v, want the platform's", dep.Routing, err)
	}
	var inst struct {
		RoutePaused      bool
		RouteMaxInflight int
	}
	if err := db.Raw("SELECT route_paused, route_max_inflight FROM instances WHERE id = 9").Scan(&inst).Error; err != nil || inst.RoutePaused || inst.RouteMaxInflight != 0 {
		t.Fatalf("existing instance control = %+v err=%v, want none", inst, err)
	}
	var marker SchemaMigration
	if err := db.First(&marker, 318).Error; err != nil || marker.Name != "routing_controls" {
		t.Fatalf("marker = %+v err=%v", marker, err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("not idempotent: %v", err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = 318").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatalf("rerun without marker: %v", err)
	}

	rollback := open("routing-controls-rollback")
	want := errors.New("injected routing_controls failure")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return want
	}}
	if err := applyMigration(rollback, failing); !errors.Is(err, want) {
		t.Fatalf("error = %v", err)
	}
	if d, p, l := columns(rollback); d || p || l {
		t.Fatalf("columns survived the failed migration: %v %v %v", d, p, l)
	}
	var count int64
	if err := rollback.Model(&SchemaMigration{}).Where("version = ?", 318).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("marker count = %d err=%v", count, err)
	}
	if err := migrateDB(rollback, []migration{m}); err != nil {
		t.Fatalf("restart after rollback: %v", err)
	}
	if d, p, l := columns(rollback); !d || !p || !l {
		t.Fatal("restart after rollback did not add the columns")
	}
}

func TestGatewayRoutingRulesSettingRoundTrips(t *testing.T) {
	st := newTestStore(t)
	if raw, err := st.GatewayRoutingRules(); err != nil || raw != "" {
		t.Fatalf("nothing saved: %q %v", raw, err)
	}
	if err := st.SetGatewayRoutingRules(t.Context(), `{"slow_start":{}}`); err != nil {
		t.Fatal(err)
	}
	if raw, err := st.GatewayRoutingRules(); err != nil || raw != `{"slow_start":{}}` {
		t.Fatalf("read back %q %v", raw, err)
	}
}

// A deployment's own rules are saved whole and announced as a deployment
// change, which is what makes the gateway apply them; a missing deployment
// is ErrNotFound and announces nothing.
func TestSetDeploymentRoutingRulesSavesAndAnnounces(t *testing.T) {
	st := newTestStore(t)
	dep, err := st.CreateDeployment(&Deployment{Name: "rules"})
	if err != nil {
		t.Fatal(err)
	}
	sub := st.Bus.Subscribe(8, "deployment")
	defer sub.Close()
	rules := routingrules.Override{SlowReplica: &routingrules.SlowReplica{Enabled: true, Preset: routingrules.PresetLoose}}
	if err := st.SetDeploymentRoutingRules(dep.ID, rules); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetDeployment(dep.ID)
	if back := got.RoutingOverride(); back.SlowStart != nil || back.SlowReplica == nil || back.SlowReplica.Threshold != 3 || back.SlowReplica.KeepPercent != 50 || !back.SlowReplica.Enabled {
		t.Fatalf("stored %+v", got.Routing)
	}
	select {
	case e := <-sub.C():
		if e.Reason != "routing" {
			t.Fatalf("event %+v, want a routing change", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no deployment change announced")
	}
	if err := st.SetDeploymentRoutingRules(dep.ID+100, rules); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing deployment: %v", err)
	}
	// Following the platform again writes every column back to zero.
	if err := st.SetDeploymentRoutingRules(dep.ID, routingrules.Override{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.GetDeployment(dep.ID); got.Routing != (deploymentRoutingRules{}) {
		t.Fatalf("after clearing: %+v", got.Routing)
	}
}

func TestDeploymentRoutingRulesRoundTripThroughTheColumns(t *testing.T) {
	for _, o := range []routingrules.Override{
		{},
		{SlowStart: &routingrules.SlowStart{Enabled: false, WindowSeconds: 120, InitialConcurrency: 2}},
		{SlowReplica: &routingrules.SlowReplica{Enabled: true, Preset: routingrules.PresetCustom, Threshold: 1.7, KeepPercent: 40}},
	} {
		var d Deployment
		d.SetRoutingOverride(o)
		back := d.RoutingOverride()
		if (back.SlowStart == nil) != (o.SlowStart == nil) || (back.SlowReplica == nil) != (o.SlowReplica == nil) {
			t.Fatalf("%+v read back as %+v", o, back)
		}
		if o.SlowStart != nil && *back.SlowStart != *o.SlowStart {
			t.Fatalf("slow start %+v read back as %+v", *o.SlowStart, *back.SlowStart)
		}
		if o.SlowReplica != nil && *back.SlowReplica != *o.SlowReplica {
			t.Fatalf("slow replica %+v read back as %+v", *o.SlowReplica, *back.SlowReplica)
		}
	}
}

// An instance's routing control is written, recorded on its timeline with
// the routing kind and announced as an instance change; a missing instance
// writes and announces nothing.
func TestSetInstanceRouteControlWritesRecordsAndAnnounces(t *testing.T) {
	st := newTestStore(t)
	dep, err := st.CreateDeployment(&Deployment{Name: "controls"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateInstance(&Instance{UUID: "ctl-1", DeploymentID: dep.ID, NodeID: 1, State: proto.InstRunning}); err != nil {
		t.Fatal(err)
	}
	sub := st.Bus.Subscribe(8, "instance")
	defer sub.Close()
	params := map[string]any{"mode": "limit", "limit": 8, "user": "admin"}
	inst, err := st.SetInstanceRouteControl("ctl-1", false, 8, routingrules.EventControlChanged, params)
	if err != nil || inst.RouteMaxInflight != 8 || inst.RoutePaused {
		t.Fatalf("returned %+v %v", inst, err)
	}
	if got, _ := st.InstanceByUUID("ctl-1"); got.RouteMaxInflight != 8 || got.RoutePaused {
		t.Fatalf("stored %+v", got)
	}
	select {
	case e := <-sub.C():
		if e.Key != "ctl-1" || e.Reason != "route_control" {
			t.Fatalf("event %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no instance change announced")
	}
	events, err := st.DeploymentEventsByCode(dep.ID, routingrules.EventCodes, 10)
	if err != nil || len(events) != 1 || events[0].Kind != routingrules.EventKind || events[0].InstanceUUID != "ctl-1" {
		t.Fatalf("timeline = %+v err=%v", events, err)
	}
	if _, err := st.SetInstanceRouteControl("ctl-1", true, 0, routingrules.EventControlChanged, map[string]any{"mode": "pause"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.InstanceByUUID("ctl-1"); !got.RoutePaused || got.RouteMaxInflight != 0 {
		t.Fatalf("paused row %+v", got)
	}
	if _, err := st.SetInstanceRouteControl("nope", true, 0, routingrules.EventControlChanged, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing instance: %v", err)
	}
}

// The tenant's routing reads name only its own deployments, filtered in the
// query: those that set rules, and the active multi-replica ones.
func TestTenantRoutingReadsAreFilteredAndScoped(t *testing.T) {
	st := newTestStore(t)
	if err := st.DB().Create(&Tenant{ID: 2, Slug: "other", Name: "Other"}).Error; err != nil {
		t.Fatal(err)
	}
	mk := func(tenant TenantID, name string, replicas int, state DeploymentState) *Deployment {
		d, err := st.InTenant(tenant).CreateDeploymentWithRequirements(&Deployment{Name: name, Replicas: replicas, State: state, OwnerAccountID: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	own := mk(DefaultTenantID, "own", 3, DeployActive)
	mk(DefaultTenantID, "single", 1, DeployActive)
	mk(DefaultTenantID, "stopped", 3, DeployStopped)
	foreign := mk(TenantID(2), "foreign", 3, DeployActive)
	for _, d := range []*Deployment{own, foreign} {
		if err := st.SetDeploymentRoutingRules(d.ID, routingrules.Override{SlowStart: &routingrules.SlowStart{Enabled: true, WindowSeconds: 30, InitialConcurrency: 1}}); err != nil {
			t.Fatal(err)
		}
	}
	names := func(ds []Deployment, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, d := range ds {
			out = append(out, d.Name)
		}
		return out
	}
	if got := names(st.InTenant(DefaultTenantID).DeploymentsWithRoutingRules()); len(got) != 1 || got[0] != "own" {
		t.Fatalf("with rules %v, want own alone", got)
	}
	if got := names(st.InTenant(DefaultTenantID).MultiReplicaDeployments()); len(got) != 1 || got[0] != "own" {
		t.Fatalf("multi-replica %v, want own alone", got)
	}
}
