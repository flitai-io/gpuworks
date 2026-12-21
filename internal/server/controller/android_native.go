package controller

import (
	"context"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// unitModel permits legacy native replicas to start before the phone has
// registered its model. Other replicas require an existing inventory row.
func (c *Controller) unitModel(dep *store.Deployment) (*store.Model, error) {
	if dep.Engine == proto.AndroidEngine && dep.ModelID == 0 {
		return nil, nil
	}
	return c.store.GetModel(dep.ModelID)
}

// Android shares the unit lifecycle, reservations and placement accounting
// with container engines. Its weights and one process-global engine live on
// the phone, so registration needs no transfer or container image.
func (c *Controller) launchAndroid(ctx context.Context, d *store.Deployment, unit planning.Unit, attempts, instances []store.Instance) error {
	for _, i := range instances {
		if i.State != proto.InstFailed && i.State != proto.InstStopped {
			c.q.addAfter(depKey(d.ID), c.retryBackoff)
			return nil
		}
	}
	n, err := c.store.NodeByID(d.NodeID)
	if err != nil {
		return err
	}
	if d.Replicas != 1 || d.TenantID != store.DefaultTenantID || !slices.Contains(inferencecatalog.AndroidModels(n, c.nodeCaps(n)), d.TemplateSpecName) {
		c.recordUnschedulable(d, scheduler.Reason{Code: scheduler.ReasonPlacementRejected, Params: map[string]any{"detail": "Android device or installed bundle unavailable"}})
		c.q.addAfter(depKey(d.ID), c.retryBackoff)
		return nil
	}
	launch := rankLaunch{node: n, port: 18080}
	launch.plan.Output.Result = scheduler.Result{OK: true, Plan: &scheduler.Plan{GPUIndexes: []int{n.GPUs[0].Index}}}
	launched, err := c.persistGeneration(ctx, d, []rankLaunch{launch}, nil)
	if launched && len(attempts) > 0 {
		c.recordReplicaRebuilt(d, unit, attempts, n)
	}
	return err
}

// Recheck exclusive ownership after reserving counts and before committing.
// A concurrent stop or another owner invalidates this placement.
func (c *Controller) writeAndroid(ctx context.Context, d *store.Deployment, inst *store.Instance) error {
	return c.store.WithSchedulingTx(ctx, func(tx *store.SchedulingTx) error {
		current, err := tx.GetDeployment(d.ID)
		if err != nil {
			return err
		}
		if current.State != store.DeployActive || current.Engine != proto.AndroidEngine || current.NodeID != d.NodeID || current.TemplateSpecName != d.TemplateSpecName || current.Replicas != 1 {
			return store.ErrStateChanged
		}
		phone, err := tx.NodeByID(d.NodeID)
		if err != nil {
			return err
		}
		if !slices.Contains(inferencecatalog.AndroidModels(phone, c.nodeCaps(phone)), d.TemplateSpecName) {
			return store.ErrStateChanged
		}
		rows, err := tx.InstancesForNode(d.NodeID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if proto.InstanceClaimsCards(row.State, row.Phase) || (row.DeploymentID == d.ID && row.State != proto.InstFailed) {
				return store.ErrStateChanged
			}
		}
		return tx.CreateInstance(inst)
	})
}
