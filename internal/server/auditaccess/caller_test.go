package auditaccess

import (
	"context"
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func wantProductCode(t *testing.T, what string, err error, code string) {
	t.Helper()
	var product *messages.ProductError
	if !errors.As(err, &product) || product.Code() != code {
		t.Errorf("%s = %v, want %s", what, err, code)
	}
}

func TestCallerChecks(t *testing.T) {
	// No caller in the context is refused before any action check.
	if _, err := CallerTenant(context.Background()); err == nil {
		t.Errorf("CallerTenant without caller succeeded")
	} else {
		wantProductCode(t, "CallerTenant without caller", err, messages.ErrorHostReadCallerRequired)
	}
	wantProductCode(t, "CheckPlatformCaller without caller", CheckPlatformCaller(context.Background()), messages.ErrorHostReadCallerRequired)

	// A member has no audit.read.
	member := auth.WithClaims(context.Background(), auth.Claims{UserID: 5, Role: "user", TenantID: 2})
	if _, err := CallerTenant(member); err == nil {
		t.Errorf("CallerTenant for a member succeeded")
	} else {
		wantProductCode(t, "CallerTenant for a member", err, messages.ErrorActionNotAllowed)
	}
	wantProductCode(t, "CheckPlatformCaller for a member", CheckPlatformCaller(member), messages.ErrorActionNotAllowed)

	// TenantID 0 maps to the default tenant, and an administrator of the
	// default tenant is a platform administrator.
	defaultZero := auth.WithClaims(context.Background(), auth.Claims{UserID: 1, Role: auth.RoleAdmin, TenantID: 0})
	if got, err := CallerTenant(defaultZero); err != nil || got != auth.DefaultTenantID {
		t.Errorf("CallerTenant(TenantID=0) = %d, %v; want %d, nil", got, err, auth.DefaultTenantID)
	}
	if err := CheckPlatformCaller(defaultZero); err != nil {
		t.Errorf("CheckPlatformCaller(TenantID=0) = %v, want nil", err)
	}

	// An administrator of another tenant reads its own tenant, not the platform.
	tenantAdmin := auth.WithClaims(context.Background(), auth.Claims{UserID: 7, Role: auth.RoleAdmin, TenantID: 2})
	if got, err := CallerTenant(tenantAdmin); err != nil || got != 2 {
		t.Errorf("CallerTenant(tenant 2 admin) = %d, %v; want 2, nil", got, err)
	}
	wantProductCode(t, "CheckPlatformCaller(tenant 2 admin)", CheckPlatformCaller(tenantAdmin), messages.ErrorActionNotAllowed)

	// ActionRestrictions that omit audit.read refuse a tenant administrator on
	// both CallerTenant and CheckPlatformCaller.
	narrowAccount := auth.NewActionRestrictions([]auth.RestrictionRow{
		{TenantID: 2, UserID: 7, Allow: []string{"deployments.read"}},
	})
	restricted := auth.WithClaims(context.Background(), auth.Claims{
		UserID: 7, Role: auth.RoleAdmin, TenantID: 2, Restrictions: narrowAccount,
	})
	if _, err := CallerTenant(restricted); err == nil {
		t.Errorf("CallerTenant with deployments.read-only restriction succeeded")
	} else {
		wantProductCode(t, "CallerTenant with account restriction", err, messages.ErrorActionNotAllowed)
	}
	wantProductCode(t, "CheckPlatformCaller with account restriction", CheckPlatformCaller(restricted), messages.ErrorActionNotAllowed)

	// A tenant-wide restriction that omits audit.read also refuses.
	narrowTenant := auth.NewActionRestrictions([]auth.RestrictionRow{
		{TenantID: 2, UserID: 0, Allow: []string{"deployments.read"}},
	})
	restrictedTenant := auth.WithClaims(context.Background(), auth.Claims{
		UserID: 7, Role: auth.RoleAdmin, TenantID: 2, Restrictions: narrowTenant,
	})
	if _, err := CallerTenant(restrictedTenant); err == nil {
		t.Errorf("CallerTenant with tenant restriction succeeded")
	} else {
		wantProductCode(t, "CallerTenant with tenant restriction", err, messages.ErrorActionNotAllowed)
	}
	wantProductCode(t, "CheckPlatformCaller with tenant restriction", CheckPlatformCaller(restrictedTenant), messages.ErrorActionNotAllowed)

	// Allowing audit.read in the restriction restores CallerTenant, while
	// CheckPlatformCaller still refuses a non-platform administrator.
	allowAudit := auth.NewActionRestrictions([]auth.RestrictionRow{
		{TenantID: 2, UserID: 7, Allow: []string{"audit.read"}},
	})
	allowed := auth.WithClaims(context.Background(), auth.Claims{
		UserID: 7, Role: auth.RoleAdmin, TenantID: 2, Restrictions: allowAudit,
	})
	if got, err := CallerTenant(allowed); err != nil || got != 2 {
		t.Errorf("CallerTenant with audit.read allowed = %d, %v; want 2, nil", got, err)
	}
	wantProductCode(t, "CheckPlatformCaller(tenant 2 admin with audit.read)", CheckPlatformCaller(allowed), messages.ErrorActionNotAllowed)
}
