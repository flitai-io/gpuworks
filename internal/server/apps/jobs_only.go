package apps

import (
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// An instance of an app with only jobs runs no container: it is a named data
// location its jobs run against. Its state is approw.StateJobsOnly, set by
// the server; it has no ports, no entry and nothing to start, stop or
// restart. An app imported again with a resident service gives its
// instances a new generation, and the next send renders it as any other.

// markJobsOnly records that inst runs no container and returns it so.
func (s *Service) markJobsOnly(inst approw.Instance) approw.Instance {
	if _, err := s.store.SetAppServerState(inst.ID, approw.StateJobsOnly, "", ""); err != nil {
		s.log.Warn("mark app instance jobs only", "app", inst.ID, "err", err)
		return inst
	}
	inst.State, inst.Code, inst.Message = approw.StateJobsOnly, "", ""
	return inst
}

// hasResident refuses an action on an instance whose app has only jobs
// (APP_JOBS_ONLY): there is no container to start, stop or restart.
func (s *Service) hasResident(id string) error {
	inst, err := s.instance(id)
	if err != nil {
		return err
	}
	_, spec, err := s.installed(inst.App)
	if err != nil {
		return err
	}
	if spec.Resident() == nil {
		return messages.NewProductError(messages.ErrorAppJobsOnly,
			"app "+inst.App+" has only jobs; instance "+inst.Name+" runs no container to start, stop or restart",
			map[string]any{"app": inst.App, "name": inst.Name})
	}
	return nil
}

// pushJobsOnly settles an instance whose app has (now) only jobs: its state
// reads jobs_only and its node removes a container an earlier content left.
func (s *Service) pushJobsOnly(inst approw.Instance, nodeUUID string, caps []string) error {
	changed, err := s.store.SetAppServerState(inst.ID, approw.StateJobsOnly, "", "")
	if err != nil || !changed || !hasCap(caps, proto.CapApps) {
		return err
	}
	return s.nodes.PushToNode(nodeUUID, proto.StateUpdate{RemovedApps: []string{inst.ID}})
}

// deleteInstance deletes an instance with its ended job runs when the store
// keeps job runs, the instance alone otherwise.
func (s *Service) deleteInstance(id string) (approw.Instance, []approw.PrunedJobRun, error) {
	if js, err := s.jobStore(); err == nil {
		return js.DeleteAppInstanceWithRuns(id)
	}
	row, err := s.store.DeleteAppInstance(id)
	return row, nil, err
}
