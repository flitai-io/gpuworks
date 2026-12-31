package store

import (
	"errors"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// Run with the tag that compiles the dynamic check in, as make test does:
//
//	CGO_ENABLED=0 go test -tags tenantguard -run 'TestTenantAPIKeys' ./internal/server/store/

// API keys are tenant data (ADR 0099 decision 1): a key is made in its
// owner's tenant, a tenant lists, scopes, binds and revokes only its own
// keys, a key of another tenant reads as missing by its prefix, and a grant
// may name only a deployment of the key's tenant.
func TestTenantAPIKeysStayInTheirTenant(t *testing.T) {
	st, first, second, mine, theirs := twoTenantDeployments(t)
	dora, err := first.UserByID(mine.OwnerAccountID)
	if err != nil {
		t.Fatal(err)
	}
	carol, err := second.UserByID(theirs.OwnerAccountID)
	if err != nil {
		t.Fatal(err)
	}
	doraKey, err := first.CreateScopedAPIKey(SystemAudit(AuditSourceSeed, "tests.prepare"), "dora-ci", dora.ID, APIKeyScope{Restricted: true, DeploymentIDs: []uint{mine.ID}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	carolKey, err := second.CreateAPIKey(SystemAudit(AuditSourceSeed, "tests.prepare"), "carol-ci", carol.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A grant of the other tenant's deployment is an unknown deployment.
	var unknown *UnknownDeploymentsError
	if _, err := second.CreateScopedAPIKey(SystemAudit(AuditSourceSeed, "tests.prepare"), "carol-reach", carol.ID, APIKeyScope{Restricted: true, DeploymentIDs: []uint{mine.ID}}, nil); !errors.As(err, &unknown) || len(unknown.IDs) != 1 || unknown.IDs[0] != mine.ID {
		t.Fatalf("a key of tenant 2 granted tenant 1's deployment = %v, want UnknownDeploymentsError naming it", err)
	}
	if err := second.SetAPIKeyScope(SystemAudit(AuditSourceSeed, "tests.prepare"), auth.PrefixOf(carolKey), APIKeyScope{Restricted: true, DeploymentIDs: []uint{mine.ID}}); !errors.As(err, &unknown) {
		t.Fatalf("scoping tenant 2's key to tenant 1's deployment = %v, want UnknownDeploymentsError", err)
	}
	if err := second.SetAPIKeyScope(SystemAudit(AuditSourceSeed, "tests.prepare"), auth.PrefixOf(carolKey), APIKeyScope{Restricted: true, DeploymentIDs: []uint{theirs.ID}}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		h          *TenantStore
		own, other string
		grant      uint
	}{{first, doraKey, carolKey, mine.ID}, {second, carolKey, doraKey, theirs.ID}} {
		keys, err := c.h.ListAPIKeys()
		if err != nil || len(keys) != 1 || keys[0].Prefix != auth.PrefixOf(c.own) || keys[0].TenantID != c.h.Tenant() {
			t.Fatalf("tenant %d lists %+v (%v), want only its key", c.h.Tenant(), keys, err)
		}
		grants, err := c.h.APIKeyGrants()
		if err != nil || len(grants) != 1 || len(grants[keys[0].ID]) != 1 || grants[keys[0].ID][0].DeploymentID != c.grant {
			t.Fatalf("tenant %d grants = %+v (%v), want its key's one grant of %d", c.h.Tenant(), grants, err, c.grant)
		}
		key, err := c.h.APIKeyByPrefix(auth.PrefixOf(c.own))
		if err != nil || key.ID != keys[0].ID || key.Hash != "" || !key.Restricted {
			t.Fatalf("tenant %d: missing or unsafe key metadata: %v", c.h.Tenant(), err)
		}
		other := auth.PrefixOf(c.other)
		if _, err := c.h.APIKeyByPrefix(other); !errors.Is(err, ErrNotFound) {
			t.Fatalf("tenant %d reads the other tenant's key: %v", c.h.Tenant(), err)
		}
		if _, err := c.h.APIKeyOwner(other); !errors.Is(err, ErrNotFound) {
			t.Fatalf("tenant %d reads the other tenant's key's owner: %v", c.h.Tenant(), err)
		}
		if err := c.h.SetAPIKeyScope(SystemAudit(AuditSourceSeed, "tests.prepare"), other, APIKeyScope{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("tenant %d scopes the other tenant's key: %v", c.h.Tenant(), err)
		}
		if err := c.h.SetAPIKeyPriority(SystemAudit(AuditSourceSeed, "tests.prepare"), other, APIKeyPriority{}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("tenant %d binds the other tenant's key: %v", c.h.Tenant(), err)
		}
		if err := c.h.RevokeAPIKey(SystemAudit(AuditSourceSeed, "tests.prepare"), other); !errors.Is(err, ErrNotFound) {
			t.Fatalf("tenant %d revokes the other tenant's key: %v", c.h.Tenant(), err)
		}
	}
	// Each key still resolves, in its own tenant, with its own scope.
	for _, c := range []struct {
		key    string
		tenant TenantID
		dep    uint
	}{{doraKey, DefaultTenantID, mine.ID}, {carolKey, 2, theirs.ID}} {
		identity, err := st.ResolveAPIKey(c.key)
		if err != nil || TenantID(identity.TenantID) != c.tenant || !identity.Restricted || !identity.Allows(c.dep) || len(identity.Deployments) != 1 {
			t.Fatalf("key of tenant %d resolved to %+v (%v)", c.tenant, identity, err)
		}
		byID, err := st.APIKeyScopeByID(identity.KeyID)
		if err != nil || TenantID(byID.TenantID) != c.tenant || !byID.Allows(c.dep) {
			t.Fatalf("key of tenant %d by id = %+v (%v)", c.tenant, byID, err)
		}
	}
	// Revoking every key of tenant 2's account leaves tenant 1's.
	if _, n, err := second.RevokeUserAPIKeys(SystemAudit(AuditSourceSeed, "tests.prepare"), carol.ID); err != nil || n != 1 {
		t.Fatalf("revoking carol's keys = %d, %v", n, err)
	}
	if _, err := st.ResolveAPIKey(carolKey); !errors.Is(err, ErrInvalidAPIKey) {
		t.Fatalf("tenant 2's revoked key = %v", err)
	}
	if _, err := st.ResolveAPIKey(doraKey); err != nil {
		t.Fatalf("tenant 1's key after tenant 2's were revoked = %v", err)
	}
	all, err := st.ListAPIKeysAcrossTenants()
	if err != nil || len(all) != 2 {
		t.Fatalf("keys across tenants = %+v (%v), want both", all, err)
	}
}

func TestTenantAPIKeysFilterGrants(t *testing.T) {
	st := openAPIKeyStore(t)
	in := st.InTenant(DefaultTenantID)
	dep := scopeTestDeployment(t, st, "shared")
	var target APIKey
	for _, name := range []string{"other", "target"} {
		full, err := in.CreateScopedAPIKey(SystemAudit(AuditSourceSeed, "tests.prepare"), name, 0,
			APIKeyScope{Restricted: true, DeploymentIDs: []uint{dep}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		target, err = in.APIKeyByPrefix(auth.PrefixOf(full))
		if err != nil {
			t.Fatal(err)
		}
	}
	grants, err := in.APIKeyGrants(target.ID)
	if err != nil || len(grants) != 1 || len(grants[target.ID]) != 1 || grants[target.ID][0].DeploymentID != dep {
		t.Fatalf("want only the target key's grant: %v, %v", grants, err)
	}
}
