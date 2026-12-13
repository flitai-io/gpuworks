package apps

import (
	"context"
	"errors"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/menu"
	"gpuworks.ai/gpuworks/internal/server/tasks"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// The task center's view of apps (ADR 0148): job runs as tasks, the
// cluster's job runs as one list, and the instances and runs on a node.
// Apps are for administrators: none of it shows to other users.

// JobTaskStore is the store's reads of job runs across instances.
type JobTaskStore interface {
	AppJobRunTasks(w taskrow.Window) ([]approw.JobRun, error)
	AppJobRunList(f approw.JobRunFilter) ([]approw.JobRun, error)
	// AppInstanceNames is the names of the instances of ids, one read.
	AppInstanceNames(ids []string) (map[string]string, error)
}

// jobRunStates is what a run's states are to the task center.
var jobRunStates = tasks.StateWords{
	proto.AppJobWaiting:   tasks.Word(dto.TaskPhasePending, "", "Waiting for GPUs", "等待 GPU"),
	proto.AppJobPending:   tasks.Word(dto.TaskPhasePending, "", "Pending", "等待中"),
	proto.AppJobPulling:   tasks.Word(dto.TaskPhasePending, "", "Pulling image", "拉取镜像中"),
	proto.AppJobRunning:   tasks.Word(dto.TaskPhaseRunning, "", "Running", "运行中"),
	proto.AppJobCanceling: tasks.Word(dto.TaskPhaseStopping, "", "Stopping", "停止中"),
	proto.AppJobSucceeded: tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeSucceeded, "Succeeded", "成功"),
	proto.AppJobFailed:    tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Failed", "失败"),
	proto.AppJobCanceled:  tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeCanceled, "Canceled", "已取消"),
}

// JobRunPath is a run's page in the console.
func JobRunPath(id string) string { return menu.JobRunPath(id) }

// InstancePath is an instance's page in the console.
func InstancePath(id string) string { return menu.AppInstancePath(id) }

func (s *Service) jobTaskStore() (JobTaskStore, error) {
	js, ok := s.store.(JobTaskStore)
	if !ok {
		return nil, errNoJobStore
	}
	return js, nil
}

// JobRunTasks is the task center's provider of job runs.
func (s *Service) JobRunTasks() tasks.Provider { return jobRunTasks{s} }

type jobRunTasks struct{ s *Service }

func (jobRunTasks) Kind() string                { return "app_job_run" }
func (jobRunTasks) Label() dto.LabelText        { return tasks.Label("Job run", "任务执行") }
func (jobRunTasks) Category() string            { return dto.TaskCategorySubmitted }
func (jobRunTasks) Visible(c tasks.Caller) bool { return c.Admin }
func (jobRunTasks) ValidGroup(name string) bool { return ValidJobGroup(name) }

func (p jobRunTasks) List(_ context.Context, q tasks.Query) ([]tasks.Row, error) {
	js, err := p.s.jobTaskStore()
	if err != nil {
		return nil, err
	}
	active, ended := jobRunStates.Split()
	runs, err := js.AppJobRunTasks(q.Window(p.Kind(), active, ended, jobRunStates.PhaseOf))
	if err != nil {
		return nil, err
	}
	instIDs := make([]string, 0, len(runs))
	for _, run := range runs {
		instIDs = append(instIDs, run.InstanceID)
	}
	instNames, err := js.AppInstanceNames(instIDs)
	if err != nil {
		return nil, err
	}
	rows := make([]tasks.Row, 0, len(runs))
	// A failure names its node only when the node was lost: read then, once.
	n := &names{store: p.s.store}
	for _, run := range runs {
		t := dto.Task{
			Kind: p.Kind(), KindLabel: p.Label(), ID: run.ID, Title: run.App + " / " + run.Job,
			Link: JobRunPath(run.ID), CreatedAt: run.CreatedAt, StartedAt: tasks.UTC(run.StartedAt), Group: run.Group,
		}
		t.Parent = &dto.TaskRef{Kind: "app_instance", ID: run.InstanceID, Name: instNames[run.InstanceID]}
		jobRunStates.Apply(&t, run.State, run.FinishedAt)
		if run.State == proto.AppJobFailed {
			f := runFailureDTO(run, n)
			t.Failure = &dto.TaskFailure{Code: f.Code, Params: f.Params, Message: f.Message}
		}
		if res := runResult(run); res != nil {
			t.Result = res
		}
		t.Progress = runProgress(run)
		t.Actions = []string{dto.TaskActionOpen}
		switch {
		case proto.AppJobRunFinal(run.State):
			t.Actions = append(t.Actions, dto.TaskActionRetry, dto.TaskActionDelete)
		case run.State != proto.AppJobCanceling:
			t.Actions = append(t.Actions, dto.TaskActionCancel)
		}
		row := tasks.Row{Task: t, At: run.CreatedAt, NodeID: run.NodeID, UserID: run.CreatedBy}
		for _, rank := range run.Ranks {
			for _, idx := range rank.GPUIndexes {
				row.Cards = append(row.Cards, tasks.Card{NodeID: rank.NodeID, GPUIndex: idx})
			}
		}
		rows = append(rows, row)
	}
	return tasks.SortRows(rows, q.Limit, false), nil
}

// runProgress is the progress a running run's rank 0 last wrote, as the
// task center shows it (steps of a total), nil when the run is not running
// or its job wrote no step with a total. The rank rows carry it: no read.
func runProgress(run approw.JobRun) *dto.TaskProgress {
	if (run.State != proto.AppJobRunning && run.State != proto.AppJobCanceling) || len(run.Ranks) == 0 {
		return nil
	}
	p := run.Ranks[0].Progress
	if p == nil || p.Step == nil || p.Total == nil || *p.Total <= 0 {
		return nil
	}
	return &dto.TaskProgress{Done: *p.Step, Total: *p.Total, Unit: "steps"}
}

// runResult is a run's result as the task center shows it: the verdict and
// the headline the run's own DTO carries (nil when the run reported none).
func runResult(run approw.JobRun) *dto.TaskResult {
	var out dto.AppJobRun
	resultsDTO(run, &out, false)
	if out.Result == nil {
		return nil
	}
	res := &dto.TaskResult{Verdict: out.Result.Verdict}
	if h := out.Result.Headline; h != nil {
		res.Headline = &dto.TaskResultHeadline{Label: dto.LabelText{EN: h.Label.EN, ZH: h.Label.ZH}, Value: h.Value, Unit: h.Unit}
	}
	return res
}

// ListFilterError is a list filter value the list does not know.
type ListFilterError struct{ Name, Value string }

func (e *ListFilterError) Error() string { return "unknown " + e.Name + " filter " + e.Value }

// ListFilter names the filter and the value.
func (e *ListFilterError) ListFilter() (string, string) { return e.Name, e.Value }

var jobRunStateNames = []string{
	proto.AppJobWaiting, proto.AppJobPending, proto.AppJobPulling, proto.AppJobRunning, proto.AppJobCanceling,
	proto.AppJobSucceeded, proto.AppJobFailed, proto.AppJobCanceled,
}

// ListJobRuns is one page of the cluster's job runs, newest first: GET
// /api/v1/app-job-runs.
func (s *Service) ListJobRuns(_ context.Context, req dto.AppJobRunListRequest) (dto.AppJobRunPage, error) {
	out := dto.AppJobRunPage{Items: []dto.AppJobRun{}}
	js, err := s.jobTaskStore()
	if err != nil {
		return out, err
	}
	for _, st := range req.States {
		if !slices.Contains(jobRunStateNames, st) {
			return out, &ListFilterError{"state", st}
		}
	}
	if req.Group != "" && !ValidJobGroup(req.Group) {
		return out, &ListFilterError{"group", req.Group}
	}
	if req.Cursor != "" && !proto.ValidAppJobRunID(req.Cursor) {
		return out, &ListFilterError{"cursor", req.Cursor}
	}
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultJobRunPage
	}
	limit = min(limit, MaxJobRunPage)
	if req.FullResults {
		limit = min(limit, MaxJobRunPageWithResults)
	}
	f := approw.JobRunFilter{Apps: req.Apps, Instances: req.Instances, Jobs: req.Jobs, States: req.States, Group: req.Group, Before: req.Cursor,
		Limit: limit + 1, FullResults: req.FullResults}
	if req.Node != "" {
		node, err := s.store.AppNodeByUUID(req.Node)
		if err != nil || node.ID == 0 {
			return out, &ListFilterError{"node", req.Node}
		}
		f.NodeID = node.ID
	}
	runs, err := js.AppJobRunList(f)
	if err != nil {
		if errors.Is(err, approw.ErrNotFound) {
			return out, &ListFilterError{"cursor", req.Cursor}
		}
		return out, err
	}
	if len(runs) > limit {
		runs = runs[:limit]
		out.Next = runs[limit-1].ID
	}
	n := &names{store: s.store}
	for _, run := range runs {
		out.Items = append(out.Items, s.jobRunDTO(run, n, req.FullResults))
	}
	return out, nil
}

// CountActiveJobRuns counts the runs that have not ended: Active are
// running or stopping, Waiting pending or pulling their image.
func (s *Service) CountActiveJobRuns() (active, waiting int, err error) {
	cs, ok := s.store.(interface {
		CountActiveAppJobRuns() (map[string]int, error)
	})
	if !ok {
		return 0, 0, errNoJobStore
	}
	counts, err := cs.CountActiveAppJobRuns()
	if err != nil {
		return 0, 0, err
	}
	return counts[proto.AppJobRunning] + counts[proto.AppJobCanceling], counts[proto.AppJobWaiting] + counts[proto.AppJobPending] + counts[proto.AppJobPulling], nil
}

var instanceStates = map[string]dto.LabelText{
	proto.AppPulling:  tasks.Label("Pulling image", "拉取镜像中"),
	proto.AppStarting: tasks.Label("Starting", "启动中"),
	proto.AppRunning:  tasks.Label("Running", "运行中"),
	proto.AppStopped:  tasks.Label("Stopped", "已停止"),
	proto.AppFailed:   tasks.Label("Failed", "失败"),
	proto.AppRemoving: tasks.Label("Removing", "删除中"),
}

// InstanceOccupants lists the app instances on a node: they hold no card,
// only their node ports.
func (s *Service) InstanceOccupants() tasks.OccupantSource { return instanceOccupants{s} }

type instanceOccupants struct{ s *Service }

func (instanceOccupants) OccupantKind() string        { return "app_instance" }
func (instanceOccupants) Visible(c tasks.Caller) bool { return c.Admin }
func (o instanceOccupants) NodeOccupants(_ context.Context, nodeID uint) ([]dto.NodeOccupant, error) {
	list, err := o.s.store.AppInstancesForNode(nodeID)
	if err != nil {
		return nil, err
	}
	out := make([]dto.NodeOccupant, 0, len(list))
	for _, inst := range list {
		title, _, _ := o.s.appLabel(inst.App)
		label, ok := instanceStates[inst.State]
		if !ok {
			label = tasks.Label(inst.State, inst.State)
		}
		created := inst.CreatedAt.UTC()
		item := dto.NodeOccupant{
			Kind: "app_instance", ID: inst.ID, Name: inst.Name, Link: InstancePath(inst.ID),
			Parent: &dto.TaskRef{Kind: "app", ID: inst.App, Name: title.EN},
			State:  inst.State, StateLabel: label, StartedAt: &created,
		}
		for _, port := range []int{inst.WebPort, inst.GatewayPort} {
			if port > 0 {
				item.Ports = append(item.Ports, port)
			}
		}
		out = append(out, item)
	}
	return out, nil
}

// JobRunOccupants lists the runs that have not ended with a rank on a
// node, with that rank's cards.
func (s *Service) JobRunOccupants() tasks.OccupantSource { return jobRunOccupants{s} }

type jobRunOccupants struct{ s *Service }

func (jobRunOccupants) OccupantKind() string        { return "app_job_run" }
func (jobRunOccupants) Visible(c tasks.Caller) bool { return c.Admin }
func (o jobRunOccupants) NodeOccupants(_ context.Context, nodeID uint) ([]dto.NodeOccupant, error) {
	js, err := o.s.jobStore()
	if err != nil {
		return nil, err
	}
	runs, err := js.AppJobRunsForNode(nodeID)
	if err != nil {
		return nil, err
	}
	n := &names{store: o.s.store}
	var out []dto.NodeOccupant
	for _, run := range runs {
		if proto.AppJobRunFinal(run.State) {
			continue
		}
		rank := runRank(run, nodeID)
		inst, _ := n.instance(run.InstanceID)
		item := dto.NodeOccupant{
			Kind: "app_job_run", ID: run.ID, Name: run.App + " / " + run.Job, Link: JobRunPath(run.ID),
			Parent: &dto.TaskRef{Kind: "app_instance", ID: run.InstanceID, Name: inst.Name},
			Cards:  append([]int{}, rank.GPUIndexes...), State: run.State,
			StateLabel: jobRunStates[run.State].Label, StartedAt: run.StartedAt,
		}
		if rank.Rank == 0 && run.MasterPort > 0 {
			item.Ports = []int{run.MasterPort}
		}
		out = append(out, item)
	}
	return out, nil
}
