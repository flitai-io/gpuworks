package auth

import "testing"

func TestRequiresPrivilegedMFA(t *testing.T) {
	defaultAdmin := Claims{UserID: 1, Role: "admin", TenantID: DefaultTenantID, LocalAdmin: true}
	if !RequiresPrivilegedMFA(defaultAdmin) {
		t.Fatal("default-tenant admin must require privileged MFA")
	}

	defaultMember := Claims{UserID: 2, Role: "user", TenantID: DefaultTenantID}
	if RequiresPrivilegedMFA(defaultMember) {
		t.Fatal("default-tenant member without nodes.terminal/nodes.access must not require privileged MFA")
	}

	nonDefaultTenantAdmin := Claims{UserID: 3, Role: "admin", TenantID: 2}
	if RequiresPrivilegedMFA(nonDefaultTenantAdmin) {
		t.Fatal("non-default tenant admin cannot hold platform-scoped nodes.terminal/nodes.access")
	}

	// Under ADR 0101 decision 5, platform administrators are never restricted
	// by ActionRestrictions (even without local_admin), so they continue to
	// hold nodes.terminal/nodes.access and remain subject to privileged MFA.
	restricted := NewActionRestrictions([]RestrictionRow{
		{Owner: "rbac", TenantID: DefaultTenantID, UserID: 4, Allow: []string{string(ActionNodesRead)}},
		{Owner: "rbac", TenantID: DefaultTenantID, UserID: 5, Allow: []string{string(ActionNodesRead)}},
	})
	nonLocalRestricted := Claims{UserID: 4, Role: "admin", TenantID: DefaultTenantID, Restrictions: restricted}
	if !RequiresPrivilegedMFA(nonLocalRestricted) {
		t.Fatal("platform admin cannot be exempted by ActionRestrictions (ADR 0101 decision 5)")
	}
	localRestricted := Claims{UserID: 5, Role: "admin", TenantID: DefaultTenantID, LocalAdmin: true, Restrictions: restricted}
	if !RequiresPrivilegedMFA(localRestricted) {
		t.Fatal("local admin retains break-glass floor and must still require privileged MFA")
	}
}
