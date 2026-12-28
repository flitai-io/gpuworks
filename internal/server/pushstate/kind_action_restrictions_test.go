package pushstate

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store/pstate"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

// gatekeeper and warden are compiled modules that push action
// restrictions.
var (
	gatekeeper = Module{Name: "gatekeeper", Tables: []string{extapi.KindActionRestrictions}}
	warden     = Module{Name: "warden", Tables: []string{extapi.KindActionRestrictions}}
)

// manyRestrictions is a table of n account rows of the default tenant,
// each allowing deployments and nodes reads, with the tenant's row.
func manyRestrictions(n int) string {
	var b strings.Builder
	b.WriteString(`{"rows":[{"allow":["deployments.read","nodes.read","nodes.update"],"tenant_id":1}`)
	for i := 1; i <= n; i++ {
		b.WriteString(`,{"allow":["deployments.read","nodes.read"],"tenant_id":1,"user_id":` + strconv.Itoa(i) + `}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

const restrictMember7 = `{"rows":[{"allow":["deployments.read","nodes.read","nodes.update"],"tenant_id":1},` +
	`{"allow":["deployments.create","deployments.read","nodes.read"],"tenant_id":1,"user_id":7},` +
	`{"allow":["deployments.read"],"tenant_id":2,"user_id":9}]}`

// A module's rows narrow what each account may take, the tenant's and the
// account's intersected; an account or tenant without a row is free; a
// later push replaces the table and the console is told.
func TestActionRestrictionsNarrowPerTenantAndAccount(t *testing.T) {
	h := newHarness(t, openStore(t, ""), newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper)).load().run()
	if h.s.ActionRestrictions() != nil {
		t.Fatal("restrictions before any push")
	}
	before := h.features.Load()
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, restrictMember7)
	r := h.s.ActionRestrictions()
	for _, c := range []struct {
		tenant, user uint
		action       auth.Action
		want         bool
	}{
		{1, 3, auth.ActionNodesUpdate, true},
		{1, 3, auth.ActionDeploymentsCreate, false},
		{1, 7, auth.ActionDeploymentsCreate, false}, // the account allows it, the tenant does not
		{1, 7, auth.ActionNodesUpdate, false},       // the tenant allows it, the account does not
		{1, 7, auth.ActionNodesRead, true},
		{2, 9, auth.ActionDeploymentsRead, true},
		{2, 9, auth.ActionDeploymentsCreate, false},
		{2, 8, auth.ActionDeploymentsCreate, true},
	} {
		if got := r.Allows(c.tenant, c.user, c.action); got != c.want {
			t.Errorf("Allows(%d, %d, %s) = %t, want %t", c.tenant, c.user, c.action, got, c.want)
		}
	}
	if h.features.Load() == before {
		t.Fatal("the console was not told that the action sets changed")
	}
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 2, `{"rows":[{"allow":["deployments.create"],"tenant_id":1,"user_id":7}]}`)
	if r := h.s.ActionRestrictions(); !r.Allows(1, 3, auth.ActionDeploymentsCreate) || r.Allows(1, 7, auth.ActionNodesRead) {
		t.Fatal("the second push did not replace the first")
	}
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 3, `{}`)
	if h.s.ActionRestrictions() != nil {
		t.Fatal("an empty table left restrictions in force")
	}
}

// Two owners' rows of one key intersect (ADR 0084 decision 5's 全体放行),
// rows of different keys both bind, and withdrawing one owner's table
// leaves the other's alone.
//
//	go test -tags tenantguard -run TestActionRestrictionsOfTwoOwnersIntersect ./internal/server/pushstate/
func TestActionRestrictionsOfTwoOwnersIntersect(t *testing.T) {
	h := newHarness(t, openStore(t, ""), newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper, warden)).load().run()
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, `{"rows":[{"allow":["deployments.create","deployments.read","nodes.read"],"tenant_id":1,"user_id":7}]}`)
	h.push(warden.Pusher(), extapi.KindActionRestrictions, 1, `{"rows":[{"allow":["deployments.read","nodes.read","nodes.update"],"tenant_id":1},{"allow":["deployments.read","nodes.update"],"tenant_id":1,"user_id":7}]}`)
	r := h.s.ActionRestrictions()
	if !r.Allows(1, 7, auth.ActionDeploymentsRead) || r.Allows(1, 7, auth.ActionDeploymentsCreate) || r.Allows(1, 7, auth.ActionNodesRead) || r.Allows(1, 7, auth.ActionNodesUpdate) {
		t.Fatal("account 7's rows did not intersect")
	}
	if !r.Allows(1, 3, auth.ActionNodesUpdate) || r.Allows(1, 3, auth.ActionDeploymentsCreate) {
		t.Fatal("the tenant's row of the second owner does not bind")
	}
	if err := h.s.Withdraw(context.Background(), warden.Pusher(), extapi.KindActionRestrictions); err != nil {
		t.Fatal(err)
	}
	if r := h.s.ActionRestrictions(); !r.Allows(1, 7, auth.ActionDeploymentsCreate) || r.Allows(1, 7, auth.ActionNodesUpdate) || !r.Allows(1, 3, auth.ActionNodesDelete) {
		t.Fatal("withdrawing one owner's table did not leave exactly the other's")
	}
}

// A table naming an action its namespace does not have is refused whole
// with PLUGIN_WIRE_INVALID: a core name outside the vocabulary (the
// audit-only names included), a platform action on another tenant's row,
// an extension's action it does not declare; a malformed body is refused
// by its kind's rules; nothing of a refused table takes effect.
func TestActionRestrictionsRefuseActionsTheirNamespaceLacks(t *testing.T) {
	h := newHarness(t, openStore(t, ""), newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper),
		func(c *Config) {
			pkgs := slices.Clone(allPackages)
			pkgs[slices.IndexFunc(pkgs, func(p Package) bool { return p.ID == "acme_backup" })].Actions = []string{"acme_backup.read", "acme_backup.run"}
			c.Packages = pkgs
		}).load().run()
	h.s.SetExtensionActions(map[string][]string{"reports": {"reports.export", "reports.read"}})
	for _, c := range []struct {
		body, code, field, rule string
	}{
		{`{"rows":[{"allow":["deployments.read","quotas.read"],"tenant_id":1}]}`, extapi.ErrorWireInvalid, "rows.0.allow.1", extapi.RuleEnum},
		{`{"rows":[{"allow":["auth.sign_in"],"tenant_id":1}]}`, extapi.ErrorWireInvalid, "rows.0.allow.0", extapi.RuleEnum},
		{`{"rows":[{"tenant_id":1},{"allow":["deployments.read","nodes.read"],"tenant_id":2}]}`, extapi.ErrorWireInvalid, "rows.1.allow.1", extapi.RuleRelation},
		{`{"rows":[{"allow":["reports.delete"],"extension":"reports","tenant_id":1}]}`, extapi.ErrorWireInvalid, "rows.0.allow.0", extapi.RuleEnum},
		{`{"rows":[{"allow":["acme_backup.purge"],"extension":"acme_backup","tenant_id":1}]}`, extapi.ErrorWireInvalid, "rows.0.allow.0", extapi.RuleEnum},
		{`{"rows":[{"allow":["acme_ops.read"],"extension":"acme_ops","tenant_id":1}]}`, extapi.ErrorWireInvalid, "rows.0.extension", extapi.RuleEnum},
		{`{"rows":[{"tenant_id":0}]}`, extapi.ErrorStateRejected, "rows.0.tenant_id", extapi.RuleRange},
		// A row of an extension that declares no action, even an empty one.
		{`{"rows":[{"extension":"ghost","tenant_id":1}]}`, extapi.ErrorWireInvalid, "rows.0.extension", extapi.RuleEnum},
	} {
		_, w := h.try(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, c.body)
		if w == nil || w.Code != c.code || w.Params["field"] != c.field || w.Params["rule"] != c.rule || w.Reason != extapi.ReasonInvalidArgument {
			t.Errorf("%s = %+v, want %s %s at %s", c.body, w, c.code, c.rule, c.field)
		}
	}
	if h.s.ActionRestrictions() != nil || len(h.s.Held("gatekeeper")) != 0 {
		t.Fatal("a refused table took effect")
	}
	// The same names, each in its namespace, are accepted: a platform
	// action on the default tenant's row, a tenant action on another's,
	// the compiled extension's and the package's declared actions.
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, `{"rows":[{"allow":["nodes.read"],"tenant_id":1},`+
		`{"allow":["acme_backup.run"],"extension":"acme_backup","tenant_id":1},{"allow":["reports.read"],"extension":"reports","tenant_id":1},`+
		`{"allow":["deployments.read"],"tenant_id":2,"user_id":9}]}`)
	r := h.s.ActionRestrictions()
	if !r.AllowsExtension(1, 3, "reports", "reports.read") || r.AllowsExtension(1, 3, "reports", "reports.export") ||
		!r.AllowsExtension(1, 3, "acme_backup", "acme_backup.run") || r.AllowsExtension(1, 3, "acme_backup", "acme_backup.read") {
		t.Fatal("the extensions' rows were not applied")
	}
}

// Only a compiled module pushes action restrictions: a plugin is refused
// even with the permission approved, and a module only after declaring it.
func TestOnlyADeclaringModulePushesActionRestrictions(t *testing.T) {
	h := newHarness(t, openStore(t, ""), newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper, holdsOnly)).load().run()
	for _, p := range []Pusher{pusherOf(acmeOps, "push:"+extapi.KindActionRestrictions), holdsOnly.Pusher()} {
		_, w := h.try(p, extapi.KindActionRestrictions, 1, `{"rows":[{"tenant_id":1}]}`)
		if w == nil || w.Code != messages.ErrorPluginStateNotPermitted || w.Params["needs"] != "push:"+extapi.KindActionRestrictions {
			t.Fatalf("a push by %s = %+v", p.ID, w)
		}
	}
	if h.s.ActionRestrictions() != nil {
		t.Fatal("a refused push restricted")
	}
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, `{"rows":[{"tenant_id":1}]}`)
}

// The rows outlive the core: a restarted core enforces them from its
// first answer, before the module pushes again, as it does a down
// plugin's restrictions. A build without the module counts none of them,
// even with a plugin package of the module's id installed (ADR 0136
// decision 11.9).
func TestActionRestrictionsSurviveACoreRestart(t *testing.T) {
	dsn := durableDSN(t)
	h := newHarness(t, openStore(t, dsn), newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper)).load().run()
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, restrictMember7)
	h.stop()

	again := newHarness(t, openStore(t, dsn), newFakeClock("2026-12-01T01:00:00Z"), withModules(gatekeeper)).load()
	r := again.s.ActionRestrictions()
	if r == nil || r.Allows(1, 7, auth.ActionNodesUpdate) || !r.Allows(1, 7, auth.ActionNodesRead) || r.Allows(2, 9, auth.ActionDeploymentsCreate) {
		t.Fatal("after the restart the rows are not enforced")
	}
	if held := again.s.Held("gatekeeper"); len(held) != 1 || held[0].Generation != 1 {
		t.Fatalf("held after the restart = %+v", held)
	}

	plugin := newHarness(t, openStore(t, dsn), newFakeClock("2026-12-01T02:00:00Z"), func(c *Config) {
		c.Packages = append(slices.Clone(allPackages), Package{ID: gatekeeper.Name, Publisher: extapi.ProjectPublisher, Verified: true})
	}).load()
	if r := plugin.s.ActionRestrictions(); r != nil && !r.Allows(1, 7, auth.ActionNodesUpdate) {
		t.Fatal("a plugin of the module's id kept the module's restrictions")
	}
}

// A stored table that no longer decodes stops the core rather than drop a
// restriction.
func TestACorruptStoredActionRestrictionStopsTheCore(t *testing.T) {
	dsn := durableDSN(t)
	h := newHarness(t, openStore(t, dsn), newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper)).load().run()
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, `{"rows":[{"allow":["nodes.read"],"tenant_id":1}]}`)
	h.stop()
	st := openStore(t, dsn)
	if err := st.DB().Exec("UPDATE pstate_action_restriction SET allow = ? WHERE owner = 'gatekeeper'", `["nodes.read","deployments.read"]`).Error; err != nil {
		t.Fatal(err)
	}
	if err := newHarness(t, st, newFakeClock("2026-12-01T01:00:00Z"), withModules(gatekeeper)).s.Load(context.Background()); !errors.Is(err, ErrCorruptRestriction) {
		t.Fatalf("load over an unsorted stored set = %v, want ErrCorruptRestriction", err)
	}
}

// An administrator deletes one row by override; the owner's push that
// changes the row supersedes the override, one that leaves it does not; a
// clear releases the whole table.
func TestAnActionRestrictionIsOverriddenAndCleared(t *testing.T) {
	h := newHarness(t, openStore(t, ""), newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper, warden)).load().run()
	ctx := context.Background()
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1, restrictMember7)
	h.push(warden.Pusher(), extapi.KindActionRestrictions, 1, `{"rows":[{"allow":["deployments.read","usage.read"],"tenant_id":2,"user_id":9}]}`)

	o, err := h.s.Override(ctx, OverrideRequest{Owner: "gatekeeper", Kind: extapi.KindActionRestrictions, Entry: "1/7/", Action: OverrideDelete, Reason: "audit done", ByUser: 1})
	if err != nil {
		t.Fatal(err)
	}
	if r := h.s.ActionRestrictions(); !r.Allows(1, 7, auth.ActionNodesUpdate) || r.Allows(1, 7, auth.ActionDeploymentsCreate) {
		t.Fatal("the override did not release exactly account 7's row")
	}
	for _, req := range []OverrideRequest{
		{Owner: "gatekeeper", Kind: extapi.KindActionRestrictions, Entry: "1/8/", Action: OverrideDelete},
		{Owner: "gatekeeper", Kind: extapi.KindActionRestrictions, Entry: "1/0/", Action: OverrideLoosen, Value: i64(1)},
	} {
		var pe *messages.ProductError
		if _, err := h.s.Override(ctx, req); !errors.As(err, &pe) || pe.Code() != messages.ErrorPluginOverrideRejected {
			t.Fatalf("override %+v = %v", req, err)
		}
	}
	// A push that keeps account 7's row keeps the override; one that
	// changes it supersedes it.
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 2, `{"rows":[{"allow":["deployments.read","nodes.read"],"tenant_id":1},`+
		`{"allow":["deployments.create","deployments.read","nodes.read"],"tenant_id":1,"user_id":7}]}`)
	if len(h.s.Overrides()) != 1 {
		t.Fatal("a push that left the row superseded the override")
	}
	if r := h.s.ActionRestrictions(); r.Allows(1, 7, auth.ActionNodesUpdate) || !r.Allows(1, 7, auth.ActionNodesRead) {
		t.Fatal("with the override in force account 7 has the tenant's row alone")
	}
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 3, `{"rows":[{"allow":["deployments.read","nodes.read"],"tenant_id":1},`+
		`{"allow":["deployments.read"],"tenant_id":1,"user_id":7}]}`)
	if len(h.s.Overrides()) != 0 || h.s.ActionRestrictions().Allows(1, 7, auth.ActionNodesRead) {
		t.Fatal("the owner's new decision on the row did not replace the override")
	}
	if o.ID == 0 {
		t.Fatal("the override has no id")
	}

	if err := h.s.ClearTable(ctx, "gatekeeper", extapi.KindActionRestrictions); err != nil {
		t.Fatal(err)
	}
	if r := h.s.ActionRestrictions(); !r.Allows(1, 7, auth.ActionNodesDelete) || r.Allows(2, 9, auth.ActionDeploymentsCreate) {
		t.Fatal("the clear did not release exactly gatekeeper's table")
	}
}

// The uninstall preview counts the accounts whose own row loosens without
// the owner: a row no other owner has, or one another owner allows more
// in. A tenant's row binds accounts pushed state does not read, so it is
// not counted, and an unchanged row is not either. (A compiled module is
// never uninstalled; the preview is the one a package's uninstall shows.)
func TestTheUninstallPreviewCountsTheAccountsWhoseRowsLoosen(t *testing.T) {
	row := func(tenant, user uint64, allow ...string) extapi.ActionRestriction {
		return extapi.ActionRestriction{TenantID: tenant, UserID: user, Allow: allow}
	}
	with := &Combined{actionRows: map[string]extapi.ActionRestriction{
		"1/0/": row(1, 0, "deployments.read"),
		"1/7/": row(1, 7, "deployments.read"),
		"1/8/": row(1, 8, "nodes.read"),
		"2/9/": row(2, 9, "deployments.read"),
		// Account 7 again, in an extension's namespace: still one account.
		"1/7/reports": {TenantID: 1, UserID: 7, Extension: "reports", Allow: []string{"reports.read"}},
	}}
	without := &Combined{actionRows: map[string]extapi.ActionRestriction{
		"1/8/": row(1, 8, "nodes.read"),
		"2/9/": row(2, 9, "deployments.read", "usage.read"),
	}}
	var im Impact
	actionRestrictionsKind.impact(nil, with, without, &im)
	if im.UsersAffected != 2 {
		t.Fatalf("users affected = %d, want 2 (accounts 7 and 9, account 7 once for its two rows)", im.UsersAffected)
	}
	im = Impact{}
	actionRestrictionsKind.impact(nil, with, with, &im)
	if im.UsersAffected != 0 {
		t.Fatalf("an uninstall that changes nothing affects %d", im.UsersAffected)
	}
	// A default_member fallback row (UserID 0) is never counted in UsersAffected.
	withFallback := &Combined{actionRows: map[string]extapi.ActionRestriction{
		"2/default_member/": {TenantID: 2, DefaultMember: true, Allow: []string{"deployments.read"}},
	}}
	im = Impact{}
	actionRestrictionsKind.impact(nil, withFallback, &Combined{}, &im)
	if im.UsersAffected != 0 {
		t.Fatalf("default_member row affected %d users, want 0", im.UsersAffected)
	}
}

// Default-member fallback rows (ADR 0101 step 7):
//   - bind members (and UserID 0) without an account row from the same owner;
//   - never bind tenant admins;
//   - an explicit account row replaces that owner's fallback row, and an admin
//     override releasing the account row keeps it released (never falls back);
//   - another owner's fallback row still applies;
//   - overriding "<tenant>/default_member/<ext>" releases the fallback row;
//   - rows survive restart and persist the core marker monotonically;
//   - malformed combinations (user_id > 0 with default_member, or platform
//     action on non-default tenant fallback row) are refused whole.
func TestDefaultMemberActionRestrictionsLifecycle(t *testing.T) {
	dsn := durableDSN(t)
	st := openStore(t, dsn)
	h := newHarness(t, st, newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper, warden)).load().run()
	ctx := context.Background()

	// Invalid rows are refused whole.
	if _, w := h.try(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1,
		`{"rows":[{"allow":["deployments.read"],"default_member":true,"tenant_id":2,"user_id":7}]}`); w == nil || w.Code != extapi.ErrorStateRejected || w.Params["rule"] != extapi.RuleRelation {
		t.Fatalf("user_id>0 with default_member = %+v, want PLUGIN_STATE_REJECTED relation", w)
	}
	if _, w := h.try(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1,
		`{"rows":[{"allow":["nodes.read"],"default_member":true,"tenant_id":2}]}`); w == nil || w.Code != extapi.ErrorWireInvalid || w.Params["rule"] != extapi.RuleRelation {
		t.Fatalf("platform action on non-default tenant fallback = %+v, want PLUGIN_WIRE_INVALID relation", w)
	}

	// Push gatekeeper: tenant 2 hard row {read,create,update}, default_member {read}, account 7 {read,create}.
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1,
		`{"rows":[{"allow":["deployments.create","deployments.read","deployments.update"],"tenant_id":2},`+
			`{"allow":["deployments.read"],"default_member":true,"tenant_id":2},`+
			`{"allow":["deployments.create","deployments.read"],"tenant_id":2,"user_id":7}]}`)
	// Push warden: tenant 2 default_member {read,create,update} (no account row for 7).
	h.push(warden.Pusher(), extapi.KindActionRestrictions, 1,
		`{"rows":[{"allow":["deployments.create","deployments.read","deployments.update"],"default_member":true,"tenant_id":2}]}`)

	r := h.s.ActionRestrictions()
	// Member 8 (no account row): gatekeeper fallback {read} ∩ warden fallback {read,create,update} = {read}.
	if !r.AllowsForRole("user", 2, 8, auth.ActionDeploymentsRead) || r.AllowsForRole("user", 2, 8, auth.ActionDeploymentsCreate) {
		t.Fatal("member without account row not bound by default_member")
	}
	// Member 7 (account row in gatekeeper): gatekeeper account {read,create} ∩ warden fallback {read,create,update} = {read,create}.
	if !r.AllowsForRole("user", 2, 7, auth.ActionDeploymentsCreate) || r.AllowsForRole("user", 2, 7, auth.ActionDeploymentsUpdate) {
		t.Fatal("member with account row did not override owner's default_member")
	}
	// Tenant admin 8 (no account row): gatekeeper hard {read,create,update} ONLY (exempt from default_member).
	if !r.AllowsForRole(auth.RoleAdmin, 2, 8, auth.ActionDeploymentsUpdate) || r.AllowsForRole(auth.RoleAdmin, 2, 8, auth.ActionDeploymentsDelete) {
		t.Fatal("tenant admin not governed by hard row alone")
	}
	// Tenant admin 7: still bound by own account row {read,create}.
	if !r.AllowsForRole(auth.RoleAdmin, 2, 7, auth.ActionDeploymentsCreate) || r.AllowsForRole(auth.RoleAdmin, 2, 7, auth.ActionDeploymentsUpdate) {
		t.Fatal("tenant admin not bound by own account row")
	}

	// Overriding gatekeeper's account row for user 7 must NOT fall back to gatekeeper's default_member:
	// user 7 now gets gatekeeper.hard {read,create,update} ∩ warden.default_member {read,create,update}.
	if _, err := h.s.Override(ctx, OverrideRequest{
		Owner: "gatekeeper", Kind: extapi.KindActionRestrictions, Entry: "2/7/", Action: OverrideDelete, Reason: "loosen 7", ByUser: 1,
	}); err != nil {
		t.Fatal(err)
	}
	r = h.s.ActionRestrictions()
	if !r.AllowsForRole("user", 2, 7, auth.ActionDeploymentsUpdate) {
		t.Fatal("overriding account row wrongly fell back to default_member")
	}
	if r.AllowsForRole("user", 2, 8, auth.ActionDeploymentsCreate) {
		t.Fatal("overriding account 7 wrongly loosened member 8")
	}

	// Overriding gatekeeper's default_member row ("2/default_member/") releases it for member 8.
	if _, err := h.s.Override(ctx, OverrideRequest{
		Owner: "gatekeeper", Kind: extapi.KindActionRestrictions, Entry: "2/default_member/", Action: OverrideDelete, Reason: "loosen default", ByUser: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if r := h.s.ActionRestrictions(); !r.AllowsForRole("user", 2, 8, auth.ActionDeploymentsCreate) {
		t.Fatal("overriding default_member row did not loosen member 8")
	}

	// Core marker pstate.actions.restrictions.default_member was persisted.
	snap, err := st.LoadPushedState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundMarker := false
	for _, m := range snap.Markers {
		if m.Name == defaultMemberRestrictionMarker && m.Version == 1 {
			foundMarker = true
		}
	}
	if !foundMarker {
		t.Fatalf("missing %s marker in %+v", defaultMemberRestrictionMarker, snap.Markers)
	}

	// Survives restart with the marker intact and enforced before any new push.
	h.stop()
	again := newHarness(t, openStore(t, dsn), newFakeClock("2026-12-01T01:00:00Z"), withModules(gatekeeper, warden)).load()
	r = again.s.ActionRestrictions()
	if r == nil || !r.AllowsForRole("user", 2, 8, auth.ActionDeploymentsCreate) || r.AllowsForRole("user", 2, 8, auth.ActionDeploymentsDelete) {
		t.Fatal("after restart default_member state and overrides were not preserved")
	}

	// Raising the stored default_member marker to v2 causes pushstate.State.Load
	// to refuse startup with PLUGIN_STATE_TOO_NEW.
	if _, err := openStore(t, dsn).Store.WritePushedState(ctx, &pstate.Batch{
		Markers: []pstate.Marker{{Name: defaultMemberRestrictionMarker, Version: 2, WrittenBy: "v28.0.0"}},
	}); err != nil {
		t.Fatal(err)
	}
	err = newHarness(t, openStore(t, dsn), newFakeClock("2026-12-01T02:00:00Z"), withModules(gatekeeper, warden)).s.Load(ctx)
	if extapi.CodeOf(err) != extapi.ErrorStateTooNew {
		t.Fatalf("load with v2 default_member marker = %v, want %s", err, extapi.ErrorStateTooNew)
	}
}

// Neither a failed commit nor a stale push carrying a default_member row may
// persist pstate.actions.restrictions.default_member or set storedMarkers;
// a later non-default-member push must not inherit the failed push's marker,
// and a later non-stale default_member push must still persist it.
func TestDefaultMemberMarkerDoesNotLeakOnFailedOrStalePush(t *testing.T) {
	ctx := context.Background()
	st := openStore(t, "")
	h := newHarness(t, st, newFakeClock("2026-12-01T00:00:00Z"), withModules(gatekeeper)).load().run()

	hasStoredMarker := func() bool {
		snap, err := st.LoadPushedState(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range snap.Markers {
			if m.Name == defaultMemberRestrictionMarker {
				return true
			}
		}
		return false
	}
	inMemoryMarker := func() bool {
		h.s.mu.Lock()
		defer h.s.mu.Unlock()
		return h.s.storedMarkers[defaultMemberRestrictionMarker]
	}

	// 1. Failed commit of a default_member push must not persist or retry its marker.
	st.failTable.Store(&pstate.OwnerKind{Owner: "gatekeeper", Kind: extapi.KindActionRestrictions})
	if _, w := h.try(gatekeeper.Pusher(), extapi.KindActionRestrictions, 1,
		`{"rows":[{"allow":["deployments.read"],"default_member":true,"tenant_id":2}]}`); w == nil || w.Code != messages.ErrorPluginStateNotSaved {
		t.Fatalf("failed commit = %+v, want %s", w, messages.ErrorPluginStateNotSaved)
	}
	if hasStoredMarker() || inMemoryMarker() {
		t.Fatalf("failed commit leaked default_member marker: stored=%v mem=%v", hasStoredMarker(), inMemoryMarker())
	}
	// A subsequent plain (non-default-member) push commits cleanly without leaking the marker.
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 2,
		`{"rows":[{"allow":["deployments.read"],"tenant_id":2}]}`)
	if hasStoredMarker() || inMemoryMarker() {
		t.Fatalf("plain push after failed commit leaked default_member marker: stored=%v mem=%v", hasStoredMarker(), inMemoryMarker())
	}

	// 2. Stale push of a default_member row must not persist or record the marker.
	// Advance stored generation to 5 directly in the store with a non-default-member row.
	direct := pstate.TableWrite{
		Record:    pstate.Owner{Owner: "gatekeeper", Kind: extapi.KindActionRestrictions, Schema: 1, Generation: 5, Digest: "sha256:direct"},
		DeleteAll: true,
		Insert:    pstate.Rows{ActionRestrictions: []pstate.ActionRestriction{{Owner: "gatekeeper", TenantID: 2, Allow: pstate.ActionSet{"deployments.read"}}}},
	}
	if _, err := st.Store.WritePushedState(ctx, &pstate.Batch{Tables: []pstate.TableWrite{direct}}); err != nil {
		t.Fatal(err)
	}
	if _, w := h.try(gatekeeper.Pusher(), extapi.KindActionRestrictions, 3,
		`{"rows":[{"allow":["deployments.read"],"default_member":true,"tenant_id":2}]}`); w == nil || w.Code != messages.ErrorPluginStateStale {
		t.Fatalf("stale push = %+v, want %s", w, messages.ErrorPluginStateStale)
	}
	if hasStoredMarker() || inMemoryMarker() {
		t.Fatalf("stale push leaked default_member marker: stored=%v mem=%v", hasStoredMarker(), inMemoryMarker())
	}

	// 3. A subsequent non-stale default_member push does persist and record the marker.
	h.push(gatekeeper.Pusher(), extapi.KindActionRestrictions, 6,
		`{"rows":[{"allow":["deployments.read"],"default_member":true,"tenant_id":2}]}`)
	if !hasStoredMarker() || !inMemoryMarker() {
		t.Fatalf("applied default_member push missing marker: stored=%v mem=%v", hasStoredMarker(), inMemoryMarker())
	}
}
