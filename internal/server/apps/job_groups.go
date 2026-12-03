package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/bus"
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
	out, _, err := s.readJobRunGroup(instanceID, group)
	return out, err
}

// readJobRunGroup is jobRunGroup with the IDs of the group's runs.
func (s *Service) readJobRunGroup(instanceID, group string) (dto.AppJobRunGroup, []string, error) {
	js, err := s.jobStore()
	if err != nil {
		return dto.AppJobRunGroup{}, nil, err
	}
	if !ValidJobGroup(group) {
		return dto.AppJobRunGroup{}, nil, jobGroupInvalid(group)
	}
	g, err := js.AppJobRunGroup(instanceID, group)
	if errors.Is(err, approw.ErrNotFound) {
		return dto.AppJobRunGroup{}, nil, jobGroupNotFound(instanceID, group)
	}
	if err != nil {
		return dto.AppJobRunGroup{}, nil, err
	}
	out := dto.AppJobRunGroup{Group: g.Name, InstanceID: instanceID, Counts: g.Counts,
		FirstCreatedAt: g.FirstCreated, LastCreatedAt: g.LastCreated, LastFinishedAt: g.LastFinished, Verdicts: map[string]int{}}
	verdicts := make([]string, 0, len(g.Verdicts))
	for verdict, n := range g.Verdicts {
		out.Verdicts[verdict] = n
		verdicts = append(verdicts, verdict)
	}
	out.Verdict = appspec.WorstVerdict(verdicts...)
	for state, n := range g.Counts {
		out.Total += n
		if !proto.AppJobRunFinal(state) {
			out.Active += n
		}
	}
	out.Marker = groupMarker(out)
	return out, g.RunIDs, nil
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

// groupMarker is an opaque string that changes whenever the summary does:
// its counts, its verdict counts and its first, last and last finished
// times.
func groupMarker(g dto.AppJobRunGroup) string {
	states := make([]string, 0, len(g.Counts))
	for state, n := range g.Counts {
		states = append(states, fmt.Sprintf("%s=%d", state, n))
	}
	for verdict, n := range g.Verdicts {
		states = append(states, fmt.Sprintf("verdict:%s=%d", verdict, n))
	}
	sort.Strings(states)
	finished := ""
	if g.LastFinishedAt != nil {
		finished = g.LastFinishedAt.UTC().Format(time.RFC3339Nano)
	}
	sum := sha256.Sum256([]byte(strings.Join(states, ",") + "|" + g.FirstCreatedAt.UTC().Format(time.RFC3339Nano) + "|" +
		g.LastCreatedAt.UTC().Format(time.RFC3339Nano) + "|" + finished))
	return hex.EncodeToString(sum[:8])
}

// Bounds of a run group's long poll.
const MaxGroupWaitSeconds = 60

// WaitJobRunGroup is JobRunGroup that, while the summary's marker is still
// since, waits up to wait for it to change: it listens to the job run
// changes on the bus (no polling) and reads the group again only after a
// change that may be the group's (one of its runs, or a run created, which
// may have joined it); other runs' changes cost a map lookup, not a read.
// It answers once the marker differs or the wait ends.
func (s *Service) WaitJobRunGroup(ctx context.Context, instanceID, group, since string, wait time.Duration) (dto.AppJobRunGroup, error) {
	if _, err := s.instance(instanceID); err != nil {
		return dto.AppJobRunGroup{}, err
	}
	wait = min(wait, MaxGroupWaitSeconds*time.Second)
	if since == "" || wait <= 0 || s.bus == nil {
		return s.jobRunGroup(instanceID, group)
	}
	sub := s.bus.Subscribe(64, approw.Topic)
	defer sub.Close()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		g, ids, err := s.readJobRunGroup(instanceID, group)
		if err != nil || g.Marker != since {
			return g, err
		}
		runs := make(map[string]bool, len(ids))
		for _, id := range ids {
			runs[approw.JobRunKey(id)] = true
		}
		for relevant := false; !relevant; {
			select {
			case <-ctx.Done():
				return g, nil
			case <-timer.C:
				return g, nil
			case ev := <-sub.C():
				relevant = groupMayChange(ev, runs)
			}
		}
		// Coalesce what arrived meanwhile: one read for a burst.
		for drained := false; !drained; {
			select {
			case <-sub.C():
			default:
				drained = true
			}
		}
	}
}

// groupMayChange reports whether a change on approw.Topic may change the
// summary of the group whose runs' bus keys are runs: a change of one of
// them, or a run created (its ID is new, so whether it joined the group
// takes a read).
func groupMayChange(ev bus.Event, runs map[string]bool) bool {
	if runs[ev.Key] {
		return true
	}
	return ev.Reason == approw.ChangeJobRunCreated && strings.HasPrefix(ev.Key, approw.JobRunKey(""))
}
