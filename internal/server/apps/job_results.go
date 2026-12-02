package apps

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// NodeJobResults is the node read model of job results: for each card of
// the node, the checks about it of the newest run that reported any,
// across apps, read from the newest limit checks about the node's cards
// (the store's default when 0). A node that does not exist is NOT_FOUND.
func (s *Service) NodeJobResults(ctx context.Context, nodeUUID string, limit int) (dto.AppNodeJobResults, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppNodeJobResults{}, err
	}
	node, err := s.store.AppNodeByUUID(nodeUUID)
	if errors.Is(err, approw.ErrNotFound) {
		return dto.AppNodeJobResults{}, messages.NewProductError(messages.ErrorNotFound, "no node "+nodeUUID, map[string]any{"node": nodeUUID})
	}
	if err != nil {
		return dto.AppNodeJobResults{}, err
	}
	checks, err := js.AppNodeGPUChecks(node.ID, limit)
	if err != nil {
		return dto.AppNodeJobResults{}, err
	}
	out := dto.AppNodeJobResults{NodeUUID: node.UUID, GPUs: []dto.AppNodeGPUJobResult{}}
	n := &names{store: s.store}
	at := map[int]int{} // card -> its entry in out.GPUs
	for _, c := range checks {
		i, ok := at[c.GPUIndex]
		if !ok {
			inst, _ := n.instance(c.InstanceID)
			i = len(out.GPUs)
			at[c.GPUIndex] = i
			out.GPUs = append(out.GPUs, dto.AppNodeGPUJobResult{GPUIndex: c.GPUIndex, RunID: c.RunID, InstanceID: c.InstanceID,
				InstanceName: inst.Name, App: c.App, Job: c.Job, RecordedAt: c.RecordedAt, Checks: []dto.AppJobResultCheck{}})
		}
		out.GPUs[i].Checks = append(out.GPUs[i].Checks, checkDTO(c.Check))
	}
	return out, nil
}
