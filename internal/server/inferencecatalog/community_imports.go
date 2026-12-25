package inferencecatalog

import (
	"context"
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/store/marketstate"
)

// CommunityStore supplies the catalog references and tenant that own an import.
type CommunityStore interface {
	InTenant(store.TenantID) *store.TenantStore
	PruneCommunityStages(context.Context) error
	CommunityArtifact(context.Context, string, string, string) (*store.CommunityRelease, error)
	CommunityFileReferenced(string) (bool, error)
	ReferencedCatalogPackageDigests() ([]string, error)
}

// CommunityImports scopes both retries and publication to the verified tenant.
type CommunityImports struct {
	DB CommunityStore
}

type communityImportAuditKey struct{}

// WithCommunityImportAudit carries the request's audit context through the
// marketplace confirmation pipeline so the database commit records the event
// atomically in the same transaction.
func WithCommunityImportAudit(ctx context.Context, by store.Audit) context.Context {
	return context.WithValue(ctx, communityImportAuditKey{}, by)
}

func (c CommunityImports) Lookup(ctx context.Context, a marketstate.Attempt, now time.Time) (*marketstate.ImportResult, error) {
	res, err := c.DB.InTenant(store.TenantID(a.Tenant)).CommunityImportResult(ctx, a, now)
	if err == nil && res != nil {
		if by, ok := ctx.Value(communityImportAuditKey{}).(store.Audit); ok {
			by.Mark.NoteUnchanged()
		}
	}
	return res, err
}

func (c CommunityImports) Commit(ctx context.Context, g marketstate.ImportGuard, in store.VerifiedCommunitySpec, clock func() time.Time) (marketstate.ImportResult, error) {
	if by, ok := ctx.Value(communityImportAuditKey{}).(store.Audit); ok {
		return c.DB.InTenant(store.TenantID(g.Tenant)).CommitCommunityImportAudited(ctx, by, g, in, clock)
	}
	return c.DB.InTenant(store.TenantID(g.Tenant)).CommitCommunityImport(ctx, g, in, clock)
}

// SingleCommunitySpec projects one verified catalog entry into its storage shape.
func SingleCommunitySpec(catalog FlatCatalog) (store.VerifiedCommunitySpec, error) {
	models, err := ToFlatStoreModels(catalog)
	if err != nil {
		return store.VerifiedCommunitySpec{}, err
	}
	if len(models) != 1 || len(models[0].Specs) != 1 {
		return store.VerifiedCommunitySpec{}, errors.New("expected one community model with one spec")
	}
	return store.VerifiedCommunitySpec{Model: models[0]}, nil
}
