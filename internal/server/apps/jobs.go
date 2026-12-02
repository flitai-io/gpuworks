package apps

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Job runs (docs/how-to/run-apps.md, ADR 0096): one execution of an app's
// job against an instance's data, on idle cards the run holds exclusively
// until it ends. The run's cards are rows of its own (the ledger reads them
// beside the instances); the node runs one container per run and reports
// its exit code.

// JobStore is what job runs read and write. *store.Store satisfies it; the
// service reaches it through its Store (jobStore), so a store without job
// runs serves apps without them.
type JobStore interface {
	CreateAppJobRun(in approw.NewJobRun) (approw.JobRunCreated, error)
	AppJobRunByID(id string) (approw.JobRun, error)
	AppJobRunsForInstance(instanceID string, limit int, before string) ([]approw.JobRun, error)
	AppJobRunsForNode(nodeID uint) ([]approw.JobRun, error)
	ActiveAppJobRuns() ([]approw.JobRun, error)
	CancelAppJobRun(id string, immediate bool) (approw.JobRun, bool, error)
	EndAppJobRun(id, state, code, message string) (bool, error)
	EndAppJobRunRank(id string, rank int, state, code, message string) (bool, error)
	AppJobMasterPorts(nodeID uint) (map[int]bool, error)
	DeleteAppJobRun(id string) (approw.JobRun, error)
	DeleteAppInstanceWithRuns(id string) (approw.Instance, []approw.PrunedJobRun, error)
	AppJobNodeCards(nodeID uint) ([]approw.NodeCard, error)
	AppNodeLastSeen(nodeID uint) (*time.Time, error)
}

// errNoJobStore: the service's store keeps no job runs.
var errNoJobStore = errors.New("job runs are not available on this server")

func (s *Service) jobStore() (JobStore, error) {
	js, ok := s.store.(JobStore)
	if !ok {
		return nil, errNoJobStore
	}
	return js, nil
}

// Paging of an instance's runs.
const (
	DefaultJobRunPage = 50
	MaxJobRunPage     = 200
)

// jobParamValueMax bounds one parameter value (the column's size).
const jobParamValueMax = 1024

// Why a node cannot take a run (dto.AppJobNodeOption.Reason, and the
// reason of APP_JOB_NODE_INELIGIBLE).
const (
	jobNodeMissing = "missing"
	jobNodeOffline = "offline"
	jobNodeAgent   = "agent"
	jobNodeStorage = "storage"
	jobNodeLocal   = "local"
	jobNodeCards   = "cards"
)

func newJobRunID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "jobrun-" + hex.EncodeToString(b[:]), nil
}

// contentDigest is the sha256 (hex) of an app's compose file: which content
// a run was created from.
func contentDigest(compose string) string {
	sum := sha256.Sum256([]byte(compose))
	return hex.EncodeToString(sum[:])
}

func jobRunNotFound(id string) error {
	return messages.NewProductError(messages.ErrorAppJobRunNotFound, "no job run "+id, map[string]any{"id": id})
}

// job is the instance's app, its spec and the job named name, or why not.
func (s *Service) job(inst approw.Instance, name string) (approw.App, *appspec.Spec, *appspec.Service, error) {
	app, spec, err := s.installed(inst.App)
	if err != nil {
		return approw.App{}, nil, nil, err
	}
	svc, ok := spec.Service(strings.TrimSpace(name))
	if !ok || svc.Job == nil {
		return approw.App{}, nil, nil, messages.NewProductError(messages.ErrorAppJobNotFound,
			"app "+app.Name+" has no job "+strconv.Quote(name), map[string]any{"app": app.Name, "job": name})
	}
	if svc.Gateway {
		return approw.App{}, nil, nil, messages.NewProductError(messages.ErrorAppJobGatewayUnsupported,
			"job "+svc.Name+" asks for gateway access, which job runs do not get yet", map[string]any{"job": svc.Name})
	}
	return app, spec, svc, nil
}

// jobValues are the platform's values for a run of a job against inst: the
// instance's data directories, as its resident service binds them.
func jobValues(app string, spec *appspec.Spec, inst approw.Instance) appspec.Values {
	var v appspec.Values
	if spec.Data != nil {
		v.AppData, v.InstanceData = AppDataRel(app), InstanceDataRel(app, inst.ID)
	}
	return v
}

// jobNodes are the nodes that can hold the instance's data, as a run sees
// them: any online node for an app that keeps none; the instance's own node
// for data on a local storage; the nodes where the shared storage is ready
// and writable otherwise.
func (s *Service) jobNodes(inst approw.Instance, spec *appspec.Spec) ([]approw.Node, approw.Storage, error) {
	if spec.Data == nil || inst.StorageID == 0 {
		nodes, err := s.store.OnlineAppNodes()
		return nodes, approw.Storage{}, err
	}
	storage, err := s.store.AppStorage(inst.StorageID)
	if err != nil {
		return nil, approw.Storage{}, err
	}
	if !proto.StorageShared(storage.Type) {
		node, err := s.store.AppNodeByID(inst.NodeID)
		if err != nil {
			return nil, storage, err
		}
		return []approw.Node{node}, storage, nil
	}
	nodes, err := s.store.AppStorageNodes(inst.StorageID)
	return nodes, storage, err
}

// jobNodeReason is why node cannot take a run against inst now ("" when it
// can), apart from its cards.
func (s *Service) jobNodeReason(inst approw.Instance, spec *appspec.Spec, storage approw.Storage, node approw.Node, candidates []approw.Node) string {
	switch {
	case !s.nodes.Online(node.UUID):
		return jobNodeOffline
	case !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppJobs):
		return jobNodeAgent
	case spec.Data == nil || inst.StorageID == 0:
		return ""
	case !proto.StorageShared(storage.Type) && node.ID != inst.NodeID:
		return jobNodeLocal
	case !containsNode(candidates, node.ID):
		return jobNodeStorage
	}
	return ""
}

// JobOptions is what the form that starts a run of job needs: the job's
// parameters and every node that can hold the instance's data, each with its
// idle cards and why it cannot take the run, when it cannot. Eligibility is
// decided here, never by the client.
func (s *Service) JobOptions(ctx context.Context, instanceID, job string) (dto.AppJobOptions, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppJobOptions{}, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppJobOptions{}, err
	}
	_, spec, svc, err := s.job(inst, job)
	if err != nil {
		return dto.AppJobOptions{}, err
	}
	nodes, storage, err := s.jobNodes(inst, spec)
	if err != nil {
		return dto.AppJobOptions{}, err
	}
	out := dto.AppJobOptions{Job: jobDTO(svc), GPUsMin: svc.Job.GPUs.Min, GPUsOptional: svc.Job.GPUs.Min == 0,
		NodesMin: svc.Job.Nodes.Min, NodesMax: svc.Job.Nodes.Max,
		NetworkGroups: []dto.AppJobNetworkGroup{}, Nodes: make([]dto.AppJobNodeOption, 0, len(nodes))}
	for _, node := range nodes {
		opt := dto.AppJobNodeOption{NodeUUID: node.UUID, NodeName: node.Name, Cards: []dto.AppJobCard{}, NetworkGroups: []string{}}
		opt.Reason = s.jobNodeReason(inst, spec, storage, node, nodes)
		if opt.Reason == "" {
			cards, err := js.AppJobNodeCards(node.ID)
			if err != nil {
				return dto.AppJobOptions{}, err
			}
			for _, c := range cards {
				if c.Busy == "" {
					opt.Cards = append(opt.Cards, dto.AppJobCard{Index: c.Index, Name: c.Name, MemoryBytes: c.MemoryBytes})
				}
			}
			if len(opt.Cards) < svc.Job.GPUs.Min {
				opt.Reason = jobNodeCards
			}
		}
		opt.Eligible = opt.Reason == ""
		out.Nodes = append(out.Nodes, opt)
	}
	if err := s.rankOptions(svc, &out, nodes); err != nil {
		return dto.AppJobOptions{}, err
	}
	return out, nil
}

// paramsInvalid answers parameters with problems: 422 with each problem.
type paramsInvalid struct {
	*messages.ProductError
	Problems []dto.AppProblem
}

func (e *paramsInvalid) Unwrap() error { return e.ProductError }

// FieldProblems are the field-level problems, for the response body.
func (e *paramsInvalid) FieldProblems() []dto.AppProblem { return e.Problems }

// checkGPUs checks the cards a run names: no index twice, none negative, at
// least the job's minimum.
func checkGPUs(job *appspec.Service, indexes []int) error {
	seen := map[int]bool{}
	for _, index := range indexes {
		if index < 0 || seen[index] {
			return messages.NewProductError(messages.ErrorAppJobGPUsInvalid,
				fmt.Sprintf("card %d is named twice or is not a device index", index),
				map[string]any{"min": job.Job.GPUs.Min, "given": len(indexes), "gpu_index": index})
		}
		seen[index] = true
	}
	if len(indexes) < job.Job.GPUs.Min {
		return messages.NewProductError(messages.ErrorAppJobGPUsInvalid,
			fmt.Sprintf("job %s needs at least %d cards; %d given", job.Name, job.Job.GPUs.Min, len(indexes)),
			map[string]any{"min": job.Job.GPUs.Min, "given": len(indexes)})
	}
	return nil
}

// resolveRun checks the parameters through appspec (types, ranges, options,
// required, unknown names) and returns what the run is given, defaults
// included, in name order.
func resolveRun(app approw.App, spec *appspec.Spec, svc *appspec.Service, inst approw.Instance, given map[string]string) (appspec.Resolved, []approw.JobParam, error) {
	resolved, problems := spec.Resolve(svc.Name, jobValues(app.Name, spec, inst), given)
	for name, value := range given {
		if len(value) > jobParamValueMax || !utf8.ValidString(value) {
			problems = append(problems, appspec.Problem{Path: "params." + name, Code: appspec.CodeParamValue,
				Params:  map[string]string{"param": name},
				Message: fmt.Sprintf("the value of %s is not valid UTF-8 text of at most %d bytes", name, jobParamValueMax)})
		}
	}
	if len(problems) > 0 {
		sort.SliceStable(problems, func(i, j int) bool { return problems[i].Path < problems[j].Path })
		return appspec.Resolved{}, nil, &paramsInvalid{
			ProductError: messages.NewProductError(messages.ErrorAppJobParamsInvalid,
				fmt.Sprintf("the job's parameters have %d problems", len(problems)), map[string]any{"count": len(problems)}),
			Problems: problemsDTO(problems),
		}
	}
	var params []approw.JobParam
	for _, p := range svc.Job.Params {
		value, ok := given[p.Name]
		if !ok && p.Default != nil {
			value = *p.Default
		}
		params = append(params, approw.JobParam{Name: p.Name, Value: value})
	}
	return resolved, params, nil
}

// CreateJobRun starts a run of a job against an instance's data: it checks
// the parameters, the nodes and the cards, and stores the run with every
// rank's cards claimed in one transaction, which refuses a card that is no
// longer idle (APP_JOB_CARD_BUSY): of two requests for one card, exactly
// one wins, and a run over several nodes gets all its cards or none. A run
// over several nodes is also planned on the network its nodes share (the
// planner refuses nodes that share none) and holds a port of rank 0's node
// for its ranks to meet at. Its creation then sends it to its nodes.
func (s *Service) CreateJobRun(ctx context.Context, instanceID string, req dto.AppJobRunCreateRequest) (dto.AppJobRun, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppJobRun{}, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppJobRun{}, err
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
	id, err := newJobRunID()
	if err != nil {
		return dto.AppJobRun{}, err
	}
	in := approw.NewJobRun{
		ID: id, InstanceID: inst.ID, App: app.Name, Job: svc.Name, NodeID: nodes[0].ID, GPUCount: len(ps[0].gpus),
		Image: resolved.Image, ContentDigest: contentDigest(app.Compose), Params: params,
	}
	for rank, p := range ps {
		r := approw.NewJobRank{NodeID: nodes[rank].ID}
		for _, index := range p.gpus {
			r.Cards = append(r.Cards, approw.JobCard{Index: index})
		}
		in.Ranks = append(in.Ranks, r)
	}
	in.Cards = in.Ranks[0].Cards
	var created approw.JobRunCreated
	if len(nodes) > 1 {
		ids := make([]uint, 0, len(nodes))
		for _, node := range nodes {
			ids = append(ids, node.ID)
		}
		if _, err := s.planRanks(ids, len(ps[0].gpus) > 0); err != nil {
			return dto.AppJobRun{}, err
		}
		// The master port is picked and held under the lock instance ports
		// are given out under, so neither takes the other's.
		s.placeMu.Lock()
		in.MasterPort, err = s.pickMasterPort(nodes[0])
		if err == nil {
			created, err = js.CreateAppJobRun(in)
		}
		s.placeMu.Unlock()
	} else {
		created, err = js.CreateAppJobRun(in)
	}
	var busy *approw.CardClaimError
	switch {
	case errors.As(err, &busy):
		node := nodes[min(busy.Rank, len(nodes)-1)]
		params := map[string]any{"node": node.Name, "gpu_index": busy.Index, "reason": busy.Reason}
		if len(nodes) > 1 {
			params["rank"] = busy.Rank
		}
		return dto.AppJobRun{}, messages.NewProductError(messages.ErrorAppJobCardBusy,
			fmt.Sprintf("card %d of node %s is not idle (%s)", busy.Index, node.Name, busy.Reason), params)
	case errors.Is(err, approw.ErrMasterPortTaken):
		return dto.AppJobRun{}, messages.NewProductError(messages.ErrorAppPortsExhausted,
			"node "+nodes[0].Name+" has no free port for the run's ranks to meet at",
			map[string]any{"node": nodes[0].Name, "start": s.ports.Start, "end": s.ports.End})
	case errors.Is(err, approw.ErrNotFound):
		return dto.AppJobRun{}, instanceNotFound(inst.ID)
	case err != nil:
		return dto.AppJobRun{}, err
	}
	s.removeRunContainers(created.Pruned)
	return s.jobRunDTO(created.Run, &names{store: s.store}), nil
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

// JobRuns lists an instance's runs, newest first: up to limit
// (DefaultJobRunPage when 0, at most MaxJobRunPage), after the run before.
func (s *Service) JobRuns(ctx context.Context, instanceID string, limit int, before string) ([]dto.AppJobRun, error) {
	js, err := s.jobStore()
	if err != nil {
		return nil, err
	}
	if _, err := s.instance(instanceID); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultJobRunPage
	}
	limit = min(limit, MaxJobRunPage)
	if before != "" && !proto.ValidAppJobRunID(before) {
		return nil, jobRunNotFound(before)
	}
	runs, err := js.AppJobRunsForInstance(instanceID, limit, before)
	if errors.Is(err, approw.ErrNotFound) {
		return nil, jobRunNotFound(before)
	}
	if err != nil {
		return nil, err
	}
	n := &names{store: s.store}
	out := make([]dto.AppJobRun, 0, len(runs))
	for _, run := range runs {
		out = append(out, s.jobRunDTO(run, n))
	}
	return out, nil
}

// jobRun loads a run for a caller.
func (s *Service) jobRun(id string) (JobStore, approw.JobRun, error) {
	js, err := s.jobStore()
	if err != nil {
		return nil, approw.JobRun{}, err
	}
	if !proto.ValidAppJobRunID(id) {
		return nil, approw.JobRun{}, jobRunNotFound(id)
	}
	run, err := js.AppJobRunByID(id)
	if errors.Is(err, approw.ErrNotFound) {
		return nil, approw.JobRun{}, jobRunNotFound(id)
	}
	return js, run, err
}

// JobRun returns one run.
func (s *Service) JobRun(ctx context.Context, id string) (dto.AppJobRun, error) {
	_, run, err := s.jobRun(id)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	return s.jobRunDTO(run, &names{store: s.store}), nil
}

// CancelJobRun asks a run to end: the node of each rank sends the job
// SIGTERM, waits the grace (proto.DefaultAppJobCancelGrace) and kills it;
// the run ends canceled once every rank has. A run no node has been able
// to take up yet (offline, or an agent without job runs) is canceled at
// once, and so is each rank of a run over several nodes whose node never
// took it up and cannot now. A run that has ended is returned as it is.
func (s *Service) CancelJobRun(ctx context.Context, id string) (dto.AppJobRun, error) {
	js, run, err := s.jobRun(id)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	if !proto.AppJobRunFinal(run.State) {
		immediate := run.State == proto.AppJobPending
		for _, rank := range run.Ranks {
			immediate = immediate && rank.State == proto.AppJobPending && s.rankUnreachable(rank)
		}
		if run, _, err = js.CancelAppJobRun(id, immediate); err != nil {
			return dto.AppJobRun{}, err
		}
		if !immediate && run.MultiNode() {
			s.cancelUnreachable(js, run)
			if run, err = js.AppJobRunByID(id); err != nil {
				return dto.AppJobRun{}, err
			}
		}
	}
	return s.jobRunDTO(run, &names{store: s.store}), nil
}

// DeleteJobRun deletes a run that has ended, and tells its node to remove
// the container (and with it the logs). One that has not ended is kept
// (APP_JOB_RUN_ACTIVE).
func (s *Service) DeleteJobRun(ctx context.Context, id string) error {
	js, _, err := s.jobRun(id)
	if err != nil {
		return err
	}
	run, err := js.DeleteAppJobRun(id)
	switch {
	case errors.Is(err, approw.ErrJobRunActive):
		return messages.NewProductError(messages.ErrorAppJobRunActive, "job run "+id+" has not ended; cancel it first", map[string]any{"id": id})
	case errors.Is(err, approw.ErrNotFound):
		return jobRunNotFound(id)
	case err != nil:
		return err
	}
	s.nodes.ForgetAppProgress(id)
	s.removeRunContainers([]approw.PrunedJobRun{{ID: run.ID, NodeID: run.NodeID, NodeIDs: run.NodeIDs()}})
	return nil
}

// JobRunNodeUUID is the node one rank of a run was placed on (rank 0 for a
// single-node run), for the route that reads that rank's container's logs.
// A rank the run does not have is APP_JOB_RANK_NOT_FOUND.
func (s *Service) JobRunNodeUUID(ctx context.Context, id string, rank int) (string, error) {
	_, run, err := s.jobRun(id)
	if err != nil {
		return "", err
	}
	nodeIDs := run.NodeIDs()
	if rank < 0 || rank >= len(nodeIDs) {
		return "", messages.NewProductError(messages.ErrorAppJobRankNotFound, fmt.Sprintf("job run %s has no rank %d", id, rank),
			map[string]any{"id": id, "rank": rank})
	}
	node, err := s.store.AppNodeByID(nodeIDs[rank])
	return node.UUID, err
}

// removeRunContainers tells the nodes of deleted runs' ranks to remove
// their containers; a node offline now removes them when its full desired state,
// which no longer lists them, arrives.
func (s *Service) removeRunContainers(runs []approw.PrunedJobRun) {
	byNode := map[uint][]string{}
	for _, r := range runs {
		nodeIDs := r.NodeIDs
		if len(nodeIDs) == 0 {
			nodeIDs = []uint{r.NodeID}
		}
		for _, nodeID := range nodeIDs {
			byNode[nodeID] = append(byNode[nodeID], r.ID)
		}
	}
	for nodeID, ids := range byNode {
		node, err := s.store.AppNodeByID(nodeID)
		if err != nil || !s.nodes.Online(node.UUID) || !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppJobs) {
			continue
		}
		if err := s.nodes.PushToNode(node.UUID, proto.StateUpdate{RemovedAppJobRuns: ids}); err != nil {
			s.log.Warn("tell node to remove job run containers", "node", node.UUID, "runs", len(ids), "err", err)
		}
	}
}

// jobRunDTO is a run on the wire.
func (s *Service) jobRunDTO(run approw.JobRun, n *names) dto.AppJobRun {
	node := n.node(run.NodeID)
	out := dto.AppJobRun{
		ID: run.ID, InstanceID: run.InstanceID, App: run.App, Job: run.Job, State: run.State,
		NodeUUID: node.UUID, NodeName: node.Name, GPUCount: run.GPUCount,
		GPUIndexes: append([]int{}, run.GPUIndexes...), Params: map[string]string{},
		Image: run.Image, ContentDigest: run.ContentDigest,
		Cancelable: !proto.AppJobRunFinal(run.State) && run.State != proto.AppJobCanceling,
		Deletable:  proto.AppJobRunFinal(run.State),
		CreatedAt:  run.CreatedAt, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt, UpdatedAt: run.UpdatedAt,
		Ranks: ranksDTO(run, n), ResultURL: s.resultURL(run, n),
	}
	if run.ExitCode != nil {
		code := *run.ExitCode
		out.ExitCode = &code
	}
	for _, p := range run.Params {
		out.Params[p.Name] = p.Value
	}
	if run.State == proto.AppJobFailed {
		failedNode, rank := node, (*int)(nil)
		if run.MultiNode() && run.FailedRank != nil && *run.FailedRank < len(run.Ranks) {
			failedNode, rank = n.node(run.Ranks[*run.FailedRank].NodeID), run.FailedRank
		}
		out.Failure = failureDTO(run.Code, run.Message, run.ExitCode, failedNode.Name, rank)
	}
	if run.State == proto.AppJobPulling && s.nodes != nil {
		if progress, ok := s.nodes.AppProgress(run.ID); ok {
			out.Progress = progress
		}
	}
	return out
}
