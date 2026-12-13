package apps

import (
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// What a node is told about its job runs: for each run with a rank on it
// that has not ended, that rank rendered from its app's compose file as the
// instance's resident service is (the same data directories), and each
// kept run that has, by ID, so the node keeps its container (its logs) and
// starts nothing for it.

// Environment variables set in every job run's container: the run's ID, so
// a job can name what it writes into the data directory after the run; the
// host device indexes of its cards, comma-separated in the order its
// container sees them (so it reports the GPU numbers the console shows);
// the name of the node it runs on; and the seconds between the SIGTERM of
// a cancel and the SIGKILL (the run's cancel_grace_seconds), so a job sizes
// its checkpoint to the grace rather than copying the number into code.
const (
	EnvJobRunID       = "GPUWORKS_JOB_RUN_ID"
	EnvJobGPUIndexes  = "GPUWORKS_GPU_INDEXES"
	EnvJobNodeName    = "GPUWORKS_NODE_NAME"
	EnvJobCancelGrace = "GPUWORKS_CANCEL_GRACE_SECONDS"
)

// jobNodeLostAfter is how long a rank's node may stay unseen before the
// rank fails with proto.ErrorAppJobNodeLost (and with it the run, whose
// other ranks are canceled, its cards going when they have ended): the wait
// a lost node's replicas are given before they move
// (planning.DefaultNodeReplaceAfter).
var jobNodeLostAfter = 10 * time.Minute

// jobSweepEvery is how often the runs on offline nodes are looked at.
var jobSweepEvery = time.Minute

// renderJobRun is what the node of rank runs for run: the job's service
// with the instance's data directories and the run's parameters substituted
// (appspec Resolve), each parameter in the environment under its own name
// as well, and the cards the rank holds. A rank of a run over several nodes
// also gets the rank variables, substituted and in the environment, and its
// plan's network selection and container options (plan nil for a
// single-node run).
func renderJobRun(app approw.App, spec *appspec.Spec, inst approw.Instance, run approw.JobRun, rank approw.JobRank, plan *rankPlan, node jobNode) (proto.AppJobRun, error) {
	svc, ok := spec.Service(run.Job)
	if !ok || svc.Job == nil {
		return proto.AppJobRun{}, messages.NewProductError(messages.ErrorAppJobNotFound, "app "+app.Name+" has no job "+run.Job,
			map[string]any{"app": app.Name, "job": run.Job})
	}
	if err := requireGrants(app, spec); err != nil {
		return proto.AppJobRun{}, err
	}
	given := make(map[string]string, len(run.Params))
	for _, p := range run.Params {
		given[p.Name] = p.Value
	}
	values := jobValues(app.Name, spec, inst)
	values.ConsoleURL = node.consoleURL
	if plan != nil {
		values.Rank = &plan.values
	}
	endpointEnv := endpointValues(svc, rank.EndpointPort, node.tokens, &values)
	modelBinds, modelValues := modelMounts(svc, rank)
	values.Models = modelValues
	resolved, problems := spec.Resolve(svc.Name, values, given)
	if len(problems) > 0 {
		return proto.AppJobRun{}, unresolved(problems)
	}
	out := jobRunHeader(run, rank)
	out.Image, out.Entrypoint, out.Command = resolved.Image, resolved.Entrypoint, resolved.Command
	out.HostNetwork = svc.JobHostNetwork()
	out.ShmBytes = resolved.ShmBytes
	out.Privileged = svc.Privileged
	out.EndpointPort, out.ModelMounts = rank.EndpointPort, modelBinds
	env := map[string]string{}
	if plan != nil {
		// The network's selection first: the file's own environment may
		// set any of it otherwise, as a deployment's template may.
		maps.Copy(env, plan.env)
	}
	maps.Copy(env, endpointEnv)
	for _, e := range resolved.Environment {
		env[e.Name] = e.Value
	}
	// Parameters, a model parameter's derived variables and the rank
	// variables reach the job as variables of their own name, whether or
	// not the file's environment names them.
	for _, p := range run.Params {
		if _, set := env[p.Name]; !set {
			env[p.Name] = p.Value
		}
	}
	for name, m := range modelValues {
		for k, v := range map[string]string{appspec.ModelPathVariable(name): m.Path, appspec.ModelNameVariable(name): m.Name} {
			if _, set := env[k]; !set {
				env[k] = v
			}
		}
	}
	if svc.Job.RDMA {
		// The verbs devices and their limits, as a rank on a host RDMA
		// network gets them, without full privilege.
		out.DockerArgs = appendMissingArgs(out.DockerArgs, node.rdmaArgs)
	}
	if plan != nil {
		for name, value := range rankEnv(plan.values) {
			if _, set := env[name]; !set {
				env[name] = value
			}
		}
		out.DockerArgs = appendMissingArgs(append([]string(nil), plan.dockerArgs...), out.DockerArgs)
	}
	env[EnvJobRunID] = run.ID
	indexes := make([]string, 0, len(rank.Cards))
	for _, c := range rank.Cards {
		indexes = append(indexes, strconv.Itoa(c.Index))
	}
	env[EnvJobGPUIndexes], env[EnvJobNodeName] = strings.Join(indexes, ","), node.name
	env[EnvJobCancelGrace] = strconv.Itoa(out.CancelGraceSeconds)
	out.Env = env
	for _, b := range resolved.Binds {
		out.Mounts = append(out.Mounts, proto.AppMount{StorageID: inst.StorageID, Rel: b.Source, Target: b.Target, ReadOnly: b.ReadOnly})
	}
	identified := true
	for _, c := range rank.Cards {
		out.GPUIndexes = append(out.GPUIndexes, c.Index)
		out.GPUIdents = append(out.GPUIdents, c.Ident)
		identified = identified && c.Ident != ""
	}
	if !identified {
		out.GPUIdents = nil
	}
	return out, nil
}

// rankPlan is one rank of a run over several nodes as its body renders it.
type rankPlan struct {
	values     appspec.RankValues
	env        map[string]string
	dockerArgs []string
}

// jobRunHeader is what every body of rank of run says: who it is and what
// the server knows of its course. A rank is done once it or its run has
// ended, started once its container was seen running; it is to stop when
// the run is being canceled, whether a cancel was asked for or another rank
// failed; and the ranks of a run over several nodes wait for each other
// until every one has its image.
func jobRunHeader(run approw.JobRun, rank approw.JobRank) proto.AppJobRun {
	out := proto.AppJobRun{
		ID: run.ID, Instance: run.InstanceID, App: run.App, Job: run.Job,
		Done:    proto.AppJobRunFinal(run.State) || proto.AppJobRunFinal(rank.State),
		Started: rank.StartedAt != nil, Cancel: run.State == proto.AppJobCanceling,
		CancelGraceSeconds: run.CancelGraceSeconds,
	}
	if out.CancelGraceSeconds <= 0 {
		out.CancelGraceSeconds = proto.DefaultAppJobCancelGrace
	}
	if run.MultiNode() {
		out.Rank, out.Ranks = rank.Rank, len(run.Ranks)
		out.WaitForRanks = !allRanksReady(run)
	}
	return out
}

// runRank is run's rank on node; a run read without its ranks (an ended
// one) reads as its own rank 0.
func runRank(run approw.JobRun, nodeID uint) approw.JobRank {
	if rank, ok := run.RankOn(nodeID); ok {
		return rank
	}
	return approw.JobRank{NodeID: run.NodeID, State: run.State, StartedAt: run.StartedAt, Cards: run.Cards}
}

// desiredRun is the body of run's rank on node. A run or rank that has
// ended is sent by ID (Done). One whose app was imported again with other
// content is sent as it was started when the rank's container has run (the
// node adopts it and never creates another), and the rank fails
// APP_JOB_CONTENT_CHANGED when it has not: the content it was created from
// is gone. A file that no longer resolves, a network the ranks no longer
// share, or an image no rule lets the node pull fail a rank that has not
// started the same way; on a run over several nodes the others are then
// canceled. c caches what one pass over runs reads.
func (s *Service) desiredRun(js JobStore, run approw.JobRun, nodeID uint, c *renderCache) proto.AppJobRun {
	rank := runRank(run, nodeID)
	if proto.AppJobRunFinal(run.State) || proto.AppJobRunFinal(rank.State) {
		return jobRunHeader(run, rank)
	}
	end := func(code, message string) proto.AppJobRun {
		if _, err := js.EndAppJobRunRank(run.ID, rank.Rank, proto.AppJobFailed, code, message); err != nil {
			s.log.Warn("end job run rank", "run", run.ID, "rank", rank.Rank, "err", err)
		}
		rank.State = proto.AppJobFailed
		return jobRunHeader(run, rank)
	}
	inst, err := s.store.AppInstanceByID(run.InstanceID)
	if err != nil {
		return end(messages.ErrorAppInstanceNotFound, "the run's app instance is gone")
	}
	app, spec, err := c.ofRun(inst, run)
	switch {
	case errors.Is(err, approw.ErrVersionNotKept):
		if rank.StartedAt != nil {
			return jobRunHeader(run, rank)
		}
		return end(proto.ErrorAppJobContentChanged, "the version of the app the run was created from is no longer kept")
	case err != nil:
		return end(messages.ErrorAppNotInstalled, "the run's app is not installed")
	}
	var plan *rankPlan
	if run.MultiNode() {
		if plan, err = c.planRank(run, rank); err != nil {
			if rank.StartedAt != nil {
				// Its container exists: the node adopts it, whatever
				// the network says now.
				return jobRunHeader(run, rank)
			}
			return end(codeOf(err, messages.ErrorAppJobComputeGroup), err.Error())
		}
	}
	out, err := renderJobRun(app, spec, inst, run, rank, plan, c.jobNode(run.ID, rank.NodeID))
	if err != nil {
		return end(codeOf(err, messages.ErrorAppSpecUnresolved), err.Error())
	}
	if rank.StartedAt == nil && s.plan != nil && strings.TrimSpace(out.Image) != "" {
		candidates, pullErr := s.plan(rank.NodeID, out.Image, s.store.ImageCopies(out.Image, spec.ImageSourcesFor(out.Image)))
		if pullErr != nil {
			return end(proto.ErrorAppImagePull, pullErr.Error())
		}
		out.ImagePullCandidates = candidates
	}
	return out
}

// codeOf is err's product code, fallback for an error without one.
func codeOf(err error, fallback string) string {
	var product *messages.ProductError
	if errors.As(err, &product) {
		return product.Code()
	}
	return fallback
}

// planRank plans rank of a run over several nodes: its address and network
// on the network its nodes share now, and rank 0's address and the run's
// master port to meet at. The run's ranks are planned once per pass.
func (c *renderCache) planRank(run approw.JobRun, rank approw.JobRank) (*rankPlan, error) {
	planned, ok := c.plans[run.ID]
	if !ok {
		planned.plans, planned.err = c.s.planRanks(run.NodeIDs(), run.GPUCount > 0)
		c.plans[run.ID] = planned
	}
	plans, err := planned.plans, planned.err
	if err != nil {
		return nil, err
	}
	if rank.Rank < 0 || rank.Rank >= len(plans) {
		return nil, fmt.Errorf("run %s has no rank %d", run.ID, rank.Rank)
	}
	own := plans[rank.Rank]
	return &rankPlan{
		values: appspec.RankValues{
			NNodes: len(plans), NodeRank: rank.Rank, NodeAddr: own.Address,
			MasterAddr: plans[0].Address, MasterPort: run.MasterPort,
		},
		env: own.Env, dockerArgs: own.DockerArgs,
	}, nil
}

// renderCache holds what one pass over runs reads once: each app, and the
// ranks of each run over several nodes as the network plans them.
type renderCache struct {
	s     *Service
	apps  map[string]installedEntry
	plans map[string]plannedRanks
	names map[uint]approw.Node
}

// jobNode is what a rank's body needs of its node and the server: the
// node's name, the console's address as the node knows it, the run's
// endpoint tokens and the RDMA options.
type jobNode struct {
	name, consoleURL string
	tokens           RunTokens
	rdmaArgs         []string
}

// jobNode is run's view of node id, the node read once per pass.
func (c *renderCache) jobNode(runID string, id uint) jobNode {
	node, ok := c.names[id]
	if !ok {
		if c.names == nil {
			c.names = map[uint]approw.Node{}
		}
		node, _ = c.s.store.AppNodeByID(id)
		c.names[id] = node
	}
	return jobNode{name: node.Name, consoleURL: node.ServerURL, tokens: c.s.runTokens(runID), rdmaArgs: c.s.rdmaArgs}
}

// appendMissingArgs appends to args the options of extra (flag, value
// pairs) args does not hold already.
func appendMissingArgs(args, extra []string) []string {
	have := map[string]bool{}
	for i := 0; i+1 < len(args); i += 2 {
		have[args[i]+"\x00"+args[i+1]] = true
	}
	for i := 0; i+1 < len(extra); i += 2 {
		if !have[extra[i]+"\x00"+extra[i+1]] {
			args = append(args, extra[i], extra[i+1])
		}
	}
	return args
}

type installedEntry struct {
	app  approw.App
	spec *appspec.Spec
	err  error
}

type plannedRanks struct {
	plans []RankPlan
	err   error
}

func (s *Service) newRenderCache() *renderCache {
	return &renderCache{s: s, apps: map[string]installedEntry{}, plans: map[string]plannedRanks{}}
}

// ofRun is the content a run was created from, read once per pass: its
// instance's version when that is the run's (by digest), else the kept
// version of the app with the run's digest (a run created before an
// upgrade keeps the content it was created with); approw.ErrVersionNotKept
// when the app no longer keeps it.
func (c *renderCache) ofRun(inst approw.Instance, run approw.JobRun) (approw.App, *appspec.Spec, error) {
	key := inst.App + "@" + run.ContentDigest
	if e, ok := c.apps[key]; ok {
		return e.app, e.spec, e.err
	}
	app, spec, err := c.s.ofRunAt(inst, run)
	c.apps[key] = installedEntry{app, spec, err}
	return app, spec, err
}

// NodeJobRuns is the AppJobRuns of a node's full desired state: one indexed
// read of the node's ranks and their runs, each rendered. The caller sends
// them only to an agent that runs jobs.
func (s *Service) NodeJobRuns(nodeID uint) ([]proto.AppJobRun, error) {
	js, err := s.jobStore()
	if err != nil {
		return nil, nil
	}
	runs, err := js.AppJobRunsForNode(nodeID)
	if err != nil {
		return nil, err
	}
	c := s.newRenderCache()
	out := make([]proto.AppJobRun, 0, len(runs))
	for _, run := range runs {
		if run.Waiting() {
			continue // no node has a waiting run
		}
		out = append(out, s.desiredRun(js, run, nodeID, c))
	}
	return out, nil
}

// pushJobRun sends one run to the node of each of its ranks. A node offline
// now, or one whose agent runs no jobs, gets it with its next full desired
// state.
func (s *Service) pushJobRun(id string) error {
	js, err := s.jobStore()
	if err != nil {
		return nil
	}
	run, err := js.AppJobRunByID(id)
	if errors.Is(err, approw.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if run.Waiting() {
		return nil // its nodes get it once it is claimed
	}
	c := s.newRenderCache()
	var failed []string
	for _, nodeID := range run.NodeIDs() {
		node, err := s.store.AppNodeByID(nodeID)
		if err != nil {
			if !errors.Is(err, approw.ErrNotFound) {
				failed = append(failed, err.Error())
			}
			continue
		}
		if !s.nodes.Online(node.UUID) || !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppJobs) {
			continue
		}
		body := s.desiredRun(js, run, nodeID, c)
		if err := s.nodes.PushToNode(node.UUID, proto.StateUpdate{AppJobRuns: []proto.AppJobRun{body}}); err != nil {
			failed = append(failed, node.Name+": "+err.Error())
		}
	}
	if len(failed) > 0 {
		return errors.New("send job run " + id + ": " + strings.Join(failed, "; "))
	}
	return nil
}

// jobEvent acts on one job run change: a run created, canceled, or whose
// ranks need their bodies again (they may start, or a rank failed) is sent
// to its nodes; a deleted one was removed by its deleter. A send that fails
// is retried (failed, keyed by the event key).
func (s *Service) jobEvent(key, reason string, failed map[string]bool) {
	id := strings.TrimPrefix(key, "jobrun:")
	switch reason {
	case approw.ChangeJobRunCreated, approw.ChangeJobRunCanceled, approw.ChangeJobRunRanks:
		if err := s.pushJobRun(id); err != nil {
			s.log.Warn("send job run to its nodes", "run", id, "err", err)
			failed[key] = true
		}
		if reason != approw.ChangeJobRunCreated {
			s.cancelUnreachableByID(id)
		}
	case approw.ChangeJobRunStatus:
		// The bus coalesces a backlog by key, newest first, so a ranks
		// change can arrive as the status change that followed it: what the
		// ranks are owed is read from the run itself.
		if err := s.pushIfRanksOwed(id); err != nil {
			s.log.Warn("send job run to its nodes", "run", id, "err", err)
			failed[key] = true
		}
	case approw.ChangeJobRunDeleted:
		delete(failed, key)
	}
}

// pushIfRanksOwed sends a run to its nodes when their bodies changed since
// they were sent: it is being canceled (a cancel coalesced into the status
// report after it, such as the first pull report, must still reach the
// node), or every rank of a run over several nodes is ready and not all
// have started. Sending again is harmless: a node keeps a body it has.
func (s *Service) pushIfRanksOwed(id string) error {
	js, err := s.jobStore()
	if err != nil {
		return nil
	}
	run, err := js.AppJobRunByID(id)
	if errors.Is(err, approw.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if proto.AppJobRunFinal(run.State) {
		return nil
	}
	if run.State == proto.AppJobCanceling || (run.MultiNode() && run.StartedAt == nil && allRanksReady(run)) {
		if err := s.pushJobRun(id); err != nil {
			return err
		}
		s.cancelUnreachableByID(id)
	}
	return nil
}

// cancelUnreachableByID ends the ranks of a canceling run that their nodes
// never took up and cannot take up now.
func (s *Service) cancelUnreachableByID(id string) {
	js, err := s.jobStore()
	if err != nil {
		return
	}
	run, err := js.AppJobRunByID(id)
	if err != nil || run.State != proto.AppJobCanceling || !run.MultiNode() {
		return
	}
	s.cancelUnreachable(js, run)
}

// retryKey sends again what a failed event was about: a job run or an
// instance.
func (s *Service) retryKey(key string) error {
	if id, ok := strings.CutPrefix(key, workspaceKeyPrefix); ok {
		return s.pushWorkspace(id)
	}
	if id, ok := strings.CutPrefix(key, "jobrun:"); ok {
		return s.pushJobRun(id)
	}
	return s.push(key)
}

// sweepJobRuns ends the ranks whose node is gone: deleted, or offline and
// unseen for jobNodeLostAfter, counted from no earlier than since (when
// this server started watching, so a restart of the server does not make
// every offline node lost at once). A run over several nodes whose ranks
// have not all run within jobStartTimeout of its creation fails with its
// first rank that has not. The run then follows its ranks (its other ranks
// canceled, its cards released when all have ended). It reads the runs that
// have not ended, with their ranks, through the state index.
func (s *Service) sweepJobRuns(now, since time.Time) {
	js, err := s.jobStore()
	if err != nil {
		return
	}
	runs, err := js.ActiveAppJobRuns()
	if err != nil {
		s.log.Warn("read job runs that have not ended", "err", err)
		return
	}
	lost := map[uint]string{} // node ID -> why it is lost ("" when it is not)
	for _, run := range runs {
		if run.Waiting() {
			continue // it holds nothing on any node; its deadline ends it
		}
		ranks := run.Ranks
		if len(ranks) == 0 {
			ranks = []approw.JobRank{runRank(run, run.NodeID)}
		}
		for _, rank := range ranks {
			if proto.AppJobRunFinal(rank.State) {
				continue
			}
			why, seen := lost[rank.NodeID]
			if !seen {
				why = s.nodeLost(js, rank.NodeID, run.UpdatedAt, now, since)
				lost[rank.NodeID] = why
			}
			if why != "" {
				s.endLost(js, run, rank.Rank, why)
			}
		}
		s.checkStart(js, run, now)
	}
}

// nodeLost says why a node is lost ("" when it is not): deleted, or offline
// and unseen for jobNodeLostAfter, counted from no earlier than since.
func (s *Service) nodeLost(js JobStore, nodeID uint, updated, now, since time.Time) string {
	node, err := s.store.AppNodeByID(nodeID)
	if errors.Is(err, approw.ErrNotFound) {
		return "the run's node was deleted"
	}
	if err != nil || s.nodes.Online(node.UUID) {
		return ""
	}
	seen, err := js.AppNodeLastSeen(node.ID)
	if err != nil {
		return ""
	}
	at := updated
	if seen != nil {
		at = *seen
	}
	if at.Before(since) {
		at = since
	}
	if now.Sub(at) >= jobNodeLostAfter {
		return "node " + node.Name + " has been offline since " + at.UTC().Format(time.RFC3339)
	}
	return ""
}

// checkStart fails a run over several nodes whose ranks have not all run
// within jobStartTimeout of its creation: the first rank that has not fails
// with proto.ErrorAppJobStartTimeout, and the others are canceled.
func (s *Service) checkStart(js JobStore, run approw.JobRun, now time.Time) {
	if !run.MultiNode() || run.StartedAt != nil || run.State == proto.AppJobCanceling || now.Sub(run.CreatedAt) < jobStartTimeout {
		return
	}
	for _, rank := range run.Ranks {
		if rank.StartedAt != nil || proto.AppJobRunFinal(rank.State) {
			continue
		}
		message := fmt.Sprintf("rank %d was not running %s after the run was created", rank.Rank, jobStartTimeout)
		if _, err := js.EndAppJobRunRank(run.ID, rank.Rank, proto.AppJobFailed, proto.ErrorAppJobStartTimeout, message); err != nil {
			s.log.Warn("end a job run that did not start in time", "run", run.ID, "rank", rank.Rank, "err", err)
		}
		return
	}
}

func (s *Service) endLost(js JobStore, run approw.JobRun, rank int, message string) {
	if _, err := js.EndAppJobRunRank(run.ID, rank, proto.AppJobFailed, proto.ErrorAppJobNodeLost, message); err != nil {
		s.log.Warn("end job run rank on a lost node", "run", run.ID, "rank", rank, "err", err)
	}
}
