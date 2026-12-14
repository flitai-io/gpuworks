package apps

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Creating a run: one implementation behind the management API (the
// console) and the platform API (an app starting its own runs). Both check
// the same parameters, nodes and cards and claim through the same store
// transaction; they differ only in how the run records who asked.

// jobRunOrigin is who asks for a run: how (approw.CreatedVia*) and the
// account (0: none known).
type jobRunOrigin struct {
	via    string
	userID uint
}

var jobGroupRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// ValidJobGroup reports whether name is a run group name.
func ValidJobGroup(name string) bool { return jobGroupRE.MatchString(name) }

func jobGroupInvalid(group string) error {
	return messages.NewProductError(messages.ErrorAppJobGroupInvalid, "run group "+group+" is not a group name",
		map[string]any{"group": group})
}

// CreateJobRun starts a run for the console (the management API), for the
// signed-in account userID.
func (s *Service) CreateJobRun(ctx context.Context, instanceID string, req dto.AppJobRunCreateRequest, userID uint) (dto.AppJobRun, error) {
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	return s.createJobRun(ctx, inst, req, jobRunOrigin{via: approw.CreatedViaConsole, userID: userID})
}

// createJobRun starts a run of a job against an instance's data: it checks
// the parameters, the nodes and the cards, and stores the run with every
// rank's cards claimed in one transaction, which refuses a card that is no
// longer idle (APP_JOB_CARD_BUSY) or the job cannot use
// (APP_JOB_CARD_INELIGIBLE), and resolves cards asked for by rule from the
// idle ones it reads (APP_JOB_CARDS_SHORT when too few): of two requests
// for one card, exactly one wins, and a run over several nodes gets all its
// cards or none. A run over several nodes is also planned on the network
// its nodes share (the planner refuses nodes that share none) and holds a
// port of rank 0's node for its ranks to meet at. The leader's loop then
// sends it to its nodes (and tells them to remove the containers of the
// ended runs its creation pruned).
func (s *Service) createJobRun(ctx context.Context, inst approw.Instance, req dto.AppJobRunCreateRequest, origin jobRunOrigin) (dto.AppJobRun, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppJobRun{}, err
	}
	if req.Group != "" && !ValidJobGroup(req.Group) {
		return dto.AppJobRun{}, jobGroupInvalid(req.Group)
	}
	app, spec, svc, err := s.job(inst, req.Job)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	resolved, params, err := resolveRun(app, spec, svc, inst, req.Params)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	ps, err := placements(svc, req)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	nodes, err := s.rankNodes(inst, spec, ps)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	if err := s.checkJobAgents(svc, nodes); err != nil {
		return dto.AppJobRun{}, err
	}
	deadline, err := waitDeadline(req.Wait, time.Now())
	if err != nil {
		return dto.AppJobRun{}, err
	}
	models, err := s.runModels(js, svc, params, nodes)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	origin = s.groupOrigin(js, inst, req.Group, origin)
	id, err := newJobRunID()
	if err != nil {
		return dto.AppJobRun{}, err
	}
	in := approw.NewJobRun{
		ID: id, InstanceID: inst.ID, App: app.Name, Job: svc.Name, NodeID: nodes[0].ID, GPUCount: len(ps[0].gpus),
		Image: resolved.Image, ContentDigest: contentDigest(app.Compose), Params: params,
		CreatedVia: origin.via, CreatedBy: origin.userID, Group: req.Group,
		WaitDeadline: deadline, CancelGraceSeconds: svc.Job.CancelGraceSeconds,
	}
	withCards := false
	for rank, p := range ps {
		r := approw.NewJobRank{NodeID: nodes[rank].ID, Rule: p.rule, Vendors: svc.Job.GPUs.Vendors, MinMemoryBytes: svc.Job.GPUs.MinMemoryBytes(),
			Models: models[rank]}
		for _, index := range p.gpus {
			r.Cards = append(r.Cards, approw.JobCard{Index: index})
		}
		withCards = withCards || len(r.Cards) > 0 || r.Rule != nil
		in.Ranks = append(in.Ranks, r)
	}
	in.Cards = in.Ranks[0].Cards
	if len(nodes) > 1 {
		ids := make([]uint, 0, len(nodes))
		for _, node := range nodes {
			ids = append(ids, node.ID)
		}
		if _, err := s.planRanks(ids, withCards); err != nil {
			return dto.AppJobRun{}, err
		}
	}
	created, err := s.storeRun(js, &in, svc, nodes, func() (approw.JobRunCreated, error) { return js.CreateAppJobRun(in) })
	if err != nil {
		return dto.AppJobRun{}, s.claimError(err, nodes)
	}
	s.removals.addRuns(created.Pruned)
	return s.jobRunDTO(created.Run, &names{store: s.store}, true), nil
}

// claimError answers what the claim refused.
func (s *Service) claimError(err error, nodes []approw.Node) error {
	nodeOf := func(rank int) approw.Node { return nodes[min(max(rank, 0), len(nodes)-1)] }
	var busy *approw.CardClaimError
	var short *approw.CardsShortError
	var mismatch *approw.RankCardsMismatchError
	var limit *approw.WaitLimitError
	switch {
	case errors.As(err, &busy):
		node := nodeOf(busy.Rank)
		params := map[string]any{"node": node.Name, "gpu_index": busy.Index, "reason": busy.Reason}
		if len(nodes) > 1 {
			params["rank"] = busy.Rank
		}
		if busy.Reason == approw.CardVendor || busy.Reason == approw.CardMemory {
			return messages.NewProductError(messages.ErrorAppJobCardIneligible,
				fmt.Sprintf("card %d of node %s cannot run the job (%s)", busy.Index, node.Name, busy.Reason), params)
		}
		return messages.NewProductError(messages.ErrorAppJobCardBusy,
			fmt.Sprintf("card %d of node %s is not idle (%s)", busy.Index, node.Name, busy.Reason), params)
	case errors.As(err, &short):
		node := nodeOf(short.Rank)
		params := map[string]any{"node": node.Name, "want": short.Want, "idle": short.Idle}
		if len(nodes) > 1 {
			params["rank"] = short.Rank
		}
		return messages.NewProductError(messages.ErrorAppJobCardsShort,
			fmt.Sprintf("node %s has %d idle cards the job can use; the run needs %d", node.Name, short.Idle, short.Want), params)
	case errors.As(err, &mismatch):
		return messages.NewProductError(messages.ErrorAppJobRankGPUsMismatch,
			fmt.Sprintf("rank %d holds %d cards where rank 0 holds %d; every rank holds as many", mismatch.Rank, mismatch.Given, mismatch.Want),
			map[string]any{"rank": mismatch.Rank, "given": mismatch.Given, "want": mismatch.Want})
	case errors.Is(err, approw.ErrMasterPortTaken):
		return messages.NewProductError(messages.ErrorAppPortsExhausted,
			"node "+nodes[0].Name+" has no free port for the run",
			map[string]any{"node": nodes[0].Name, "start": s.ports.Start, "end": s.ports.End})
	case errors.As(err, &limit):
		return messages.NewProductError(messages.ErrorAppJobWaitLimit,
			fmt.Sprintf("%d job runs already wait for cards (%s)", limit.Limit, limit.Scope),
			map[string]any{"scope": limit.Scope, "limit": limit.Limit})
	case errors.Is(err, approw.ErrNotFound):
		return instanceNotFound("")
	}
	return err
}

// gpusInvalid refuses a card selection: reason both_forms (gpu_indexes and
// gpus given), rule (not a rule), count (a count below what the job needs)
// or equalize (equalize on a count rule).
func gpusInvalid(svc *appspec.Service, reason, message string) error {
	return messages.NewProductError(messages.ErrorAppJobGPUsInvalid, message,
		map[string]any{"min": svc.Job.GPUs.Min, "reason": reason})
}

// cardRule reads a rule of the request for svc's job; nil for none.
func cardRule(svc *appspec.Service, gpus []int, rule *dto.AppJobGPURule) (*approw.CardRule, error) {
	if rule == nil {
		return nil, nil
	}
	if len(gpus) > 0 {
		return nil, gpusInvalid(svc, "both_forms", "give either gpu_indexes or gpus, not both")
	}
	min := svc.Job.GPUs.Min
	switch strings.TrimSpace(rule.Rule) {
	case approw.CardRuleAllIdle:
		if rule.Count != 0 {
			return nil, gpusInvalid(svc, "count", "the all_idle rule takes no count")
		}
		return &approw.CardRule{Kind: approw.CardRuleAllIdle, Min: min, Equalize: rule.Equalize}, nil
	case approw.CardRuleCount:
		if rule.Equalize {
			return nil, gpusInvalid(svc, "equalize", "equalize applies to the all_idle rule only")
		}
		if rule.Count < max(min, 1) {
			return nil, gpusInvalid(svc, "count", fmt.Sprintf("job %s needs a count of at least %d cards", svc.Name, max(min, 1)))
		}
		return &approw.CardRule{Kind: approw.CardRuleCount, Count: rule.Count, Min: min}, nil
	}
	return nil, gpusInvalid(svc, "rule", "rule "+rule.Rule+" is not all_idle or count")
}

// runNode is the node a run asks for (the instance's own when none is
// named), if it can take the run now.
func (s *Service) runNode(inst approw.Instance, spec *appspec.Spec, nodeUUID string) (approw.Node, error) {
	ineligible := func(name, reason string) error {
		return messages.NewProductError(messages.ErrorAppJobNodeIneligible, "node "+name+" cannot run the job ("+reason+")",
			map[string]any{"node": name, "reason": reason})
	}
	var node approw.Node
	var err error
	if nodeUUID == "" {
		node, err = s.store.AppNodeByID(inst.NodeID)
	} else {
		node, err = s.store.AppNodeByUUID(nodeUUID)
	}
	if errors.Is(err, approw.ErrNotFound) {
		return approw.Node{}, ineligible(nodeUUID, jobNodeMissing)
	}
	if err != nil {
		return approw.Node{}, err
	}
	candidates, storage, err := s.jobNodes(inst, spec)
	if err != nil {
		return approw.Node{}, err
	}
	if spec.Data == nil || inst.StorageID == 0 {
		candidates = []approw.Node{node}
	}
	if reason := s.jobNodeReason(inst, spec, storage, node, candidates); reason != "" {
		return approw.Node{}, ineligible(node.Name, reason)
	}
	return node, nil
}
