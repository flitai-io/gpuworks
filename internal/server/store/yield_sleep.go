package store

import (
	"context"

	"gorm.io/gorm"
)

// YieldSleep is a sleep order on the instances of one occupant, with the
// timeline entry written in the same transaction. A yielding wake requires
// all of its occupants to give way.
type YieldSleep struct {
	TenantID       TenantID
	DeploymentID   uint
	DeploymentName string
	Instances      []string
	Level          int
	Mode           string
	Held           bool
	Event          EventRecord
	// Audit, when non-zero, records an audit event for this occupant in the
	// same transaction (used by automation residency yields).
	Audit Audit
}

// OrderYieldSleeps writes the sleep orders and timeline entries of one
// yielding wake atomically. On refusal it returns the index of the occupant
// that could not sleep.
func (s *Store) OrderYieldSleeps(orders []YieldSleep) (int, error) {
	prepared := make([][]preparedEvent, len(orders))
	for i, order := range orders {
		prepared[i] = s.prepareDeploymentEvents([]EventRecord{order.Event})
	}
	var audit Audit
	for _, order := range orders {
		if order.Audit.Action != "" {
			audit = order.Audit
			break
		}
	}
	tenants := make([]TenantID, len(orders))
	index := 0
	run := func(tx *gorm.DB, rec *auditTx) error {
		var objs []AuditObject
		for i, order := range orders {
			index = i
			var err error
			if tenants[i], err = orderInstancesSleep(tx, order.DeploymentID, order.Instances, order.Level, order.Mode, order.Held, true); err != nil {
				return err
			}
			if err := writePreparedEvents(tx, order.TenantID, order.DeploymentID, prepared[i]); err != nil {
				return err
			}
			if order.Audit.Action != "" {
				objs = append(objs, DeploymentAuditObject(&Deployment{ID: order.DeploymentID, TenantID: order.TenantID, Name: order.DeploymentName}))
			}
		}
		if rec != nil {
			rec.afterCommit(func() {
				for i, order := range orders {
					s.publishInstancesSleep(tenants[i], order.DeploymentID, order.Instances)
					s.observePreparedEvents(prepared[i])
				}
			})
			if len(objs) > 0 {
				return rec.ok(objs...)
			}
		}
		return nil
	}
	if audit.Action != "" {
		if err := s.auditedTx(context.Background(), audit, txOn(s.db), run); err != nil {
			return index, err
		}
		return 0, nil
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error { return run(tx, nil) }); err != nil {
		return index, err
	}
	for i, order := range orders {
		s.publishInstancesSleep(tenants[i], order.DeploymentID, order.Instances)
		s.observePreparedEvents(prepared[i])
	}
	return 0, nil
}
