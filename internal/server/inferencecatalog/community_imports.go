package inferencecatalog

import (
	"context"
	"errors"
	"slices"
	"strings"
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

// OrderSingleDeployment puts the sole executable spec first. Package paths
// may put a draft before its parent. Whole-catalog validation checks for
// missing, duplicate and unrelated models before any rows are written.
func (catalog FlatCatalog) OrderSingleDeployment() error {
	primary := -1
	for i, m := range catalog.Models {
		if len(m.Specs) == 0 {
			if m.ReadmeEN != "" || m.ReadmeZHCN != "" {
				return errors.New("component must contain only model metadata")
			}
			continue
		}
		if primary != -1 || len(m.Specs) != 1 {
			return errors.New("expected one executable spec")
		}
		primary = i
	}
	if primary < 0 {
		return errors.New("missing executable spec")
	}
	models := catalog.Models
	models[0], models[primary] = models[primary], models[0]
	slices.SortFunc(models[1:], func(a, b InferenceModel) int { return strings.Compare(a.ModelID, b.ModelID) })
	return nil
}

// SingleCommunitySpec projects one verified catalog entry into its storage shape.
func SingleCommunitySpec(catalog FlatCatalog) (store.VerifiedCommunitySpec, error) {
	if err := catalog.OrderSingleDeployment(); err != nil {
		return store.VerifiedCommunitySpec{}, err
	}
	models, err := ToFlatStoreModels(catalog)
	if err != nil {
		return store.VerifiedCommunitySpec{}, err
	}
	return store.VerifiedCommunitySpec{Model: models[0], ComponentModels: models[1:]}, nil
}
