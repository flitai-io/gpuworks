package store

import (
	"fmt"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
)

// PDGPUReservationPostReleaseHold is how long reserved cards stay held for the
// target PD role after all leaving instances that freed them have stopped
// (ADR 0159).
const PDGPUReservationPostReleaseHold = 10 * time.Minute

// Timeline event codes for PD GPU reservations (ADR 0159).
const (
	EventPDGPUReservationCreated  = "PD_GPU_RESERVATION_CREATED"
	EventPDGPUReservationReleased = "PD_GPU_RESERVATION_RELEASED"
)

// ErrCardReserved reports a launch or reservation targeting a GPU held by
// another PD role swap. It wraps ErrStateChanged so the controller re-plans
// cleanly on its next pass (mirroring ErrCardClaimed).
var ErrCardReserved = fmt.Errorf("%w: a PD role swap holds the card", ErrStateChanged)

// PDGPUReservation holds one whole GPU on a node for a target role of a PD
// deployment during a full-card swap until the new instance starts or the hold
// ends (ADR 0159). The unique index on (node_id, gpu_index) ensures at most
// one reservation owns a card at any instant.
//
// Ownership: tenant, from Deployment.
type PDGPUReservation struct {
	ID           uint       `gorm:"primaryKey"`
	DeploymentID uint       `gorm:"not null;index:idx_pd_gpu_res_dep_role"`
	Role         string     `gorm:"size:32;not null;index:idx_pd_gpu_res_dep_role"`
	NodeID       uint       `gorm:"not null;uniqueIndex:idx_pd_gpu_res_card"`
	GPUIndex     int        `gorm:"column:gpu_index;not null;uniqueIndex:idx_pd_gpu_res_card"`
	ExpiresAt    time.Time  `gorm:"not null;index:idx_pd_gpu_res_expires"`
	FreedAt      *time.Time // nil while leaving instances still hold cards; armed once when freed
	CreatedAt    time.Time  `gorm:"not null"`
}

// TableName pins the SQL table name (GORM would otherwise pluralize PDGPU as pdgpu_reservations).
func (PDGPUReservation) TableName() string { return "pd_gpu_reservations" }

// activePDGPUReservations is the cross-tenant query of unexpired PD GPU
// reservations: physical cards are shared across tenants (ADR 0099).
func activePDGPUReservations(db *gorm.DB, now time.Time) *gorm.DB {
	return acrossTenants(db).db.Model(&PDGPUReservation{}).Where("expires_at > ?", now.UTC())
}

// ActivePDGPUReservationsForNode returns unexpired PD GPU reservations on nodeID.
func (s *Store) ActivePDGPUReservationsForNode(nodeID uint) ([]PDGPUReservation, error) {
	var rows []PDGPUReservation
	err := activePDGPUReservations(s.reader(), time.Now().UTC()).Where("node_id = ?", nodeID).Find(&rows).Error
	return rows, err
}

// ActivePDGPUReservationsByNode returns all unexpired PD GPU reservations
// grouped by node ID in one read of the expiry index.
func (s *Store) ActivePDGPUReservationsByNode() (map[uint][]PDGPUReservation, error) {
	var rows []PDGPUReservation
	if err := activePDGPUReservations(s.reader(), time.Now().UTC()).Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make(map[uint][]PDGPUReservation)
	for _, r := range rows {
		out[r.NodeID] = append(out[r.NodeID], r)
	}
	return out, nil
}

// PDGPUReservationsForDeployment returns every PD GPU reservation row belonging
// to depID (including rows that have just reached ExpiresAt so the controller
// can release them with an explicit event).
func (s *Store) PDGPUReservationsForDeployment(depID uint) ([]PDGPUReservation, error) {
	var rows []PDGPUReservation
	err := acrossTenants(s.reader()).db.Where("deployment_id = ?", depID).Order("node_id, gpu_index").Find(&rows).Error
	return rows, err
}

// HasActivePDGPUReservation reports whether (depID, role) holds an unexpired
// GPU reservation on nodeID at now (used by controller autoPlaceUnit so a unit
// with a reservation is not automatically moved away, ADR 0159).
func (s *Store) HasActivePDGPUReservation(depID uint, role string, nodeID uint, now time.Time) bool {
	var count int64
	if err := activePDGPUReservations(s.reader(), now).
		Where("deployment_id = ? AND role = ? AND node_id = ?", depID, role, nodeID).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// ArmPDGPUReservationsFreed marks reservations for (depID, role, nodeID) whose
// freed_at is still NULL as freed at now and tightens their expiry to
// min(expires_at, now+hold). Conditional on freed_at IS NULL so it fires at
// most once and survives restarts/failovers (ADR 0159).
func (s *Store) ArmPDGPUReservationsFreed(depID uint, role string, nodeID uint, now time.Time, hold time.Duration) (int64, error) {
	now = now.UTC()
	nextExpiry := now.Add(hold)
	res := acrossTenants(s.db).db.Model(&PDGPUReservation{}).
		Where("deployment_id = ? AND role = ? AND node_id = ? AND freed_at IS NULL AND expires_at > ?", depID, role, nodeID, now).
		Updates(map[string]any{
			"freed_at":   now,
			"expires_at": gorm.Expr("CASE WHEN expires_at < ? THEN expires_at ELSE ? END", nextExpiry, nextExpiry),
		})
	return res.RowsAffected, res.Error
}

// ReleasePDGPUReservations deletes reservations for depID (optionally filtered
// by role and/or nodeID) and records EventPDGPUReservationReleased on the
// deployment timeline in the same transaction when at least one row was
// released.
func (s *Store) ReleasePDGPUReservations(depID uint, role string, nodeID uint, reason string) (int64, error) {
	var (
		deleted  int64
		prepared []preparedEvent
	)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		q := acrossTenants(tx).db.Where("deployment_id = ?", depID)
		if role != "" {
			q = q.Where("role = ?", role)
		}
		if nodeID != 0 {
			q = q.Where("node_id = ?", nodeID)
		}
		var rows []PDGPUReservation
		if err := q.Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		ids := make([]uint, len(rows))
		byRole := map[string]int{}
		for i, r := range rows {
			ids[i] = r.ID
			byRole[r.Role]++
		}
		res := acrossTenants(tx).db.Where("id IN ?", ids).Delete(&PDGPUReservation{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected
		if deleted > 0 {
			if tenant, err := deploymentTenant(tx, depID); err == nil && tenant > 0 {
				var recs []EventRecord
				for r, n := range byRole {
					recs = append(recs, EventRecord{
						Kind: EventKindLifecycle,
						Code: EventPDGPUReservationReleased,
						Params: map[string]any{
							"role":   r,
							"count":  n,
							"reason": reason,
						},
					})
				}
				prepared = s.prepareDeploymentEvents(recs)
				if err := writePreparedEvents(tx, tenant, depID, prepared); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.observePreparedEvents(prepared)
	return deleted, nil
}

// SweepExpiredPDGPUReservations deletes all reservations whose expires_at <= now
// and emits EventPDGPUReservationReleased{reason: "expired"} for each affected
// deployment and role in the same transaction.
func (s *Store) SweepExpiredPDGPUReservations(now time.Time) (int64, error) {
	now = now.UTC()
	type depRole struct {
		depID uint
		role  string
	}
	var (
		deleted     int64
		allPrepared []preparedEvent
	)
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rows []PDGPUReservation
		if err := acrossTenants(tx).db.Where("expires_at <= ?", now).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		counts := map[depRole]int{}
		tenants := map[uint]TenantID{}
		ids := make([]uint, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
			counts[depRole{r.DeploymentID, r.Role}]++
			if _, ok := tenants[r.DeploymentID]; !ok {
				if t, err := deploymentTenant(tx, r.DeploymentID); err == nil {
					tenants[r.DeploymentID] = t
				}
			}
		}
		res := acrossTenants(tx).db.Where("id IN ?", ids).Delete(&PDGPUReservation{})
		if res.Error != nil {
			return res.Error
		}
		deleted = res.RowsAffected
		if deleted > 0 {
			for dr, n := range counts {
				if t := tenants[dr.depID]; t > 0 {
					prep := s.prepareDeploymentEvents([]EventRecord{{
						Kind: EventKindLifecycle,
						Code: EventPDGPUReservationReleased,
						Params: map[string]any{
							"role":   dr.role,
							"count":  n,
							"reason": "expired",
						},
					}})
					if err := writePreparedEvents(tx, t, dr.depID, prep); err != nil {
						return err
					}
					allPrepared = append(allPrepared, prep...)
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.observePreparedEvents(allPrepared)
	return deleted, nil
}

// claimReservedCards runs inside createInstance's transaction (ADR 0159):
//   - If any card in i.GPUIndexes is actively reserved for a different
//     (deployment_id, role), it refuses the insert with ErrCardReserved.
//   - Any active reservation belonging to (i.DeploymentID, i.Role) on those
//     cards is atomically deleted in the same transaction so the card moves
//     directly from reserved to owned with zero gap.
func claimReservedCards(tx *gorm.DB, i *Instance) error {
	indexes := storedIndexes(i.GPUIndexes)
	if len(indexes) == 0 || !proto.InstanceClaimsCards(i.State, i.Phase) {
		return nil
	}
	now := time.Now().UTC()
	var rows []PDGPUReservation
	if err := activePDGPUReservations(tx, now).
		Where("node_id = ? AND gpu_index IN ?", i.NodeID, indexes).
		Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	var ownIDs []uint
	for _, r := range rows {
		if r.DeploymentID != i.DeploymentID || r.Role != i.Role {
			return ErrCardReserved
		}
		ownIDs = append(ownIDs, r.ID)
	}
	return acrossTenants(tx).db.Where("id IN ?", ownIDs).Delete(&PDGPUReservation{}).Error
}

// writePDGPUReservationsTx purges expired reservations on the target cards and
// inserts rows in tx under tenant. A unique-index conflict on (node_id, gpu_index)
// returns ErrCardReserved so concurrent swaps never double-reserve a card.
func writePDGPUReservationsTx(tx *gorm.DB, tenant TenantID, now time.Time, rows []PDGPUReservation) error {
	if len(rows) == 0 {
		return nil
	}
	now = now.UTC()
	for i := range rows {
		r := &rows[i]
		if r.CreatedAt.IsZero() {
			r.CreatedAt = now
		}
		if err := acrossTenants(tx).db.Where("node_id = ? AND gpu_index = ? AND expires_at <= ?", r.NodeID, r.GPUIndex, now).
			Delete(&PDGPUReservation{}).Error; err != nil {
			return err
		}
	}
	if err := markTenant(tx, tenant).Create(&rows).Error; err != nil {
		if isUniqueConstraint(err) {
			return ErrCardReserved
		}
		return err
	}
	return nil
}

// activeReservedCardsTx reads active PD GPU reservations on scoped nodes for
// compute-container card claiming (takenCards in card_claims.go).
func activeReservedCardsTx(tx *gorm.DB, scope func(*gorm.DB) *gorm.DB, now time.Time) ([]PDGPUReservation, error) {
	var rows []PDGPUReservation
	err := activePDGPUReservations(tx, now).Scopes(scope).Find(&rows).Error
	return rows, err
}
