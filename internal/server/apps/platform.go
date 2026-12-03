package apps

import (
	"context"
	"fmt"
	"sort"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// The platform API for apps (docs/reference/app-format.md "Platform API"):
// an instance whose app declares x-gpuworks.platform: [jobs], and was
// granted it, starts and manages its own job runs at
// ${GPUWORKS_PLATFORM_URL}/v1/. The handler (package appplatform)
// authenticates the instance; the methods here are the console's, scoped
// to that instance: an app sees and acts on its own instance's runs only,
// and a run of another instance is answered as one that does not exist.

// PlatformPathPrefix is where an app reaches the platform API below its
// node-local endpoint: ${GPUWORKS_PLATFORM_URL} is
// http://127.0.0.1:<endpoint port>/platform.
const PlatformPathPrefix = "/platform"

// MaxAppActiveRuns bounds the runs one instance has started through the
// platform API that have not ended. It is checked before the claim, so
// requests at once may pass it by a few.
var MaxAppActiveRuns = 64

// PlatformNodes are the nodes this instance's jobs can run on at all (they
// hold its data, are online and run jobs), each with every card and
// whether it is idle now, and the network groups it is in: what an app
// plans a run with. Node-scoped reads, as the job options make.
func (s *Service) PlatformNodes(ctx context.Context, instanceID string) ([]dto.AppPlatformNode, error) {
	js, err := s.jobStore()
	if err != nil {
		return nil, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return nil, err
	}
	_, spec, err := s.installed(inst.App)
	if err != nil {
		return nil, err
	}
	nodes, storage, err := s.jobNodes(inst, spec)
	if err != nil {
		return nil, err
	}
	out := []dto.AppPlatformNode{}
	var ids []uint
	for _, node := range nodes {
		if s.jobNodeReason(inst, spec, storage, node, nodes) != "" {
			continue
		}
		cards, err := js.AppJobNodeCards(node.ID)
		if err != nil {
			return nil, err
		}
		item := dto.AppPlatformNode{NodeUUID: node.UUID, NodeName: node.Name, Online: true, GPUs: []dto.AppPlatformGPU{}, NetworkGroups: []string{}}
		for _, c := range cards {
			if item.AcceleratorVendor == "" {
				item.AcceleratorVendor = c.Vendor
			}
			item.GPUs = append(item.GPUs, dto.AppPlatformGPU{Index: c.Index, Name: c.Name, MemoryBytes: c.MemoryBytes, Idle: c.Busy == ""})
		}
		out = append(out, item)
		ids = append(ids, node.ID)
	}
	if s.ranks != nil && len(ids) > 0 {
		_, byNode, err := s.ranks.NetworkGroups(ids)
		if err != nil {
			return nil, err
		}
		for i := range out {
			out[i].NetworkGroups = append(out[i].NetworkGroups, byNode[ids[i]].Groups...)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].NodeName < out[j].NodeName })
	return out, nil
}

// PlatformCreateJobRun starts a run for the app of instanceID, as the
// console would, recorded as created by the app (for the account userID it
// serves, 0 when it named none). An instance with MaxAppActiveRuns runs it
// started that have not ended is refused (APP_PLATFORM_RUNS_LIMIT).
func (s *Service) PlatformCreateJobRun(ctx context.Context, instanceID string, req dto.AppJobRunCreateRequest, userID uint) (dto.AppJobRun, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppJobRun{}, err
	}
	inst, err := s.instance(instanceID)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	active, err := js.ActiveAppJobRunsVia(inst.ID, approw.CreatedViaApp)
	if err != nil {
		return dto.AppJobRun{}, err
	}
	if active >= MaxAppActiveRuns {
		return dto.AppJobRun{}, messages.NewProductError(messages.ErrorAppPlatformRunsLimit,
			fmt.Sprintf("instance %s already has %d runs it started that have not ended", inst.Name, active),
			map[string]any{"name": inst.Name, "limit": MaxAppActiveRuns})
	}
	return s.createJobRun(ctx, inst, req, jobRunOrigin{via: approw.CreatedViaApp, userID: userID})
}

// ownRun loads a run of instanceID; any other run is APP_JOB_RUN_NOT_FOUND,
// as one that does not exist.
func (s *Service) ownRun(instanceID, id string) (JobStore, approw.JobRun, error) {
	js, run, err := s.jobRun(id)
	if err != nil {
		return nil, approw.JobRun{}, err
	}
	if run.InstanceID != instanceID {
		return nil, approw.JobRun{}, jobRunNotFound(id)
	}
	return js, run, nil
}

// PlatformJobRun returns one run of the instance.
func (s *Service) PlatformJobRun(ctx context.Context, instanceID, id string) (dto.AppJobRun, error) {
	if _, _, err := s.ownRun(instanceID, id); err != nil {
		return dto.AppJobRun{}, err
	}
	return s.JobRun(ctx, id)
}

// PlatformCancelJobRun cancels one run of the instance.
func (s *Service) PlatformCancelJobRun(ctx context.Context, instanceID, id string) (dto.AppJobRun, error) {
	if _, _, err := s.ownRun(instanceID, id); err != nil {
		return dto.AppJobRun{}, err
	}
	return s.CancelJobRun(ctx, id)
}

// PlatformDeleteJobRun deletes one ended run of the instance.
func (s *Service) PlatformDeleteJobRun(ctx context.Context, instanceID, id string) error {
	if _, _, err := s.ownRun(instanceID, id); err != nil {
		return err
	}
	return s.DeleteJobRun(ctx, id)
}

// PlatformJobRunNodeUUID is the node of one rank of a run of the instance,
// for its logs.
func (s *Service) PlatformJobRunNodeUUID(ctx context.Context, instanceID, id string, rank int) (string, error) {
	if _, _, err := s.ownRun(instanceID, id); err != nil {
		return "", err
	}
	return s.JobRunNodeUUID(ctx, id, rank)
}

// platformStates are the run states a listing may filter on.
var platformStates = []string{proto.AppJobWaiting, proto.AppJobPending, proto.AppJobPulling, proto.AppJobRunning, proto.AppJobCanceling,
	proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled}

// ValidJobRunState reports whether state is a run state a listing filters
// on.
func ValidJobRunState(state string) bool {
	for _, s := range platformStates {
		if s == state {
			return true
		}
	}
	return false
}
