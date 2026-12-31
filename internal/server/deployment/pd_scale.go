package deployment

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// PDScaleStore persists an atomic PD role scale mutation (ADR 0159);
// *store.Store is one.
type PDScaleStore interface {
	ScalePDDeployment(a store.Audit, patch store.PDScalePatch) error
}

// PDScaleDeps supplies the reads, placement scaling, in-flight observations,
// and atomic writer for PUT /deployments/{id}/pd/scale.
type PDScaleDeps struct {
	Read              ReplicaReader
	Store             PDScaleStore
	Scaling           planning.Scaling
	Match             UnitMatcher
	InFlight          func(instanceUUID string) int
	ExternalCardLease func(ctx context.Context, nodeUUID string) (bool, error)
	Now               func() time.Time
}

// PDScaleRequest is the validated domain input for PUT /deployments/{id}/pd/scale.
type PDScaleRequest struct {
	Roles               map[string]planning.PDRoleScaleSpec
	Remove              []string
	DrainTimeoutSeconds *int
	Reason              string
}

// PDScaleChanges is the use case for scaling a PD deployment's roles by count
// with optimistic concurrency and per-request drain timeouts (ADR 0159).
type PDScaleChanges struct{ d PDScaleDeps }

// NewPDScaleChanges constructs the PD role scale-by-count use case.
func NewPDScaleChanges(d PDScaleDeps) *PDScaleChanges { return &PDScaleChanges{d: d} }

// PDScaleChange is one located PD deployment ready for a role scale-by-count.
type PDScaleChange struct {
	d       PDScaleDeps
	dep     *store.Deployment
	current *planning.PDPlacement
	mode    pdmode.Mode
}

// Of finds deploymentID in the caller's tenant and confirms it is a PD
// deployment.
func (c *PDScaleChanges) Of(deploymentID uint) (*PDScaleChange, error) {
	dep, err := c.d.Read.Deployment(deploymentID)
	if err != nil {
		return nil, notFound(err)
	}
	placement, err := planning.ParsePlacement(dep.Placement)
	if err != nil {
		return nil, internal(err)
	}
	if placement.PD == nil {
		return nil, invalid(productError(messages.ErrorPDNotPD, "deployment is not PD disaggregated", nil))
	}
	mode, ok := pdmode.Lookup(placement.PD.Mode)
	if !ok {
		return nil, invalid(productError(messages.ErrorPDModeUnknown, "unknown PD mode", map[string]any{"mode": placement.PD.Mode}))
	}
	return &PDScaleChange{d: c.d, dep: dep, current: placement.PD, mode: mode}, nil
}

const maxPDScaleReasonRunes = 256

// Apply validates and applies req atomically (ADR 0159):
//   - If every role in req already equals its `to` count (and no named remove
//     instance is still active), it marks audit unchanged and returns the
//     current deployment without writing.
//   - If any role does not equal `from`, it returns KindConflict (409) without
//     writing.
//   - Otherwise it selects shrink victims (unfilled -> not running -> asleep
//     -> fewest in-flight -> newest), auto-places new units, and commits
//     placement + draining timestamps + timeline events + audit in one tx.
func (p *PDScaleChange) Apply(ctx context.Context, a store.Audit, req PDScaleRequest, limit *messages.ProductError, actor string) (*store.Deployment, error) {
	if p.dep.State == store.DeployDeleting {
		return nil, conflict(productError(messages.ErrorDeploymentDeleting, "deployment is being deleted", nil))
	}
	if len(req.Roles) == 0 {
		return nil, invalid(productError(messages.ErrorPDScaleRolesEmpty, "roles must name at least one PD role", nil))
	}
	drainSec := store.DefaultDrainTimeoutSec
	if req.DrainTimeoutSeconds != nil {
		drainSec = *req.DrainTimeoutSeconds
		if drainSec < 0 || drainSec > store.MaxDrainTimeoutSec {
			return nil, invalid(productError(messages.ErrorPDScaleDrainTimeoutInvalid,
				fmt.Sprintf("drain_timeout_seconds must be between 0 and %d", store.MaxDrainTimeoutSec),
				map[string]any{"min": 0, "max": store.MaxDrainTimeoutSec}))
		}
	}
	roleNames := make([]string, 0, len(req.Roles))
	for role, spec := range req.Roles {
		if !p.mode.HasRole(role) {
			return nil, invalid(productError(messages.ErrorPDRoleUnknown, fmt.Sprintf("unknown PD role %q", role), map[string]any{"role": role}))
		}
		minUnits := p.minRoleUnits(role)
		if spec.From < 0 {
			return nil, invalid(productError(messages.ErrorFieldInvalid,
				fmt.Sprintf("roles.%s.from must be non-negative", role),
				map[string]any{"field": "roles." + role + ".from", "detail": "non-negative"}))
		}
		if spec.To < minUnits || spec.To > pdmode.MaxUnitsPerRole {
			return nil, invalid(productError(messages.ErrorPDScaleBounds,
				fmt.Sprintf("role %s target %d must be between %d and %d", role, spec.To, minUnits, pdmode.MaxUnitsPerRole),
				map[string]any{"role": role, "min": minUnits, "max": pdmode.MaxUnitsPerRole, "to": spec.To}))
		}
		roleNames = append(roleNames, role)
	}
	slices.Sort(roleNames)

	insts, err := p.d.Read.InstancesForDeployment(p.dep.ID)
	if err != nil {
		return nil, internal(err)
	}
	match, err := p.d.Match(p.dep, insts)
	if err != nil {
		return nil, internal(err)
	}

	// Idempotent retry check: every stated role already equals `to`.
	allAtTo := true
	allUnchangedReq := true
	for _, role := range roleNames {
		if req.Roles[role].From != req.Roles[role].To {
			allUnchangedReq = false
		}
		if len(p.current.Units(role)) != req.Roles[role].To {
			allAtTo = false
		}
	}
	if allAtTo {
		if activeRemove := firstActiveMatchedUUID(req.Remove, match); activeRemove != "" {
			if allUnchangedReq {
				return nil, invalid(productError(messages.ErrorPDScaleRemoveInvalid,
					fmt.Sprintf("instance %s cannot be removed when no role is scaling down", activeRemove),
					map[string]any{"uuid": activeRemove}))
			}
			return nil, conflict(productError(messages.ErrorPDScaleRemoveInvalid,
				fmt.Sprintf("instance %s is still active though role counts already match target", activeRemove),
				map[string]any{"uuid": activeRemove}))
		}
		a.Mark.NoteUnchanged()
		return p.dep, nil
	}

	// Optimistic concurrency check: every stated role must equal `from`.
	for _, role := range roleNames {
		actual := len(p.current.Units(role))
		if actual != req.Roles[role].From {
			return nil, conflict(productError(messages.ErrorPDScaleCountMismatch,
				fmt.Sprintf("role %s currently has %d units, expected %d", role, actual, req.Roles[role].From),
				map[string]any{"role": role, "expected": req.Roles[role].From, "actual": actual}))
		}
	}

	// Auto-placement/single-node growth eligibility checks.
	anyGrow := false
	for _, role := range roleNames {
		spec := req.Roles[role]
		if spec.To > spec.From {
			anyGrow = true
			if !p.dep.UnitsAuto || roleHasMultiNodeUnit(p.current.Units(role)) {
				return nil, invalid(productError(messages.ErrorPDScaleGrowRequiresAuto,
					fmt.Sprintf("growing role %s by count requires automatic placement and single-node units; use PUT /pd to name nodes", role),
					map[string]any{"role": role}))
			}
		}
	}
	if limit != nil && planning.PDScaleGrows(p.current, req.Roles) {
		return nil, forbidden(limit)
	}

	pinnedRemoves, err := planning.ValidatePDScaleRemove(p.mode, req.Roles, req.Remove, match)
	if err != nil {
		return nil, invalid(err)
	}

	// Build target role units: shrink via victim ranking, grow via empty slots for AutoPDRoles.
	nextRoles := make(map[string]planning.PDRole, len(roleNames))
	var drainUUIDs []string
	anyShrink := false
	for _, role := range roleNames {
		spec := req.Roles[role]
		curUnits := p.current.Units(role)
		r := p.current.Roles[role]
		switch {
		case spec.To < spec.From:
			anyShrink = true
			kept, _, victims := planning.SelectPDScaleVictims(curUnits, role, spec.From-spec.To, pinnedRemoves[role], match, p.d.InFlight)
			r.Units = kept
			drainUUIDs = append(drainUUIDs, victims...)
		case spec.To > spec.From:
			units := slices.Clone(curUnits)
			for i := 0; i < spec.To-spec.From; i++ {
				units = append(units, planning.PDUnit{})
			}
			r.Units = units
		default:
			r.Units = slices.Clone(curUnits)
		}
		nextRoles[role] = r
	}

	now := time.Now().UTC()
	if p.d.Now != nil {
		now = p.d.Now().UTC()
	}
	drainDeadline := now.Add(time.Duration(drainSec) * time.Second)
	var reservations []store.PDGPUReservation

	if anyGrow {
		if err := p.d.Scaling.AutoPDRolesExcluding(p.dep, p.current, nextRoles, drainUUIDs); err != nil {
			kind, _ := planning.ScaleErrorKindOf(err)
			if kind == planning.ScaleConflict && anyShrink {
				res, resErr := p.d.Scaling.PlanPDScaleWithReservations(
					ctx, p.dep, p.current, p.mode, req.Roles, pinnedRemoves, match,
					p.d.InFlight, p.d.ExternalCardLease, drainDeadline.Add(store.PDGPUReservationPostReleaseHold),
				)
				if resErr != nil {
					return nil, pdUnwritten(resErr)
				}
				nextRoles = res.Roles
				drainUUIDs = res.DrainUUIDs
				reservations = res.Reservations
			} else {
				return nil, pdUnwritten(err)
			}
		}
	}
	prepared, err := p.d.Scaling.PreparePDPlacement(p.dep, p.current, planning.PDUpdate{Roles: nextRoles})
	if err != nil {
		return nil, pdUnwritten(err)
	}

	reason := trimPDScaleReason(req.Reason)
	events := make([]store.EventRecord, 0, len(roleNames)+1)
	for _, role := range roleNames {
		spec := req.Roles[role]
		if spec.From == spec.To {
			continue
		}
		params := map[string]any{
			"role":                  role,
			"from":                  spec.From,
			"to":                    spec.To,
			"drain_timeout_seconds": drainSec,
		}
		if reason != "" {
			params["reason"] = reason
		}
		if actor != "" {
			params["actor"] = actor
		}
		events = append(events, store.EventRecord{
			Kind:   store.EventKindLifecycle,
			Code:   store.EventReplicasChanged,
			Params: params,
		})
	}
	if len(reservations) > 0 {
		byRole := map[string]int{}
		for _, r := range reservations {
			byRole[r.Role]++
		}
		for _, role := range roleNames {
			if n := byRole[role]; n > 0 {
				events = append(events, store.EventRecord{
					Kind: store.EventKindLifecycle,
					Code: store.EventPDGPUReservationCreated,
					Params: map[string]any{
						"role":  role,
						"count": n,
					},
				})
			}
		}
	}

	patch := store.PDScalePatch{
		DeploymentID:  p.dep.ID,
		From:          p.dep.Placement,
		Placement:     prepared.Encoded,
		NodeIDs:       prepared.NodeIDsJSON,
		NodeID:        prepared.Primary,
		DrainUUIDs:    drainUUIDs,
		DrainStarted:  now,
		DrainDeadline: drainDeadline,
		Grows:         prepared.Grows,
		Reservations:  reservations,
		Events:        events,
	}
	if err := p.d.Store.ScalePDDeployment(a, patch); err != nil {
		if errors.Is(err, store.ErrStateChanged) {
			return nil, replicasChangedMeanwhile()
		}
		if errors.Is(err, store.ErrNotFound) {
			return nil, notFound(err)
		}
		if errors.Is(err, store.ErrTenantDisabled) {
			return nil, conflict(messages.TenantDisabled())
		}
		return nil, internal(err)
	}
	updated, err := p.d.Read.Deployment(p.dep.ID)
	if err != nil {
		return nil, internal(err)
	}
	return updated, nil
}

func (p *PDScaleChange) minRoleUnits(role string) int {
	if p.mode.MayBeEmpty(role) {
		return 0
	}
	return 1
}

func roleHasMultiNodeUnit(units []planning.PDUnit) bool {
	for _, u := range units {
		if u.MultiNode() {
			return true
		}
	}
	return false
}

func firstActiveMatchedUUID(uuids []string, match planning.UnitMatch) string {
	if len(uuids) == 0 {
		return ""
	}
	active := make(map[string]bool, len(match.Slots))
	for _, slot := range match.Slots {
		if slot.Inst != nil {
			active[slot.Inst.UUID] = true
		}
	}
	for _, uuid := range uuids {
		if active[uuid] {
			return uuid
		}
	}
	return ""
}

func trimPDScaleReason(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > maxPDScaleReasonRunes {
		return string(runes[:maxPDScaleReasonRunes])
	}
	return s
}
