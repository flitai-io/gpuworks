package store

import (
	"context"

	"gorm.io/gorm"
)

// Holding a sleep is a fact of each instance (Instance.SleepHeld): an
// operator's or a schedule's sleep holds exactly the instances it orders, a
// wake lifts the hold of exactly the instances it wakes or leaves waiting
// for room, and a sleep the platform chose (the residency arbiter's) neither
// sets nor clears it. A deployment-wide sleep order (deployments.
// desired_sleep) is always held: only an operator or a schedule orders a
// whole deployment to sleep; the platform names the replicas it puts to
// sleep.

// WakesOnRequest says a request for the deployment wakes in, one of its
// sleepers, rather than being refused: the deployment can sleep, and in's
// sleep is the platform's choice rather than an operator's or a schedule's.
// The gateway, the residency arbiter, placement, batches and the playground
// all ask this one question, per sleeper; what they say of a whole
// deployment is derived from it (planning.RequestWakes).
func (d *Deployment) WakesOnRequest(in *Instance) bool {
	return d != nil && in != nil && d.Sleepable && !in.SleepHeld
}

// ReleaseSleepHolds lifts the hold of every held instance of the deployment
// without waking any, so a request now wakes them, and returns their uuids
// (none when none was held). A deployment-wide sleep order is withdrawn with
// it: that order is always held, and a replica started under it would start
// asleep and held again. The instances keep their own sleep intent, which is
// what the order wrote on them, so they stay asleep until a request or an
// operator wakes them.
func (s *Store) ReleaseSleepHolds(a Audit, depID uint) ([]string, error) {
	var released []string
	err := s.auditedTx(context.Background(), a, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		released = nil
		tenant, result := updateReturningTenant[Deployment](acrossTenants(tx).db.Model(&Deployment{}).Where("id = ? AND desired_sleep > 0", depID), map[string]any{"desired_sleep": 0})
		if result.Error != nil {
			return result.Error
		}
		clearedDep := result.RowsAffected > 0
		var held []Instance
		if err := acrossTenants(tx).db.Select("id", "uuid", "tenant_id").Where("deployment_id = ? AND sleep_held = ?", depID, true).Order("id").Find(&held).Error; err != nil {
			return err
		}
		if len(held) > 0 {
			ids := make([]uint, 0, len(held))
			for _, in := range held {
				ids = append(ids, in.ID)
				released = append(released, in.UUID)
				tenant = in.TenantID
			}
			if err := acrossTenants(tx).db.Model(&Instance{}).Where("id IN ?", ids).Update("sleep_held", false).Error; err != nil {
				return err
			}
		}
		rec.afterCommit(func() {
			for _, uuid := range released {
				s.publishOwned(tenant, "instance", uuid, "sleep-held")
			}
			s.publishDeployment(tenant, depID, "sleep")
		})
		if !clearedDep && len(held) == 0 {
			rec.unchanged()
			return nil
		}
		obj, err := deploymentAuditObjectTx(tx, depID)
		if err != nil {
			return err
		}
		return rec.ok(obj)
	})
	if err != nil {
		return nil, err
	}
	return released, nil
}
