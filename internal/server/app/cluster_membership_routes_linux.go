//go:build linux && dqlite

package app

import (
	"context"
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/clustermembers"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// clusterMembershipService constructs the clustermembers.Service bound to this
// member's database node, admissions-with-windows reader, membership change,
// and revocation delivery confirmation.
func clusterMembershipService(st *store.Store, bundle *enrollmentBundle) *clustermembers.Service {
	node, ok := st.ClusterMembershipNode()
	if !ok || bundle == nil {
		return nil
	}
	clusterID := bundle.info.ClusterID
	admissions := func(ctx context.Context) ([]clustermembers.Admission, error) {
		rows, err := st.ClusterAdmissionsWithWindows(ctx, clusterID)
		if err != nil {
			return nil, err
		}
		out := make([]clustermembers.Admission, 0, len(rows))
		for _, row := range rows {
			out = append(out, clustermembers.Admission{
				KeyFingerprint:         row.KeyFingerprint,
				Address:                row.Address,
				MemberID:               uint64(row.MemberID),
				AdmittedAt:             row.AdmittedAt,
				ReadWindowEndsAt:       row.ReadWindowEndsAt,
				ReplacesKeyFingerprint: row.ReplacesKeyFingerprint,
				RevokedAt:              row.RevokedAt,
			})
		}
		return out, nil
	}
	return clustermembers.New(clusterID, node, admissions, newMembershipChangeOn(node, st, clusterID), revocationDelivery(st, bundle))
}

// clusterMembershipRoutes serves the member list, removal and replacement on
// the enrollment listener (docs/adr/0137 decision 6), through this member's
// database node and its one membership change. A store without a database
// node of its own serves none of them.
func clusterMembershipRoutes(st *store.Store, bundle *enrollmentBundle) api.ClusterMembership {
	svc := clusterMembershipService(st, bundle)
	if svc == nil {
		return nil
	}
	return svc
}

// clusterExpiredAddressReleaser adapts Service.ReleaseExpiredAtAddress to
// api.ClusterEnrollmentDeps so invitation claims release expired non-member
// admissions occupying the target address (ADR 0137 decision 19).
func clusterExpiredAddressReleaser(svc *clustermembers.Service) func(ctx context.Context, address string, now time.Time) error {
	if svc == nil {
		return nil
	}
	return func(ctx context.Context, address string, now time.Time) error {
		_, err := svc.ReleaseExpiredAtAddress(ctx, address, now)
		if errors.Is(err, clustermembers.ErrRevocationUndelivered) {
			return api.ErrClusterRevocationUndelivered
		}
		return err
	}
}
