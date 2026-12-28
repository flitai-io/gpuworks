package auth

import (
	"slices"
	"testing"
)

// The rows a test restricts with: in the default tenant every account may
// read deployments and nodes and update nodes, account 7 only read
// deployments and nodes, and in extension acme_reports only read; in
// tenant 2 account 9 may only read deployments.
func testRestrictions() *ActionRestrictions {
	return NewActionRestrictions([]RestrictionRow{
		{TenantID: DefaultTenantID, Allow: []string{"deployments.read", "nodes.read", "nodes.update"}},
		{TenantID: DefaultTenantID, UserID: 7, Allow: []string{"deployments.read", "nodes.read", "users.read"}},
		{TenantID: DefaultTenantID, UserID: 7, Extension: "acme_reports", Allow: []string{"acme_reports.read"}},
		{TenantID: 2, UserID: 9, Allow: []string{"deployments.read"}},
	})
}

// A key's rows narrow its namespace only: the tenant's row binds every
// account of the tenant, an account's row adds to it (the intersection),
// and an account or tenant without rows, or a namespace without one, keeps
// what the ceiling gives.
func TestRestrictionsIntersectTheTenantAndTheAccount(t *testing.T) {
	r := testRestrictions()
	for _, c := range []struct {
		tenant, user uint
		action       Action
		want         bool
	}{
		{DefaultTenantID, 3, ActionDeploymentsRead, true},
		{DefaultTenantID, 3, ActionNodesUpdate, true},
		{DefaultTenantID, 3, ActionDeploymentsCreate, false},
		{DefaultTenantID, 0, ActionNodesUpdate, true}, // no account: the tenant's row alone
		{DefaultTenantID, 0, ActionDeploymentsCreate, false},
		{DefaultTenantID, 7, ActionNodesRead, true},
		{DefaultTenantID, 7, ActionNodesUpdate, false}, // the tenant allows it, the account does not
		{DefaultTenantID, 7, ActionUsersRead, false},   // the account allows it, the tenant does not
		{2, 9, ActionDeploymentsRead, true},
		{2, 9, ActionDeploymentsCreate, false},
		{2, 10, ActionDeploymentsCreate, true}, // no row of tenant 2 binds account 10
		{3, 7, ActionDeploymentsCreate, true},  // account 7's rows are the default tenant's
	} {
		if got := r.Allows(c.tenant, c.user, c.action); got != c.want {
			t.Errorf("Allows(%d, %d, %s) = %t, want %t", c.tenant, c.user, c.action, got, c.want)
		}
	}
	for _, c := range []struct {
		user              uint
		extension, action string
		want              bool
	}{
		{7, "acme_reports", "acme_reports.read", true},
		{7, "acme_reports", "acme_reports.export", false},
		{7, "acme_backup", "acme_backup.run", true}, // no row of that namespace
		{3, "acme_reports", "acme_reports.export", true},
	} {
		if got := r.AllowsExtension(DefaultTenantID, c.user, c.extension, c.action); got != c.want {
			t.Errorf("AllowsExtension(%d, %s, %s) = %t, want %t", c.user, c.extension, c.action, got, c.want)
		}
	}
	var none *ActionRestrictions
	if !none.Allows(DefaultTenantID, 7, ActionNodesDelete) || !none.AllowsExtension(DefaultTenantID, 7, "acme_reports", "acme_reports.export") {
		t.Fatal("no restrictions refused an action")
	}
	if NewActionRestrictions(nil) != nil {
		t.Fatal("no rows compiled to restrictions")
	}
}

// Two rows of one key intersect, in either order; an empty set allows
// nothing of its namespace, and a core name this build does not know
// allows nothing rather than everything.
func TestRestrictionRowsOfOneKeyIntersect(t *testing.T) {
	a := []string{"deployments.read", "nodes.read"}
	b := []string{"nodes.read", "nodes.update"}
	for _, rows := range [][]RestrictionRow{
		{{TenantID: 1, UserID: 4, Allow: a}, {TenantID: 1, UserID: 4, Allow: b}},
		{{TenantID: 1, UserID: 4, Allow: b}, {TenantID: 1, UserID: 4, Allow: a}},
	} {
		r := NewActionRestrictions(rows)
		if !r.Allows(1, 4, ActionNodesRead) || r.Allows(1, 4, ActionDeploymentsRead) || r.Allows(1, 4, ActionNodesUpdate) {
			t.Fatalf("%v did not intersect", rows)
		}
	}
	ext := NewActionRestrictions([]RestrictionRow{
		{TenantID: 1, Extension: "acme_reports", Allow: []string{"acme_reports.read", "acme_reports.run"}},
		{TenantID: 1, Extension: "acme_reports", Allow: []string{"acme_reports.run"}},
	})
	if ext.AllowsExtension(1, 4, "acme_reports", "acme_reports.read") || !ext.AllowsExtension(1, 4, "acme_reports", "acme_reports.run") {
		t.Fatal("an extension's rows of one key did not intersect")
	}
	empty := NewActionRestrictions([]RestrictionRow{{TenantID: 1}, {TenantID: 1, Extension: "acme_reports"}})
	if empty.Allows(1, 4, ActionDeploymentsRead) || empty.AllowsExtension(1, 4, "acme_reports", "acme_reports.read") {
		t.Fatal("an empty set allowed an action")
	}
	unknown := NewActionRestrictions([]RestrictionRow{{TenantID: 1, Allow: []string{"quotas.read"}}})
	for _, act := range AllActions() {
		if unknown.Allows(1, 4, act) {
			t.Fatalf("a row naming only an unknown action allowed %s", act)
		}
	}
}

// Decide answers the ceiling first and the restrictions after: a member
// lacking the level still hears ADMINISTRATOR_REQUIRED, a restricted
// action is ACTION_NOT_ALLOWED, and platform administrators and the local
// administrator are never bound; a tenant administrator and members are,
// in the default tenant and in another.
func TestDecideAsksTheCeilingThenTheRestrictions(t *testing.T) {
	r := testRestrictions()
	for _, c := range []struct {
		name   string
		claims Claims
		action Action
		want   Ceiling
	}{
		{"member, allowed", Claims{UserID: 3, Role: "user", Restrictions: r}, ActionNodesUpdate, CeilingAllows},
		{"member, restricted", Claims{UserID: 3, Role: "user", Restrictions: r}, ActionDeploymentsCreate, CeilingActionNotAllowed},
		{"member, an administrator's action", Claims{UserID: 3, Role: "user", Restrictions: r}, ActionUsersManage, CeilingAdministratorRequired},
		{"member, by its own row", Claims{UserID: 7, Role: "user", Restrictions: r}, ActionNodesUpdate, CeilingActionNotAllowed},
		{"member, no restrictions", Claims{UserID: 7, Role: "user"}, ActionNodesUpdate, CeilingAllows},
		{"platform administrator", Claims{UserID: 7, Role: RoleAdmin, Restrictions: r}, ActionNodesDelete, CeilingAllows},
		{"platform administrator of tenant 1", Claims{UserID: 7, Role: RoleAdmin, TenantID: DefaultTenantID, Restrictions: r}, ActionUsersManage, CeilingAllows},
		{"local administrator", Claims{UserID: 7, Role: RoleAdmin, LocalAdmin: true, Restrictions: r}, ActionPluginsManage, CeilingAllows},
		{"tenant administrator, restricted", Claims{UserID: 9, Role: RoleAdmin, TenantID: 2, Restrictions: r}, ActionUsersManage, CeilingActionNotAllowed},
		{"tenant administrator, allowed", Claims{UserID: 9, Role: RoleAdmin, TenantID: 2, Restrictions: r}, ActionDeploymentsRead, CeilingAllows},
		{"tenant administrator, a platform action", Claims{UserID: 9, Role: RoleAdmin, TenantID: 2, Restrictions: r}, ActionNodesRead, CeilingActionNotAllowed},
		{"tenant member, unbound account", Claims{UserID: 10, Role: "user", TenantID: 2, Restrictions: r}, ActionDeploymentsCreate, CeilingAllows},
	} {
		if got := c.claims.Decide(c.action); got != c.want {
			t.Errorf("%s: Decide(%s) = %v, want %v", c.name, c.action, got, c.want)
		}
		if got := c.claims.May(c.action); got != (c.want == CeilingAllows) {
			t.Errorf("%s: May(%s) = %t", c.name, c.action, got)
		}
	}
	member := Claims{UserID: 7, Role: "user", Restrictions: r}
	if !member.MayExtension("acme_reports", "acme_reports.read") || member.MayExtension("acme_reports", "acme_reports.export") {
		t.Fatal("the member's extension row was not applied")
	}
	admin := Claims{UserID: 7, Role: RoleAdmin, Restrictions: r}
	if !admin.MayExtension("acme_reports", "acme_reports.export") {
		t.Fatal("a platform administrator was bound by an extension row")
	}
}

// The console's effective action set is every core action Decide allows,
// by name in ordinal order.
func TestActionsAreWhatDecideAllows(t *testing.T) {
	member := Claims{UserID: 7, Role: "user", Restrictions: testRestrictions()}
	if got := member.Actions(); !slices.Equal(got, []string{"deployments.read", "nodes.read"}) {
		t.Fatalf("restricted member's actions = %v", got)
	}
	admin := Claims{UserID: 7, Role: RoleAdmin, Restrictions: testRestrictions()}
	if got := admin.Actions(); len(got) != len(AllActions()) {
		t.Fatalf("platform administrator's actions = %d of %d", len(got), len(AllActions()))
	}
	free := Claims{UserID: 3, Role: "user"}
	for _, name := range free.Actions() {
		a, _ := ParseAction(name)
		if a.Level() != LevelMember {
			t.Fatalf("an unrestricted member's actions list %s", name)
		}
	}
}

// The check on every management request allocates nothing on the allow
// path, with rows in force for the caller's tenant and account (ADR 0101
// decision 6).
//
//	go test -tags tenantguard -run TestDecideAllocatesNothing ./internal/server/auth/
func TestDecideAllocatesNothing(t *testing.T) {
	r := testRestrictions()
	member := Claims{UserID: 7, Role: "user", Restrictions: r}
	tenantAdmin := Claims{UserID: 9, Role: RoleAdmin, TenantID: 2, Restrictions: r}
	admin := Claims{UserID: 1, Role: RoleAdmin, Restrictions: r}
	if n := testing.AllocsPerRun(200, func() {
		if member.Decide(ActionNodesRead) != CeilingAllows || tenantAdmin.Decide(ActionDeploymentsRead) != CeilingAllows ||
			admin.Decide(ActionNodesDelete) != CeilingAllows || !member.MayExtension("acme_reports", "acme_reports.read") {
			panic("refused")
		}
	}); n != 0 {
		t.Fatalf("the allow path allocates %v times", n)
	}
}

// ADR 0101 decisions 5 & 6 (2026-12-11 & 2026-12-12 amendments):
//   - default_member binds members (including UserID == 0) and never tenant admins;
//   - tenant hard rows bind both tenant admins and members;
//   - an owner's account row replaces that owner's default_member in that
//     namespace alone, while another owner's default_member still binds;
//   - releasing an owner's account row (admin override) loosens that owner's
//     contribution to the full set rather than falling back to default_member;
//   - role is evaluated at request time with zero allocations on the allow path.
func TestDefaultMemberFallbackPerOwnerAndRoleSemantics(t *testing.T) {
	r := NewActionRestrictions([]RestrictionRow{
		// Owner A: tenant hard row caps both admins and members to deployments.{read,create,update} + users.read;
		// default_member limits members to deployments.read only;
		// account 7 gets deployments.{read,create} (wider than fallback, still bounded by hard row);
		// account 8 has only an extension row (so core still falls back to A's default_member);
		// account 9 had an account row that an admin override released (must NOT fall back to A's default_member).
		{Owner: "a", TenantID: 2, Allow: []string{"deployments.create", "deployments.read", "deployments.update", "users.read"}},
		{Owner: "a", TenantID: 2, DefaultMember: true, Allow: []string{"deployments.read"}},
		{Owner: "a", TenantID: 2, DefaultMember: true, Extension: "acme_reports", Allow: []string{"acme_reports.read"}},
		{Owner: "a", TenantID: 2, UserID: 7, Allow: []string{"deployments.create", "deployments.read"}},
		{Owner: "a", TenantID: 2, UserID: 8, Extension: "acme_reports", Allow: []string{"acme_reports.export", "acme_reports.read"}},
		{Owner: "a", TenantID: 2, UserID: 9, Allow: []string{"deployments.read"}, Released: true},
		// Owner B: default_member limits members to deployments.{read,create,update}, no account rows.
		{Owner: "b", TenantID: 2, DefaultMember: true, Allow: []string{"deployments.create", "deployments.read", "deployments.update"}},
		// Owner C in tenant 3: ONLY a default_member row and a released account row for user 5.
		{Owner: "c", TenantID: 3, DefaultMember: true, Allow: []string{"deployments.read"}},
		{Owner: "c", TenantID: 3, UserID: 5, Allow: []string{"deployments.read"}, Released: true},
	})

	for _, c := range []struct {
		name   string
		claims Claims
		action Action
		want   Ceiling
	}{
		// Tenant 2 member without account row (user 10): bound by A.hard ∩ A.default_member ∩ B.default_member = {deployments.read}.
		{"member without account row, allowed", Claims{TenantID: 2, UserID: 10, Role: "user", Restrictions: r}, ActionDeploymentsRead, CeilingAllows},
		{"member without account row, blocked by default_member", Claims{TenantID: 2, UserID: 10, Role: "user", Restrictions: r}, ActionDeploymentsCreate, CeilingActionNotAllowed},
		// Member with UserID 0 IS bound by default_member.
		{"member user 0, allowed", Claims{TenantID: 2, UserID: 0, Role: "user", Restrictions: r}, ActionDeploymentsRead, CeilingAllows},
		{"member user 0, blocked by default_member", Claims{TenantID: 2, UserID: 0, Role: "user", Restrictions: r}, ActionDeploymentsCreate, CeilingActionNotAllowed},
		// Tenant 2 admin without account row (user 10 promoted to admin): bound by A.hard ONLY (never default_member!).
		{"tenant admin without account row, unaffected by default_member", Claims{TenantID: 2, UserID: 10, Role: RoleAdmin, Restrictions: r}, ActionDeploymentsUpdate, CeilingAllows},
		{"tenant admin without account row, allowed users.read by hard row", Claims{TenantID: 2, UserID: 10, Role: RoleAdmin, Restrictions: r}, ActionUsersRead, CeilingAllows},
		{"tenant admin without account row, blocked by hard row", Claims{TenantID: 2, UserID: 10, Role: RoleAdmin, Restrictions: r}, ActionDeploymentsDelete, CeilingActionNotAllowed},
		// Member 7: A uses account row {read,create}; B uses default_member {read,create,update}; intersection = {read,create}.
		{"member 7 overrides A fallback with account row", Claims{TenantID: 2, UserID: 7, Role: "user", Restrictions: r}, ActionDeploymentsCreate, CeilingAllows},
		{"member 7 still blocked on update", Claims{TenantID: 2, UserID: 7, Role: "user", Restrictions: r}, ActionDeploymentsUpdate, CeilingActionNotAllowed},
		// Tenant admin 7: A.hard ∩ A.account(7) = {read,create} (still bound by own account row!).
		{"tenant admin 7 still bound by own account row", Claims{TenantID: 2, UserID: 7, Role: RoleAdmin, Restrictions: r}, ActionDeploymentsUpdate, CeilingActionNotAllowed},
		{"tenant admin 7 allowed create", Claims{TenantID: 2, UserID: 7, Role: RoleAdmin, Restrictions: r}, ActionDeploymentsCreate, CeilingAllows},
		// Member 8: has account row ONLY in acme_reports, so core still falls back to A's default_member {deployments.read}.
		{"member 8 core still falls back", Claims{TenantID: 2, UserID: 8, Role: "user", Restrictions: r}, ActionDeploymentsCreate, CeilingActionNotAllowed},
		{"member 8 core read allowed", Claims{TenantID: 2, UserID: 8, Role: "user", Restrictions: r}, ActionDeploymentsRead, CeilingAllows},
		// Member 9: A's account row was released (overridden) -> A contributes A.hard {read,create,update} (NO fallback!), B contributes {read,create,update}.
		{"member 9 overridden account row does not fall back to A default_member", Claims{TenantID: 2, UserID: 9, Role: "user", Restrictions: r}, ActionDeploymentsUpdate, CeilingAllows},
		{"member 9 still bound by A hard row", Claims{TenantID: 2, UserID: 9, Role: "user", Restrictions: r}, ActionDeploymentsDelete, CeilingActionNotAllowed},
		// Tenant 3: member 5's released account row yields full set (shadows tenant 3's default_member); member 6 is still bound.
		{"tenant 3 member 5 released shadows default_member", Claims{TenantID: 3, UserID: 5, Role: "user", Restrictions: r}, ActionDeploymentsCreate, CeilingAllows},
		{"tenant 3 member 6 still bound by default_member", Claims{TenantID: 3, UserID: 6, Role: "user", Restrictions: r}, ActionDeploymentsCreate, CeilingActionNotAllowed},
		{"tenant 3 admin 6 unaffected by default_member", Claims{TenantID: 3, UserID: 6, Role: RoleAdmin, Restrictions: r}, ActionDeploymentsCreate, CeilingAllows},
	} {
		if got := c.claims.Decide(c.action); got != c.want {
			t.Errorf("%s: Decide(%s) = %v, want %v", c.name, c.action, got, c.want)
		}
	}

	// Extension namespace fallback vs account row vs admin exemption.
	m8 := Claims{TenantID: 2, UserID: 8, Role: "user", Restrictions: r}
	m10 := Claims{TenantID: 2, UserID: 10, Role: "user", Restrictions: r}
	a10 := Claims{TenantID: 2, UserID: 10, Role: RoleAdmin, Restrictions: r}
	if !m8.MayExtension("acme_reports", "acme_reports.export") {
		t.Fatal("member 8's extension account row did not override default_member")
	}
	if !m10.MayExtension("acme_reports", "acme_reports.read") || m10.MayExtension("acme_reports", "acme_reports.export") {
		t.Fatal("member 10 was not bound by extension default_member")
	}
	if !a10.MayExtension("acme_reports", "acme_reports.export") {
		t.Fatal("tenant admin 10 was bound by extension default_member")
	}

	// Zero allocations on the allow hot path with default_member rows active.
	m7 := Claims{TenantID: 2, UserID: 7, Role: "user", Restrictions: r}
	m0 := Claims{TenantID: 2, UserID: 0, Role: "user", Restrictions: r}
	m9 := Claims{TenantID: 2, UserID: 9, Role: "user", Restrictions: r}
	if n := testing.AllocsPerRun(200, func() {
		if m7.Decide(ActionDeploymentsCreate) != CeilingAllows ||
			m10.Decide(ActionDeploymentsRead) != CeilingAllows ||
			m0.Decide(ActionDeploymentsRead) != CeilingAllows ||
			m9.Decide(ActionDeploymentsUpdate) != CeilingAllows ||
			a10.Decide(ActionDeploymentsUpdate) != CeilingAllows ||
			!m8.MayExtension("acme_reports", "acme_reports.export") ||
			!a10.MayExtension("acme_reports", "acme_reports.export") {
			panic("refused")
		}
	}); n != 0 {
		t.Fatalf("allow path with default_member allocates %v times", n)
	}
}
