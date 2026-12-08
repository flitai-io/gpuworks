package deployment

import (
	"context"
	"errors"
	"math"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/scheduler"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func needsDistributedRecommendation(req *dto.DeployRequest, autoPlaced bool) bool {
	if req.NNodes <= 1 || autoPlaced || placementPD(req) != nil {
		return false
	}
	p, err := requestPlacement(req)
	// Cards the operator pinned decide the layout: the degrees left out are
	// derived from them (nodeParallelism), not searched over free cards,
	// which could leave some of the pinned cards idle (GWKS-589).
	return err == nil && len(p.GPUIndexes) == 0 && (p.TP <= 0 || p.PP <= 0)
}

// rankRefusal is why one rank cannot run a candidate layout: a scheduler
// refusal code or a messages.RecommendationReason, with that reason's params.
type rankRefusal struct {
	node   string
	reason string
	params map[string]any
	cause  error
}

func (r *rankRefusal) Error() string {
	if r.cause != nil {
		return r.node + ": " + r.reason + ": " + r.cause.Error()
	}
	return r.node + ": " + r.reason
}

// The reason's params stay apart from node and reason: a scheduler reason
// may carry a reason or node param of its own.
func (r *rankRefusal) productError() error {
	params := map[string]any{"node": r.node, "reason": r.reason}
	if len(r.params) > 0 {
		params["reason_params"] = r.params
	}
	return productError(messages.ErrorDistributedParallelismUnavailable, "cannot recommend parallelism: "+r.Error(), params)
}

// An unstated degree requests a recommendation. For a topology-guarded
// template with explicit degrees, validate exactly that layout before saving.
func (s *Service) recommendDistributed(ctx context.Context, req *dto.DeployRequest, dp int, eng deploy.Engine, launch deploy.Materialized, selection templateSelection, model *store.Model) ([]*store.Node, error) {
	// The trials judge the placement as planning does (requestPlacement below),
	// not as parsed here.
	nodes, _, err := s.distributedNodes(req, 0)
	if err != nil {
		return nil, err
	}
	p, err := requestPlacement(req)
	if err != nil {
		return nil, err
	}
	var layout planning.ParallelismSpec
	fixed := len(p.GPUIndexes) > 0 || (p.TP > 0 && p.PP > 0)
	if fixed {
		layout, err = nodeParallelism(nodes, p, dp)
		if err != nil {
			return nil, err
		}
		setDistributedDegrees(req, layout.TP, layout.PP)
	}
	group, err := s.prepareRankNetwork(req, nodes)
	if err != nil {
		// A fixed layout reports its parallelism before the rank network.
		if _, cause := nodeParallelism(nodes, p, dp); cause != nil {
			return nil, cause
		}
		return nil, err
	}
	// A draft the trials cannot plan for a reason another check owns keeps
	// the node-derived default, and that check reports the input as it does
	// for a fixed layout: unknown weights on an unconstrained template, a container override, an
	// image a node cannot run, or a partition backend a node cannot use.
	overrides, overrideErr := RequestContainerOverrides(req.ContainerOverrides)
	unknownWeight := model.WeightBytes <= 0 && (selection.Spec == nil || max(selection.Spec.WeightBytes, selection.Spec.RuntimeWeightBytes) <= 0)
	if overrideErr != nil || unknownWeight && !selection.guardsLaunch() {
		return nodes, setNodeParallelism(req, nodes, p, dp)
	}
	ranks := make([]planning.LaunchRequest, 0, len(nodes))
	capacity := math.MaxInt
	for i, n := range nodes {
		if err := ctx.Err(); err != nil {
			return nodes, err
		}
		node, err := s.d.Store.NodeWithGPUs(n.UUID)
		if err != nil {
			return nodes, err
		}
		image := s.rankImage(eng.Name(), selection, req.Image, node)
		backend, backendErr := ResolvePartitionBackend(node, req.VRAMLimitGiB, req.PartitionBackend)
		if image.Blocking || backendErr != nil {
			return nodes, setNodeParallelism(req, nodes, p, dp)
		}
		capacity = min(capacity, len(node.OwnedGPUs()))
		mount, components := previewComponentMounts(s.d.Store, selection.Components, node)
		rank := evaluationLaunchRequest(evaluatePlanEnv{
			request: req, response: &dto.EvaluateResponse{Image: image.Image}, engine: eng, model: model,
			selection: selection, placement: p, quick: launch.Quick, userExtraArgs: launch.UserResidual,
			templateResidual: launch.TemplateResidual, servedName: req.ServedName, requestOverrides: overrides,
			modelMount: mount, componentMounts: components,
		}, node)
		rank.Topology = planning.PreviewRankTopology(req.NNodes, i, group.Ranks[node.ID])
		rank.ModelRules.SaveTo = s.previewSaveToStorageID(req.ModelSource, model, node)
		rank.PartitionBackend = backend
		rank.ImplicitServedName = s.implicitServedName(node)
		// Holder explanations only word a refusal; a trial needs the verdict.
		rank.ExplainHolders = false
		if fixed {
			// Busy cards may become available. Their model, runtime and the
			// final engine topology are static properties of this request.
			rank = rank.UnloadedPreview()
		}
		ranks = append(ranks, rank)
	}
	if fixed {
		_, err := s.trialDistributedRanks(ctx, ranks, layout)
		var refusal *rankRefusal
		if errors.As(err, &refusal) {
			return nodes, refusal.productError()
		}
		return nodes, err
	}
	layers := 0
	if cfg := planning.LoadConfig(model); cfg != nil {
		layers = cfg.NumHiddenLayers
	}
	hint := planning.ParallelismSpec{TP: p.TP, PP: p.PP, DP: dp, NNodes: req.NNodes}
	// The search keeps only the last candidate's error. A scheduler refusal
	// or a failure of the server's own outranks a launch check, wherever it
	// came in the search.
	var refused *rankRefusal
	var failed error
	spec, err := planning.PlanDistributedParallelism(ctx, hint, capacity, layers, ranks[0].Selection.PlacementResolver() != "", func(candidate planning.ParallelismSpec) (planning.DistributedTrial, error) {
		trial, err := s.trialDistributedRanks(ctx, ranks, candidate)
		var refusal *rankRefusal
		var unresolved *planning.LaunchResolveError
		switch {
		case errors.As(err, &refusal):
			refused = refusal
		case err != nil && !errors.As(err, &unresolved):
			failed = err
		}
		return trial, err
	})
	switch {
	case err == nil:
		setDistributedDegrees(req, spec.TP, spec.PP)
		return nodes, nil
	case ctx.Err() != nil:
		return nodes, ctx.Err()
	case failed != nil:
		return nodes, failed
	case refused != nil:
		return nodes, refused.productError()
	case errors.Is(err, planning.ErrNoDistributedLayout):
		// Keep the original capacity and divisibility errors on their fields.
		if _, cause := nodeParallelism(nodes, p, dp); cause != nil {
			return nodes, cause
		}
		return nodes, (&rankRefusal{node: nodeNames(nodes), reason: messages.RecommendationReasonNoLayout}).productError()
	}
	// A guarded template has no runnable layout when every candidate failed
	// its final command check. Report the same failure shown by preview.
	if selection.guardsLaunch() {
		return nodes, err
	}
	// Every candidate failed a launch check the platform runs for any layout
	// - a hand-written command whose degrees match none of them, say. The
	// draft keeps the node-derived default and that check reports it as it
	// does for a fixed layout.
	return nodes, setNodeParallelism(req, nodes, p, dp)
}

// trialDistributedRanks plans candidate on every rank. A rank that refuses
// moves to the front of ranks: a node short of cards for one layout is the
// likeliest to refuse the next, larger one, so later trials stop at it first.
func (s *Service) trialDistributedRanks(ctx context.Context, ranks []planning.LaunchRequest, candidate planning.ParallelismSpec) (planning.DistributedTrial, error) {
	result := planning.DistributedTrial{Preference: math.MaxInt64}
	for i, rank := range ranks {
		if err := ctx.Err(); err != nil {
			return planning.DistributedTrial{}, err
		}
		rank.Placement.TP, rank.Placement.PP = candidate.TP, candidate.PP
		node := rank.Node.DisplayName()
		plan, refusal, err := planning.PlanTemplateLaunch(ctx, s.d.Store, s.networks(), rank.Node, rank, rank.Selection)
		if err != nil {
			return planning.DistributedTrial{}, err
		}
		if refusal != nil {
			promoteRank(ranks, i)
			return planning.DistributedTrial{}, &rankRefusal{node: node, reason: refusal.Code, params: refusal.Params}
		}
		// A catalog placement can still reject the GPU set the scheduler chose.
		if plan.Output.PlacementError != nil {
			promoteRank(ranks, i)
			return planning.DistributedTrial{}, &rankRefusal{node: node, reason: scheduler.ReasonPlacementRejected, cause: plan.Output.PlacementError}
		}
		result.Preference = min(result.Preference, plan.Output.Result.Plan.Preference)
		result.ContextShort = result.ContextShort || plan.Output.ContextShort()
	}
	return result, nil
}

func promoteRank(ranks []planning.LaunchRequest, i int) {
	refusing := ranks[i]
	copy(ranks[1:i+1], ranks[:i])
	ranks[0] = refusing
}

func nodeNames(nodes []*store.Node) string {
	names := make([]string, len(nodes))
	for i, n := range nodes {
		names[i] = n.DisplayName()
	}
	return strings.Join(names, ", ")
}
