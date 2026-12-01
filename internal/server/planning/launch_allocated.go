package planning

import (
	"context"
	"fmt"

	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/parallelism"
	"gpuworks.ai/gpuworks/internal/server/placement"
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
	fields := placement.InspectLaunchFields(resolver)
	if fields.ParallelField == "" {
		if fields.NodeCount {
			return plan, deploy.ValidateLaunchNodeCount(req.Engine, plan.Resolved, parallel.Normalized().NNodes)
		}
		return plan, nil
	}
	if req.Engine == deploy.EngineVLLM && !plan.Params.Symbolic {
		if err := deploy.ValidateVLLMRank(plan.Resolved, plan.Params.NodeRank, plan.Params.Headless); err != nil {
			return plan, err
		}
	}
	effective, err := deploy.LaunchPlacementTopology(req.Engine, plan.Resolved)
	if err != nil {
		return plan, err
	}
	result, err := placement.Resolve(context.Background(), resolver, placementGPU(req.Node, indexes, len(req.Placement.GPUIndexes) == 0, effective))
	if err != nil {
		return plan, err
	}
	if result.Reason != "" {
		return plan, fmt.Errorf("effective launch topology rejected by template: %s", result.Reason)
	}
	// The engine topology validator already checked the allocated world size.
	// Compare the logical degrees here: DP-attention replicas share TP cards,
	// so the scheduler multiplier (one) is not the requested engine DP.
	expected := parallel.Normalized()
	expected.DP, _, err = deploy.DataParallelDegrees(req.Engine, req.Quick.DP, req.Selection.ExtraArgs, req.ExtraArgs)
	if err != nil {
		return plan, err
	}
	if effective != expected {
		return plan, fmt.Errorf("effective launch topology does not match placement: set parallelism in the placement fields")
	}
	return plan, nil
}
