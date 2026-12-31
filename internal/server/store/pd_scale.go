package store

import (
	"context"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// pdScaleRemovedMessage is what an instance drained by PUT /deployments/{id}/pd/scale says.
const pdScaleRemovedMessage = "pd scale removed"

// PDScalePatch is the atomic write performed by PUT /deployments/{id}/pd/scale
// (ADR 0159): conditional placement update, same-transaction draining with
// persisted start and deadline timestamps, optional timeline events, and audit.
type PDScalePatch struct {
	DeploymentID  uint
	From          string
	Placement     string
	NodeIDs       string
	NodeID        uint
	DrainUUIDs    []string
	DrainStarted  time.Time
	DrainDeadline time.Time
	Grows         bool
	Reservations  []PDGPUReservation
	Events        []EventRecord
}

// ScalePDDeployment updates a PD deployment's placement, marks the chosen
// shrinking instances draining with persisted deadlines, records timeline
// events, and appends the audit event in one transaction (ADR 0159). Any
// concurrent placement or instance-state change rolls the whole transaction
// back with ErrStateChanged.
func (s *Store) ScalePDDeployment(a Audit, patch PDScalePatch) error {
	prepared := s.prepareDeploymentEvents(patch.Events)
	return s.auditedTx(context.Background(), a, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if patch.Grows {
			if err := deploymentTenantRefusalTx(tx, patch.DeploymentID); err != nil {
				return err
			}
		}
		obj, objErr := deploymentAuditObjectTx(tx, patch.DeploymentID)
		q := acrossTenants(tx).db.Model(&Deployment{}).Where("id = ? AND placement = ?", patch.DeploymentID, patch.From)
		if len(patch.Reservations) > 0 {
			q = q.Where("desired_state = ?", string(DeployActive))
		} else {
			q = q.Where("desired_state <> ?", string(DeployDeleting))
		}
		tenant, res := updateReturningTenant[Deployment](q, map[string]any{
			"placement": patch.Placement,
			"node_ids":  patch.NodeIDs,
			"node_id":   patch.NodeID,
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return placementUnwritten(tx, patch.DeploymentID)
		}
		var startedPtr, deadlinePtr *time.Time
		now := time.Now().UTC()
		if !patch.DrainStarted.IsZero() {
			t := patch.DrainStarted.UTC()
			startedPtr = &t
			now = t
		}
		if !patch.DrainDeadline.IsZero() {
			t := patch.DrainDeadline.UTC()
			deadlinePtr = &t
		}
		drained, err := transitionInstancesWithDrain(tx, patch.DeploymentID, patch.DrainUUIDs, ReplicaFillingStates(), proto.InstDraining, pdScaleRemovedMessage, startedPtr, deadlinePtr)
		if err != nil {
			return err
		}
		if err := writePDGPUReservationsTx(tx, tenant, now, patch.Reservations); err != nil {
			return err
		}
		if err := writePreparedEvents(tx, tenant, patch.DeploymentID, prepared); err != nil {
			return err
		}
		if objErr != nil {
			return objErr
		}
		rec.afterCommit(func() {
			s.announceTransition(drained, proto.InstDraining, pdScaleRemovedMessage)
			s.publishDeployment(tenant, patch.DeploymentID, "replicas")
			s.observePreparedEvents(prepared)
		})
		return rec.ok(obj)
	})
}
