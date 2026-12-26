package store

import (
	"context"
	"maps"

	"gorm.io/gorm"
)

// WakeRecord is the timeline entry a wake order is written with: the code
// saying who gave it (WAKE_ORDERED, an operator's; AUTO_WAKE, the
// automation's) and its params, to which OrderWake adds the instances woken.
type WakeRecord struct {
	Code   string
	Params map[string]any
}

// OrderWake writes a wake order and its timeline entry in one transaction:
// the deployment-wide wake when whole (every sleeper is named), the named
// instances' otherwise (OrderInstancesSleep with level 0). The entry is when
// the order was given: a sleep ordered before the wake lands holds the
// instance back for as long as that entry says it may still land
// (planning.WakesHeldBack), so the order is never written without it. A
// failure to write either rolls both back and is returned. An empty Code
// writes the order alone. A deployment of a disabled tenant is not woken
// (ErrTenantDisabled).
func (s *Store) OrderWake(a Audit, obj AuditObject, dep *Deployment, uuids []string, whole bool, rec WakeRecord) error {
	if obj == (AuditObject{}) {
		obj = DeploymentAuditObject(dep)
	}
	var ev InstanceEvent
	var cards []EventCard
	var params map[string]any
	if rec.Code != "" {
		params = maps.Clone(rec.Params)
		if params == nil {
			params = map[string]any{}
		}
		params["instances"] = uuids
		params, cards = s.schedulingPlacement(rec.Code, "", params)
	}
	return s.auditedTx(context.Background(), a, txOn(s.db), func(tx *gorm.DB, arec *auditTx) error {
		// Waking takes cards again: new work, refused while the tenant is
		// disabled (ADR 0100 decision 5), an operator's and a schedule's
		// wake alike.
		if err := deploymentTenantRefusalTx(tx, dep.ID); err != nil {
			return err
		}
		changed := len(uuids) > 0
		if whole && !changed {
			var cur Deployment
			if err := tenantDeployments(markTenant(tx, dep.TenantID), dep.TenantID).Select("desired_sleep").First(&cur, dep.ID).Error; err == nil && cur.DesiredSleep > 0 {
				changed = true
			}
		}
		var tenant TenantID
		var err error
		if whole {
			tenant, err = orderDeploymentSleep(tx, dep.ID, 0, "")
		} else {
			tenant, err = orderInstancesSleep(tx, dep.ID, uuids, 0, "", false, false)
		}
		if err != nil {
			return err
		}
		if rec.Code != "" {
			kind, ok := SchedulingEventKind(rec.Code)
			if !ok {
				kind = EventKindAutomation
			}
			ev = InstanceEvent{DeploymentID: dep.ID}
			if err := addEventTo(tx, dep.TenantID, &ev, kind, rec.Code, params); err != nil {
				return err
			}
		}
		arec.afterCommit(func() {
			if whole {
				s.publishDeployment(tenant, dep.ID, "sleep")
			} else {
				s.publishInstancesSleep(tenant, dep.ID, uuids)
			}
			if rec.Code != "" {
				if ev.Kind == EventKindSchedule {
					s.scheduleEvents.Add(1)
				}
				s.observe(ev, cards)
			}
		})
		if !changed {
			arec.unchanged()
			return nil
		}
		return arec.ok(obj)
	})
}
