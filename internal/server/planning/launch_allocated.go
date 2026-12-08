package planning

import (
	"context"
	"fmt"
	"path"
	"strings"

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
	// A site can still have the previous PP trial imported, or an existing
	// deployment can carry its snapshot after the catalog no longer offers it.
	if req.usesKunlunQwen4FP8R2() && (parallel.Normalized().PP > 1 || parallel.Normalized().TP > 1) {
		return plan, fmt.Errorf("Qwen4 FP8 on XRE r2 requires TP1 and PP1: the N-gram PLE embedding cannot be sharded; select one GPU")
	}
	resolver := req.Selection.PlacementResolver()
	if resolver == "" {
		return plan, nil
	}
	program, err := placement.Parse(resolver)
	if err != nil {
		return plan, err
	}
	fields := program.Fields
	if !plan.Params.Symbolic && (fields.ParallelField != "" || fields.NodeCount && parallel.NNodes > 1) {
		if err := deploy.ValidateLaunchRank(req.Engine, plan.Resolved, plan.Params.NodeRank, plan.Params.Headless); err != nil {
			return plan, err
		}
	}
	if fields.ParallelField == "" {
		if fields.NodeCount {
			return plan, deploy.ValidateLaunchNodeCount(req.Engine, plan.Resolved, parallel.Normalized().NNodes)
		}
		return plan, nil
	}
	effective, err := deploy.LaunchPlacementTopology(req.Engine, plan.Resolved)
	if err != nil {
		return plan, err
	}
	result, err := program.Resolve(context.Background(), placementGPU(req.Node, indexes, len(req.Placement.GPUIndexes) == 0, effective))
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

// This runner's FP8 PLE loader and N-gram worker require TP1 and PP1.
// Match the selected runtime image so a future runner can qualify independently.
func (req LaunchRequest) usesKunlunQwen4FP8R2() bool {
	ref, _, _ := strings.Cut(req.Source.Image, "@")
	return req.Engine == deploy.EngineVLLM &&
		path.Base(ref) == "gpuworks-runner:xre5.0.21.46-vllm0.25.1-r2" &&
		req.Selection.ModelID == "qwen/qwen4-35b-a3b" && req.Selection.Quantization == "fp8"
}
