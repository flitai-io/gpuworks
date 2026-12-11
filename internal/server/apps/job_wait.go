package apps

import (
	"errors"
	"fmt"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Waiting for cards (ADR 0152): a run created with a wait whose cards are
// not available is stored waiting and holds nothing. The service claims
// for the waiting runs, oldest first, whenever cards may have been freed
// (a job run or an inference instance changed, coalesced to one pass per
// waitPassMin) and every waitPassEvery, each claim in the store's claiming
// transaction, which treats cards an earlier waiting run wants as busy:
// the queue is first in, first out per card. A pass attempts at most
// waitClaimsPerPass claims; runs past their deadline fail
// APP_JOB_WAIT_TIMEOUT. Inference placement never waits for a job and may
// take idle cards a waiting run wants.

// Pass timing and bounds; variables so tests can shorten them.
var (
	waitPassEvery     = 15 * time.Second
	waitPassMin       = time.Second
	waitClaimsPerPass = 64
)

// groupAttribution bounds how long after a run group's first run later
// runs of the group created by the same instance, naming no user, are
// attributed to the user the first run was created for.
const groupAttribution = 7 * 24 * time.Hour

// waitDeadline is the deadline a request's wait gives (nil without one),
// or why the wait is invalid.
func waitDeadline(w *dto.AppJobRunWait, now time.Time) (*time.Time, error) {
	if w == nil {
		return nil, nil
	}
	if w.TimeoutSeconds < approw.MinWaitSeconds || w.TimeoutSeconds > approw.MaxWaitSeconds {
		return nil, messages.NewProductError(messages.ErrorAppJobWaitInvalid,
			fmt.Sprintf("wait.timeout_seconds %d is not from %d to %d", w.TimeoutSeconds, approw.MinWaitSeconds, approw.MaxWaitSeconds),
			map[string]any{"given": w.TimeoutSeconds, "min": approw.MinWaitSeconds, "max": approw.MaxWaitSeconds})
	}
	at := now.UTC().Add(time.Duration(w.TimeoutSeconds) * time.Second)
	return &at, nil
}

// groupOrigin attributes an app's run that names no user to the user its
// group's first run was created for, when that run was created by the
// same instance through the platform API with a valid on-behalf-of within
// groupAttribution: a long suite keeps its user after the forwarded
// identity expired.
func (s *Service) groupOrigin(js JobStore, inst approw.Instance, group string, origin jobRunOrigin) jobRunOrigin {
	if origin.via != approw.CreatedViaApp || origin.userID != 0 || group == "" {
		return origin
	}
	by, via, at, found, err := js.AppJobRunGroupStart(inst.ID, group)
	if err != nil {
		s.log.Warn("read a run group's first run", "instance", inst.ID, "group", group, "err", err)
		return origin
	}
	if found && via == approw.CreatedViaApp && by != 0 && time.Since(at) < groupAttribution {
		origin.userID = by
	}
	return origin
}

// checkJobAgents refuses a node whose agent cannot give the job what it
// declares: an endpoint (gateway, calls, a platform API) or a model.
func (s *Service) checkJobAgents(svc *appspec.Service, nodes []approw.Node) error {
	for _, node := range nodes {
		if reason := s.jobAgentReason(svc, node); reason != "" {
			return messages.NewProductError(messages.ErrorAppJobNodeIneligible, "node "+node.Name+" cannot run the job ("+reason+")",
				map[string]any{"node": node.Name, "reason": reason})
		}
	}
	return nil
}

// jobAgentReason is jobNodeAgent when node's agent cannot serve svc's run
// an endpoint or bind its models, "" otherwise.
func (s *Service) jobAgentReason(svc *appspec.Service, node approw.Node) string {
	caps := s.nodes.NodeCaps(node.UUID)
	if (svc.Endpoint() && !hasCap(caps, proto.CapAppJobEndpoint)) || (len(svc.Job.ModelParams()) > 0 && !hasCap(caps, proto.CapAppJobModels)) {
		return jobNodeAgent
	}
	return ""
}

// storeRun picks the ports in (with ranks rebuilt) needs - the master port
// of a run over several nodes, an endpoint port on every rank's node for a
// job that has an endpoint - and stores it through write, all under the
// lock instance ports are given out under, so neither takes the other's.
func (s *Service) storeRun(js JobStore, in *approw.NewJobRun, svc *appspec.Service, nodes []approw.Node, write func() (approw.JobRunCreated, error)) (approw.JobRunCreated, error) {
	master, endpoint := len(nodes) > 1, svc.Endpoint()
	if !master && !endpoint {
		return write()
	}
	s.placeMu.Lock()
	defer s.placeMu.Unlock()
	if err := s.pickRunPorts(in, nodes, master, endpoint); err != nil {
		return approw.JobRunCreated{}, err
	}
	return write()
}

// pickRunPorts gives in its master port and its ranks' endpoint ports, the
// first ports of the apps' range on each node no instance and no run holds;
// s.placeMu is held.
func (s *Service) pickRunPorts(in *approw.NewJobRun, nodes []approw.Node, master, endpoint bool) error {
	ranks := in.Ranks
	if len(ranks) == 0 {
		ranks = []approw.NewJobRank{{NodeID: in.NodeID, Cards: in.Cards}}
	}
	for rank, node := range nodes {
		used, err := s.usedPorts(node.ID)
		if err != nil {
			return err
		}
		pick := func() (int, error) {
			for port := s.ports.Start; port <= s.ports.End; port++ {
				if !used[port] {
					used[port] = true
					return port, nil
				}
			}
			return 0, messages.NewProductError(messages.ErrorAppPortsExhausted, "node "+node.Name+" has no free port for the run",
				map[string]any{"node": node.Name, "start": s.ports.Start, "end": s.ports.End})
		}
		if rank == 0 && master {
			if in.MasterPort, err = pick(); err != nil {
				return err
			}
		}
		if endpoint {
			if ranks[rank].EndpointPort, err = pick(); err != nil {
				return err
			}
		}
	}
	in.Ranks = ranks
	return nil
}

// claimRequest rebuilds what waiting run asks of the claim: its ranks'
// nodes, cards (named, or its stored rule with the job's minimum), the
// job's vendors and memory, its models resolved on each node now and its
// cancel grace, all from the version of the app the run was created from.
// A run whose version is no longer kept, or whose job is gone, is refused
// with the code its end carries.
func (s *Service) claimRequest(js JobStore, run approw.JobRun) (approw.NewJobRun, *appspec.Service, []approw.Node, error) {
	app, spec, err := s.ofJobRun(run)
	switch {
	case errors.Is(err, approw.ErrVersionNotKept):
		return approw.NewJobRun{}, nil, nil, messages.NewProductError(proto.ErrorAppJobContentChanged,
			"the version of the app the run was created from is no longer kept", nil)
	case errors.Is(err, approw.ErrNotFound):
		return approw.NewJobRun{}, nil, nil, instanceNotFound("")
	case err != nil:
		return approw.NewJobRun{}, nil, nil, err
	}
	svc, ok := spec.Service(run.Job)
	if !ok || svc.Job == nil {
		return approw.NewJobRun{}, nil, nil, messages.NewProductError(messages.ErrorAppJobNotFound, "app "+app.Name+" has no job "+run.Job,
			map[string]any{"app": app.Name, "job": run.Job})
	}
	in := approw.NewJobRun{ID: run.ID, InstanceID: run.InstanceID, App: run.App, Job: run.Job, NodeID: run.NodeID, GPUCount: run.GPUCount,
		CancelGraceSeconds: run.CancelGraceSeconds}
	nodes := make([]approw.Node, 0, len(run.Ranks))
	for _, rank := range run.Ranks {
		node, err := s.store.AppNodeByID(rank.NodeID)
		if err != nil {
			return approw.NewJobRun{}, nil, nil, err
		}
		nodes = append(nodes, node)
		r := approw.NewJobRank{NodeID: rank.NodeID, Vendors: svc.Job.GPUs.Vendors, MinMemoryBytes: svc.Job.GPUs.MinMemoryBytes()}
		if rank.Rule != nil {
			rule := *rank.Rule
			rule.Min = svc.Job.GPUs.Min
			r.Rule = &rule
		}
		for _, index := range rank.GPUIndexes {
			r.Cards = append(r.Cards, approw.JobCard{Index: index})
		}
		in.Ranks = append(in.Ranks, r)
	}
	return in, svc, nodes, nil
}

// passWaiting claims for the waiting runs, oldest first: a run past its
// deadline fails, any other is claimed for while the pass has attempts
// left. One read of the waiting runs (their partial index), bounded.
func (s *Service) passWaiting(now time.Time) {
	js, err := s.jobStore()
	if err != nil {
		return
	}
	runs, err := js.WaitingAppJobRuns(approw.MaxWaitingRuns)
	if err != nil {
		s.log.Warn("read waiting job runs", "err", err)
		return
	}
	attempts := 0
	for _, run := range runs {
		if run.WaitDeadline != nil && !now.Before(*run.WaitDeadline) {
			waited := int(run.WaitDeadline.Sub(run.CreatedAt).Round(time.Second).Seconds())
			if _, err := js.EndAppJobRun(run.ID, proto.AppJobFailed, proto.ErrorAppJobWaitTimeout,
				fmt.Sprintf("the run waited %d seconds for its cards and never got them", waited)); err != nil {
				s.log.Warn("end a job run whose wait ran out", "run", run.ID, "err", err)
			}
			continue
		}
		if attempts >= waitClaimsPerPass {
			continue
		}
		attempts++
		s.claimWaiting(js, run)
	}
}

// claimWaiting claims one waiting run's cards. A refusal that may pass
// leaves it waiting; one that cannot (its app changed, a model is gone, a
// node can no longer serve it) ends it failed with the refusal's code.
func (s *Service) claimWaiting(js JobStore, run approw.JobRun) {
	fail := func(err error) {
		if _, endErr := js.EndAppJobRun(run.ID, proto.AppJobFailed, codeOf(err, messages.ErrorAppJobNodeIneligible), err.Error()); endErr != nil {
			s.log.Warn("end a waiting job run", "run", run.ID, "err", endErr)
		}
	}
	in, svc, nodes, err := s.claimRequest(js, run)
	if err != nil {
		fail(err)
		return
	}
	if err := s.checkJobAgents(svc, nodes); err != nil {
		fail(err)
		return
	}
	params := run.Params
	models, err := s.runModels(js, svc, params, nodes)
	if err != nil {
		fail(err)
		return
	}
	for rank := range in.Ranks {
		in.Ranks[rank].Models = models[rank]
	}
	_, err = s.storeRun(js, &in, svc, nodes, func() (approw.JobRunCreated, error) {
		claimed, err := js.ClaimWaitingAppJobRun(in)
		return approw.JobRunCreated{Run: claimed}, err
	})
	switch {
	case err == nil, errors.Is(err, approw.ErrNotWaiting):
	case waitableClaim(err):
		// Still not its turn, or its cards are still busy.
	default:
		s.log.Warn("claim a waiting job run", "run", run.ID, "err", err)
	}
}

// waitableClaim reports whether a claim's refusal leaves a run waiting.
func waitableClaim(err error) bool {
	var busy *approw.CardClaimError
	var short *approw.CardsShortError
	var mismatch *approw.RankCardsMismatchError
	var product *messages.ProductError
	switch {
	case errors.As(err, &busy), errors.As(err, &short), errors.As(err, &mismatch), errors.Is(err, approw.ErrMasterPortTaken):
		return true
	case errors.As(err, &product):
		return product.Code() == messages.ErrorAppPortsExhausted
	}
	return false
}

// waitReason is why waiting run cannot claim its cards now, as the claim
// would meet it (nil when its turn comes with the next pass, or for a run
// that does not wait).
func (s *Service) waitReason(js JobStore, run approw.JobRun) *dto.AppJobRunFailure {
	if !run.Waiting() {
		return nil
	}
	in, _, nodes, err := s.claimRequest(js, run)
	if err != nil {
		return failureOf(err)
	}
	if blocker := js.AppJobRunWaitBlocker(in, run.CreatedAt); blocker != nil {
		return failureOf(s.claimError(blocker, nodes))
	}
	return nil
}

// failureOf is err on the wire: its product code and parameters.
func failureOf(err error) *dto.AppJobRunFailure {
	out := &dto.AppJobRunFailure{Code: codeOf(err, messages.ErrorInternal), Params: map[string]string{}, Message: err.Error()}
	var product *messages.ProductError
	if errors.As(err, &product) {
		for k, v := range product.Params() {
			out.Params[k] = fmt.Sprint(v)
		}
	}
	return out
}

// waitLimits are a job options' wait bounds and how many runs wait now.
func waitLimits(js JobStore, instanceID string) (dto.AppJobWaitLimits, error) {
	out := dto.AppJobWaitLimits{MaxTimeoutSeconds: approw.MaxWaitSeconds, DefaultTimeoutSeconds: approw.DefaultWaitSeconds, MaxPerInstance: approw.MaxWaitingRunsPerInstance, MaxPlatform: approw.MaxWaitingRuns}
	runs, err := js.WaitingAppJobRuns(approw.MaxWaitingRuns)
	if err != nil {
		return out, err
	}
	out.WaitingPlatform = len(runs)
	for _, r := range runs {
		if r.InstanceID == instanceID {
			out.WaitingInstance++
		}
	}
	out.Full = []string{}
	if out.WaitingInstance >= out.MaxPerInstance {
		out.Full = append(out.Full, approw.WaitScopeInstance)
	}
	if out.WaitingPlatform >= out.MaxPlatform {
		out.Full = append(out.Full, approw.WaitScopePlatform)
	}
	return out, nil
}
