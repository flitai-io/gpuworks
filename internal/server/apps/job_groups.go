package apps

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Run groups (docs/how-to/run-apps.md "Run groups"): runs an instance's
// app (or an administrator) created under one name, listed, canceled and
// summarized together. The platform attaches no order to them.

func jobGroupNotFound(instanceID, group string) error {
	return messages.NewProductError(messages.ErrorAppJobGroupNotFound, "instance "+instanceID+" has no run in group "+group,
		map[string]any{"id": instanceID, "group": group})
}

// JobRunGroup summarizes one run group of an instance.
func (s *Service) JobRunGroup(ctx context.Context, instanceID, group string) (dto.AppJobRunGroup, error) {
	if _, err := s.instance(instanceID); err != nil {
		return dto.AppJobRunGroup{}, err
	}
	return s.jobRunGroup(instanceID, group)
}

func (s *Service) jobRunGroup(instanceID, group string) (dto.AppJobRunGroup, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppJobRunGroup{}, err
	}
	if !ValidJobGroup(group) {
		return dto.AppJobRunGroup{}, jobGroupInvalid(group)
	}
	g, err := js.AppJobRunGroup(instanceID, group)
	if errors.Is(err, approw.ErrNotFound) {
		return dto.AppJobRunGroup{}, jobGroupNotFound(instanceID, group)
	}
	if err != nil {
		return dto.AppJobRunGroup{}, err
	}
	out := dto.AppJobRunGroup{Group: g.Name, InstanceID: instanceID, Counts: g.Counts,
		FirstCreatedAt: g.FirstCreated, LastCreatedAt: g.LastCreated, LastFinishedAt: g.LastFinished}
	for state, n := range g.Counts {
		out.Total += n
		if !proto.AppJobRunFinal(state) {
			out.Active += n
		}
	}
	return out, nil
}

// CancelJobRunGroup asks every run of a group that has not ended to end,
// in one transaction, each as CancelJobRun would (a run no node ever had,
// nor can have now, is canceled at once), and returns the runs it asked
// and the group after.
func (s *Service) CancelJobRunGroup(ctx context.Context, instanceID, group string) (dto.AppJobRunGroupCancel, error) {
	if _, err := s.instance(instanceID); err != nil {
		return dto.AppJobRunGroupCancel{}, err
	}
	return s.cancelJobRunGroup(instanceID, group)
}

func (s *Service) cancelJobRunGroup(instanceID, group string) (dto.AppJobRunGroupCancel, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppJobRunGroupCancel{}, err
	}
	if !ValidJobGroup(group) {
		return dto.AppJobRunGroupCancel{}, jobGroupInvalid(group)
	}
	active, err := js.ActiveAppJobRunsInGroup(instanceID, group)
	if err != nil {
		return dto.AppJobRunGroupCancel{}, err
	}
	ids := make([]string, 0, len(active))
	immediate := map[string]bool{}
	for _, run := range active {
		ids = append(ids, run.ID)
		now := run.State == proto.AppJobPending
		for _, rank := range run.Ranks {
			now = now && rank.State == proto.AppJobPending && s.rankUnreachable(rank)
		}
		immediate[run.ID] = now
	}
	canceled := []string{}
	if len(ids) > 0 {
		changed, err := js.CancelAppJobRuns(instanceID, ids, immediate)
		if err != nil {
			return dto.AppJobRunGroupCancel{}, err
		}
		canceled = append(canceled, changed...)
		for _, id := range changed {
			if immediate[id] {
				continue
			}
			if run, err := js.AppJobRunByID(id); err == nil && run.MultiNode() {
				s.cancelUnreachable(js, run)
			}
		}
	}
	summary, err := s.jobRunGroup(instanceID, group)
	if err != nil {
		return dto.AppJobRunGroupCancel{}, err
	}
	return dto.AppJobRunGroupCancel{Canceled: canceled, Group: summary}, nil
}
