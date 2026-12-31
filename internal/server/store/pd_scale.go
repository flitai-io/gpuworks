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
		tenant, err := setDeploymentPlacement(tx, patch.DeploymentID, patch.From, patch.Placement, patch.NodeIDs, patch.NodeID)
		if err != nil {
			return err
		}
		started := patch.DrainStarted.UTC()
		deadline := patch.DrainDeadline.UTC()
		drained, err := transitionInstancesWithDrain(tx, patch.DeploymentID, patch.DrainUUIDs, ReplicaFillingStates(), proto.InstDraining, pdScaleRemovedMessage, &started, &deadline)
		if err != nil {
			return err
		}
		if err := writePDGPUReservationsTx(tx, tenant, started, patch.Reservations); err != nil {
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
