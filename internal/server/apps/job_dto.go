package apps

import (
	"strconv"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// jobRunDTO is a run on the wire; full carries each rank's result file
// with its checks (a run's own read), otherwise only the run's verdict and
// headline (a listing).
func (s *Service) jobRunDTO(run approw.JobRun, n *names, full bool) dto.AppJobRun {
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
		CreatedVia: run.CreatedVia, Group: run.Group, ResultWarnings: []dto.AppJobRunFailure{},
	}
	if out.CreatedVia == "" {
		out.CreatedVia = approw.CreatedViaConsole
	}
	if run.CreatedBy != 0 {
		out.CreatedBy = &dto.AppJobRunUser{ID: run.CreatedBy, Username: n.username(run.CreatedBy)}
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
		if run.Code == proto.ErrorAppJobWaitTimeout && run.WaitDeadline != nil {
			// How long it waited: from its creation to its deadline, both kept.
			out.Failure.Params["seconds"] = strconv.Itoa(int(run.WaitDeadline.Sub(run.CreatedAt).Round(time.Second).Seconds()))
		}
	}
	if run.State == proto.AppJobPulling && s.nodes != nil {
		if progress, ok := s.nodes.AppProgress(run.ID); ok {
			out.Progress = progress
		}
	}
	resultsDTO(run, &out, full)
	out.CancelGraceSeconds, out.WaitDeadline, out.Models = run.CancelGraceSeconds, run.WaitDeadline, runModelsDTO(run)
	if out.CancelGraceSeconds <= 0 {
		out.CancelGraceSeconds = proto.DefaultAppJobCancelGrace
	}
	if run.Waiting() {
		since := run.CreatedAt
		out.WaitingSince, out.Cancelable = &since, true
		if js, err := s.jobStore(); err == nil {
			out.WaitReason = s.waitReason(js, run)
		}
	}
	for i := range out.Ranks {
		if i < len(run.Ranks) {
			out.Ranks[i].ProgressDetail = progressDTO(run.Ranks[i].Progress)
		}
	}
	if len(run.Ranks) > 0 {
		out.ProgressDetail = progressDTO(run.Ranks[0].Progress)
	}
	if proto.AppJobRunFinal(run.State) {
		// An ended run expects nothing more: its last estimate is not shown.
		for i := range out.Ranks {
			if p := out.Ranks[i].ProgressDetail; p != nil {
				p.ETASeconds = nil
			}
		}
		if out.ProgressDetail != nil {
			out.ProgressDetail.ETASeconds = nil
		}
	}
	return out
}

// progressDTO is a rank's latest progress on the wire, nil for none.
func progressDTO(p *approw.JobProgress) *dto.AppJobProgress {
	if p == nil {
		return nil
	}
	out := &dto.AppJobProgress{Step: p.Step, Total: p.Total, ETASeconds: p.ETASeconds, Message: text(p.Message),
		Metrics: []dto.AppJobResultMetric{}, UpdatedAt: p.UpdatedAt}
	for _, m := range p.Metrics {
		out.Metrics = append(out.Metrics, dto.AppJobResultMetric{Name: m.Name, Value: m.Value, Unit: m.Unit})
	}
	return out
}

// resultsDTO sets a run's results on the wire: each rank's file (full
// only), the run's own (rank 0's on one node; the worst verdict with rank
// 0's headline over several), and a warning for each file not taken.
func resultsDTO(run approw.JobRun, out *dto.AppJobRun, full bool) {
	var verdicts []string
	consistent := true
	for _, res := range run.Results {
		if res.Problem != nil {
			out.ResultWarnings = append(out.ResultWarnings, dto.AppJobRunFailure{
				Code:    messages.WarningAppJobResultInvalid,
				Params:  map[string]string{"rank": strconv.Itoa(res.Rank), "reason": res.Problem.Reason, "path": res.Problem.Path},
				Message: res.Problem.Error(),
			})
			continue
		}
		verdicts = append(verdicts, res.Result.Verdict)
		consistent = consistent && res.Consistent
		if full {
			for i := range out.Ranks {
				if out.Ranks[i].Rank == res.Rank {
					out.Ranks[i].Result = resultDTO(res, true)
				}
			}
		}
	}
	if len(verdicts) == 0 {
		return
	}
	rank0, ok := run.ResultFor(0)
	switch {
	case !run.MultiNode() && ok && rank0.Result != nil:
		out.Result = resultDTO(rank0, full)
	default:
		out.Result = &dto.AppJobResult{Verdict: appspec.WorstVerdict(verdicts...), Consistent: consistent, Checks: []dto.AppJobResultCheck{}}
		if ok && rank0.Result != nil {
			out.Result.Headline = headlineDTO(rank0.Result.Headline)
		}
	}
}

func resultDTO(res approw.JobRankResult, withChecks bool) *dto.AppJobResult {
	out := &dto.AppJobResult{Verdict: res.Result.Verdict, Consistent: res.Consistent, Headline: headlineDTO(res.Result.Headline),
		Checks: []dto.AppJobResultCheck{}}
	if withChecks {
		out.Checks = checksDTO(res.Result.Checks)
	}
	return out
}

func headlineDTO(h *appspec.ResultHeadline) *dto.AppJobResultHeadline {
	if h == nil {
		return nil
	}
	return &dto.AppJobResultHeadline{Label: text(h.Label), Value: h.Value, Unit: h.Unit}
}

func checksDTO(checks []appspec.ResultCheck) []dto.AppJobResultCheck {
	out := make([]dto.AppJobResultCheck, 0, len(checks))
	for _, c := range checks {
		out = append(out, checkDTO(c))
	}
	return out
}

func checkDTO(c appspec.ResultCheck) dto.AppJobResultCheck {
	out := dto.AppJobResultCheck{ID: c.ID, Status: c.Status, Code: c.Code, Params: map[string]string{},
		Metrics: []dto.AppJobResultMetric{}, Title: text(c.Title)}
	if c.Kind != "" {
		out.Entity = &dto.AppJobResultEntity{Kind: c.Kind, GPUIndex: copyExit(c.GPUIndex)}
	}
	for _, p := range c.Params {
		out.Params[p.Key] = p.Value
	}
	for _, m := range c.Metrics {
		out.Metrics = append(out.Metrics, dto.AppJobResultMetric{Name: m.Name, Value: m.Value, Unit: m.Unit})
	}
	return out
}

// username is the name of account id a listing names, read once; "" for
// one that is gone.
func (n *names) username(id uint) string {
	if got, ok := n.users[id]; ok {
		return got
	}
	if n.users == nil {
		n.users = map[uint]string{}
	}
	name := ""
	if js, ok := n.store.(JobStore); ok {
		name, _ = js.AppUsername(id)
	}
	n.users[id] = name
	return name
}
