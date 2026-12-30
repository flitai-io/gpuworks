package analytics

import (
	"cmp"
	"context"
	"slices"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// gpuTimeAccounts is the metered card time over a span by owner account, the
// most first: the rolled-up days, and the hours of the days not rolled up.
func (s *Service) gpuTimeAccounts(ctx context.Context, sp *span, deploymentID uint) ([]dto.GPUTimeAccount, error) {
	sums, err := s.accountCardTime(ctx, sp, deploymentID)
	if err != nil {
		return nil, err
	}
	type account struct {
		tenant store.TenantID
		user   uint
	}
	rows := map[account]*dto.GPUTimeAccount{}
	var tenants []store.TenantID
	var users []uint
	for _, c := range sums {
		k := account{c.TenantID, c.OwnerAccountID}
		row := rows[k]
		if row == nil {
			row = &dto.GPUTimeAccount{TenantID: uint(k.tenant), UserID: k.user}
			rows[k] = row
			tenants, users = append(tenants, k.tenant), append(users, k.user)
		}
		hours := float64(c.CardMS) / float64(hourMS)
		if c.ComputeContainers {
			row.ComputeContainerGPUHours += hours
		} else {
			row.DeploymentGPUHours += hours
		}
		row.GPUHours += hours
		row.WholeGPUHours += float64(c.WholeCardSeconds) / 3600
	}
	tenantNames, err := s.Store.TenantNames(tenants)
	if err != nil {
		return nil, err
	}
	userNames, err := s.Store.UserNamesAcrossTenants(users)
	if err != nil {
		return nil, err
	}
	out := make([]dto.GPUTimeAccount, 0, len(rows))
	for k, row := range rows {
		name, known := userNames[k.user]
		row.TenantName, row.UserName, row.UserDeleted = tenantNames[k.tenant], name, k.user != 0 && !known
		out = append(out, *row)
	}
	slices.SortFunc(out, func(a, b dto.GPUTimeAccount) int {
		return cmp.Or(cmp.Compare(b.GPUHours, a.GPUHours), cmp.Compare(a.TenantID, b.TenantID), cmp.Compare(a.UserID, b.UserID))
	})
	return out, nil
}

func (s *Service) accountCardTime(ctx context.Context, sp *span, deploymentID uint) ([]store.CardTimeAccount, error) {
	if !sp.daily {
		return s.Store.CardTimeByAccountAcrossTenants(ctx, sp.fromMS, sp.toMS, deploymentID)
	}
	out, err := s.Store.CardTimeDayByAccountAcrossTenants(ctx, int32(sp.days[0]), int32(sp.lastDay()), deploymentID)
	if err != nil {
		return nil, err
	}
	days, err := s.usageUnrolled(ctx, sp)
	if err != nil {
		return nil, err
	}
	for _, d := range days {
		from, to := sp.hoursOf(d)
		hours, err := s.Store.CardTimeByAccountAcrossTenants(ctx, from, to, deploymentID)
		if err != nil {
			return nil, err
		}
		out = append(out, hours...)
	}
	return out, nil
}
