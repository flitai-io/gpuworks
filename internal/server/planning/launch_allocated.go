package planning

import (
	"context"
	"fmt"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/placement"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// ResolveAllocatedLaunch resolves executable fields for an existing allocation.
// It does no scheduling, estimates, I/O or resource admission. PlanLaunch calls
// it after scheduling; template export calls it with the instance's captured
// allocation. Only Params/Profile/LaunchInput/Resolved/Warnings of the returned
// plan are set.
func ResolveAllocatedLaunch(req LaunchRequest, indexes []int, assigned int, parallel parallelism.Spec, apiPort int, variables map[string]any, weightBytes int64, unresolved bool) (LaunchPlan, error) {
	plan := LaunchPlan{}
	gpu, err := launchGPU(req.Node, indexes)
	if err != nil {
		return plan, err
	}
	vendor := gpu.Vendor
	if vendor == "" {
		vendor = req.Node.GPUVendor
	}
	plan.Profile, err = deploy.ProfileForTarget(req.Engine, vendor)
	if err != nil {
		return plan, err
	}
	plan.Params = launchParams(req, gpu, assigned, parallel, apiPort)
	engine, err := deploy.SelectEngine(req.Engine)
	if err != nil {
		return plan, err
	}
	plan.LaunchInput = deploy.ResolveLaunchInput{
		StartTimeoutSec: req.StartTimeoutSec, DefaultStartTimeoutSec: req.DefaultStartTimeoutSec, TemplateStartTimeoutSec: req.Selection.StartTimeoutSec,
		Engine: engine, Params: plan.Params, Image: req.Source.Image, TargetValidation: deploy.ValidateAssignedTarget,
		ContainerOverrides: req.Source.Overrides, ComponentModelMount: componentModelMount(req),
		Entrypoint: req.Selection.Entrypoint, PreStartArgv: req.Selection.PreStartArgv,
		PreStartScript: req.Selection.PreStartScript, RuntimeAssets: req.Selection.RuntimeAssets,
		ComponentMounts: req.ComponentMounts, ModelPaths: req.ModelPaths, TemplateShmBytes: req.Selection.ShmBytes, TemplateMemlockUnlimited: req.Selection.MemlockUnlimited, TemplateDockerArgs: req.Selection.DockerArgs,
		TemplateDirs: req.Selection.Dirs, ManagedDirGroup: req.Source.ManagedDirGroup,
		APIContract: req.APIContract, PlacementVariables: variables, AllowUnresolved: unresolved, StoredLaunch: req.AsStored,
		HealthPath: plan.Profile.HealthPath, ModelWeightBytes: weightBytes,
		Resources: req.ResourceLayers(),
	}
	plan.Resolved, plan.Warnings, err = deploy.ResolveLaunchWithWarnings(plan.LaunchInput)
	if err != nil || unresolved {
		return plan, err
	}
	resolver := req.Selection.PlacementResolver()
	if !placement.UsesLaunchParallelism(resolver) {
		return plan, nil
	}
	effective, err := deploy.LaunchPlacementTopology(req.Engine, plan.Resolved, parallel.NNodes)
	if err != nil {
		return plan, err
	}
	result, err := placement.Resolve(context.Background(), resolver, placementGPU(req.Node, indexes, !req.Placement.OperatorPinned(), effective))
	if err != nil {
		return plan, err
	}
	if result.Reason != "" {
		return plan, fmt.Errorf("effective launch topology rejected by template: %s", result.Reason)
	}
	expected := parallel.Normalized()
	if effective.TP != expected.TP || effective.PP != expected.PP || effective.DP != expected.DP || effective.NNodes != expected.NNodes {
		return plan, fmt.Errorf("effective launch topology does not match placement: set parallelism in the placement fields")
	}
	return plan, nil
}

// CheckPinnedRank evaluates the static card selection on this node. Busy
// cards can still be queued: the resolver reads their identity and layout,
// not their current occupancy.
func CheckPinnedRank(ctx context.Context, node *store.Node, selection Placement, degrees parallelism.Spec, resolver string) (string, error) {
	indexes := selection.GPUIndexes
	gpu := placementGPU(node, indexes, !selection.OperatorPinned(), degrees)
	if len(gpu.Names) != len(indexes) {
		return fmt.Sprintf("node does not own all requested GPU indexes %v", indexes), nil
	}
	result, err := placement.Resolve(ctx, resolver, gpu)
	return result.Reason, err
}
