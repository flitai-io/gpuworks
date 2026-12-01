package apps

import (
	"errors"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// What a node is told about its job runs: each run that has not ended,
// rendered from its app's compose file as the instance's resident service
// is (the same data directories), and each kept run that has, by ID, so the
// node keeps its container (its logs) and starts nothing for it.

// EnvJobRunID is set in every job run's container to the run's ID, so a job
// can name what it writes into the data directory after the run.
const EnvJobRunID = "GPUWORKS_JOB_RUN_ID"

// jobNodeLostAfter is how long a run's node may stay unseen before the run
// fails with proto.ErrorAppJobNodeLost and its cards go: the wait a lost
// node's replicas are given before they move (planning.DefaultNodeReplaceAfter).
var jobNodeLostAfter = 10 * time.Minute

// jobSweepEvery is how often the runs on offline nodes are looked at.
var jobSweepEvery = time.Minute

// renderJobRun is what run's node runs for it: the job's service with the
// instance's data directories and the run's parameters substituted
// (appspec Resolve), each parameter in the environment under its own name
// as well, and the cards the run holds.
func renderJobRun(app approw.App, spec *appspec.Spec, inst approw.Instance, run approw.JobRun) (proto.AppJobRun, error) {
	svc, ok := spec.Service(run.Job)
	if !ok || svc.Job == nil {
		return proto.AppJobRun{}, messages.NewProductError(messages.ErrorAppJobNotFound, "app "+app.Name+" has no job "+run.Job,
			map[string]any{"app": app.Name, "job": run.Job})
	}
	given := make(map[string]string, len(run.Params))
	for _, p := range run.Params {
		given[p.Name] = p.Value
	}
	resolved, problems := spec.Resolve(svc.Name, jobValues(app.Name, spec, inst), given)
	if len(problems) > 0 {
		return proto.AppJobRun{}, unresolved(problems)
	}
	out := jobRunHeader(run)
	out.Image, out.Entrypoint, out.Command = resolved.Image, resolved.Entrypoint, resolved.Command
	out.HostNetwork = svc.Job.Network == appspec.NetworkHost
	env := map[string]string{}
	for _, e := range resolved.Environment {
		env[e.Name] = e.Value
	}
	// Parameters reach the job as variables of their own name, whether or
	// not the file's environment names them (it names each one it uses).
	for _, p := range run.Params {
		if _, set := env[p.Name]; !set {
			env[p.Name] = p.Value
		}
	}
	env[EnvJobRunID] = run.ID
	out.Env = env
	for _, b := range resolved.Binds {
		out.Mounts = append(out.Mounts, proto.AppMount{StorageID: inst.StorageID, Rel: b.Source, Target: b.Target, ReadOnly: b.ReadOnly})
	}
	identified := true
	for _, c := range run.Cards {
		out.GPUIndexes = append(out.GPUIndexes, c.Index)
		out.GPUIdents = append(out.GPUIdents, c.Ident)
		identified = identified && c.Ident != ""
	}
	if !identified {
		out.GPUIdents = nil
	}
	return out, nil
}

// jobRunHeader is what every body of run says: who it is and what the
// server knows of its course.
func jobRunHeader(run approw.JobRun) proto.AppJobRun {
	return proto.AppJobRun{
		ID: run.ID, Instance: run.InstanceID, App: run.App, Job: run.Job,
		Done:    proto.AppJobRunFinal(run.State),
		Started: run.StartedAt != nil, Cancel: run.State == proto.AppJobCanceling,
		CancelGraceSeconds: proto.DefaultAppJobCancelGrace,
	}
}

// desiredRun is run's body for its node. A run that has ended is sent by ID
// (Done). One whose app was imported again with other content is sent as
// it was started when its container has run (the node adopts it and never
// creates another), and ends APP_JOB_CONTENT_CHANGED when it has not: the
// content it was created from is gone. A file that no longer resolves, or an
// image no rule lets the node pull, ends a run that has not started the same
// way. installed caches the apps read for one node's runs.
func (s *Service) desiredRun(js JobStore, run approw.JobRun, installed func(string) (approw.App, *appspec.Spec, error)) proto.AppJobRun {
	if proto.AppJobRunFinal(run.State) {
		return jobRunHeader(run)
	}
	end := func(code, message string) proto.AppJobRun {
		if _, err := js.EndAppJobRun(run.ID, proto.AppJobFailed, code, message); err != nil {
			s.log.Warn("end job run", "run", run.ID, "err", err)
		}
		run.State = proto.AppJobFailed
		return jobRunHeader(run)
	}
	inst, err := s.store.AppInstanceByID(run.InstanceID)
	if err != nil {
		return end(messages.ErrorAppInstanceNotFound, "the run's app instance is gone")
	}
	app, spec, err := installed(inst.App)
	if err != nil {
		return end(messages.ErrorAppNotInstalled, "the run's app is not installed")
	}
	if contentDigest(app.Compose) != run.ContentDigest {
		if run.StartedAt != nil {
			return jobRunHeader(run)
		}
		return end(proto.ErrorAppJobContentChanged, "the app was imported again with other content before the job started")
	}
	out, err := renderJobRun(app, spec, inst, run)
	if err != nil {
		code := messages.ErrorAppSpecUnresolved
		var product *messages.ProductError
		if errors.As(err, &product) {
			code = product.Code()
		}
		return end(code, err.Error())
	}
	if run.StartedAt == nil && s.plan != nil && strings.TrimSpace(out.Image) != "" {
		candidates, pullErr := s.plan(run.NodeID, out.Image, s.store.ImageCopies(out.Image, spec.ImageSources))
		if pullErr != nil {
			return end(proto.ErrorAppImagePull, pullErr.Error())
		}
		out.ImagePullCandidates = candidates
	}
	return out
}

// installedCache reads each app once for one pass over runs.
func (s *Service) installedCache() func(string) (approw.App, *appspec.Spec, error) {
	type entry struct {
		app  approw.App
		spec *appspec.Spec
		err  error
	}
	seen := map[string]entry{}
	return func(name string) (approw.App, *appspec.Spec, error) {
		if e, ok := seen[name]; ok {
			return e.app, e.spec, e.err
		}
		app, spec, err := s.installed(name)
		seen[name] = entry{app, spec, err}
		return app, spec, err
	}
}

// NodeJobRuns is the AppJobRuns of a node's full desired state: one indexed
// read of the node's runs, each rendered. The caller sends them only to an
// agent that runs jobs.
func (s *Service) NodeJobRuns(nodeID uint) ([]proto.AppJobRun, error) {
	js, err := s.jobStore()
	if err != nil {
		return nil, nil
	}
	runs, err := js.AppJobRunsForNode(nodeID)
	if err != nil {
		return nil, err
	}
	installed := s.installedCache()
	out := make([]proto.AppJobRun, 0, len(runs))
	for _, run := range runs {
		out = append(out, s.desiredRun(js, run, installed))
	}
	return out, nil
}

// pushJobRun sends one run to its node. A node offline now, or one whose
// agent runs no jobs, gets it with its next full desired state.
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
	node, err := s.store.AppNodeByID(run.NodeID)
	if err != nil {
		return err
	}
	if !s.nodes.Online(node.UUID) || !hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppJobs) {
		return nil
	}
	body := s.desiredRun(js, run, s.installedCache())
	return s.nodes.PushToNode(node.UUID, proto.StateUpdate{AppJobRuns: []proto.AppJobRun{body}})
}

// jobEvent acts on one job run change: a run created or canceled is sent to
// its node; a deleted one was removed by its deleter. A send that fails is
// retried (failed, keyed by the event key).
func (s *Service) jobEvent(key, reason string, failed map[string]bool) {
	id := strings.TrimPrefix(key, "jobrun:")
	switch reason {
	case approw.ChangeJobRunCreated, approw.ChangeJobRunCanceled:
		if err := s.pushJobRun(id); err != nil {
			s.log.Warn("send job run to its node", "run", id, "err", err)
			failed[key] = true
		}
	case approw.ChangeJobRunDeleted:
		delete(failed, key)
	}
}

// retryKey sends again what a failed event was about: a job run or an
// instance.
func (s *Service) retryKey(key string) error {
	if id, ok := strings.CutPrefix(key, "jobrun:"); ok {
		return s.pushJobRun(id)
	}
	return s.push(key)
}

// sweepJobRuns ends the runs whose node is gone: deleted, or offline and
// unseen for jobNodeLostAfter, counted from no earlier than since (when
// this server started watching, so a restart of the server does not make
// every offline node lost at once). Their cards are released with the end.
// It reads the runs that have not ended, through the state index.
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
	for _, run := range runs {
		node, err := s.store.AppNodeByID(run.NodeID)
		if errors.Is(err, approw.ErrNotFound) {
			s.endLost(js, run, "the run's node was deleted")
			continue
		}
		if err != nil || s.nodes.Online(node.UUID) {
			continue
		}
		seen, err := js.AppNodeLastSeen(node.ID)
		if err != nil {
			continue
		}
		at := run.UpdatedAt
		if seen != nil {
			at = *seen
		}
		if at.Before(since) {
			at = since
		}
		if now.Sub(at) >= jobNodeLostAfter {
			s.endLost(js, run, "node "+node.Name+" has been offline since "+at.UTC().Format(time.RFC3339))
		}
	}
}

func (s *Service) endLost(js JobStore, run approw.JobRun, message string) {
	if _, err := js.EndAppJobRun(run.ID, proto.AppJobFailed, proto.ErrorAppJobNodeLost, message); err != nil {
		s.log.Warn("end job run on a lost node", "run", run.ID, "err", err)
	}
}
