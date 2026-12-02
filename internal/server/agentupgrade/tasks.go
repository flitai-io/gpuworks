package agentupgrade

import (
	"context"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks"
)

// upgradeStates is what an upgrade run's state (runViewOf) is to the task
// center. A finished run's outcome follows its items: any that failed or
// were interrupted make it failed.
var upgradeStates = tasks.StateWords{
	"running":     tasks.Word(dto.TaskPhaseRunning, "", "Running", "升级中"),
	"paused":      tasks.Word(dto.TaskPhaseRunning, "", "Paused", "已暂停"),
	"stopping":    tasks.Word(dto.TaskPhaseStopping, "", "Stopping", "停止中"),
	"finished":    tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeSucceeded, "Finished", "已完成"),
	"interrupted": tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Interrupted", "已中断"),
}

// Tasks is the task center's provider of agent upgrades (administrators
// only). The service keeps the newest runs only (retention), so the page
// reads them all by primary key and their items' counts in one grouped
// read, never the items themselves.
func (s *Service) Tasks() tasks.Provider { return upgradeTasks{s} }

type upgradeTasks struct{ s *Service }

func (upgradeTasks) Kind() string                { return "agent_upgrade" }
func (upgradeTasks) Label() dto.LabelText        { return tasks.Label("Agent upgrade", "Agent 升级") }
func (upgradeTasks) Category() string            { return dto.TaskCategorySystem }
func (upgradeTasks) Visible(c tasks.Caller) bool { return c.Admin }

func (p upgradeTasks) List(ctx context.Context, q tasks.Query) ([]tasks.Row, error) {
	if q.NodeID != 0 {
		return nil, nil
	}
	runs, err := p.s.st.AgentUpgradeRuns()
	if err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(runs))
	for _, r := range runs {
		ids = append(ids, r.ID)
	}
	counts, err := p.s.st.AgentUpgradeItemPhaseCounts(ids)
	if err != nil {
		return nil, err
	}
	active, ended := upgradeStates.Split()
	w := q.Window(p.Kind(), active, ended, upgradeStates.PhaseOf)
	keep := func(state string, states []string) bool {
		for _, s := range states {
			if s == state {
				return true
			}
		}
		return false
	}
	var rows []tasks.Row
	for _, r := range runs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v := runViewOf(r, countPhases(counts[r.ID]))
		ended := upgradeStates.PhaseOf(v.State) == dto.TaskPhaseEnded
		switch {
		case ended && (!keep(v.State, w.EndedStates) || r.CreatedAt.Before(w.Since)):
			continue
		case !ended && !keep(v.State, w.ActiveStates):
			continue
		case !tasks.AfterCursor(w, r.CreatedAt, strconv.FormatUint(uint64(r.ID), 10), true):
			continue
		}
		id := strconv.FormatUint(uint64(r.ID), 10)
		title := "Agent " + r.TargetVersion
		if q.Text != "" && !strings.Contains(strings.ToLower(title), strings.ToLower(q.Text)) {
			continue
		}
		t := dto.Task{
			Kind: p.Kind(), KindLabel: p.Label(), ID: id, Title: title,
			Link: "/nodes?agent_run=" + id, CreatedAt: r.CreatedAt.UTC(),
			Progress: &dto.TaskProgress{Done: int64(v.Counts.Processed), Total: int64(v.Counts.Total), Unit: "nodes"},
		}
		upgradeStates.Apply(&t, v.State, nil)
		if v.State == "finished" && (v.Counts.Failed > 0 || v.Counts.Interrupted > 0) {
			failed := dto.TaskOutcomeFailed
			t.Outcome = &failed
		}
		if r.InterruptedReason != "" {
			t.Failure = &dto.TaskFailure{Code: "", Params: map[string]string{}, Message: r.InterruptedReason}
		}
		t.Actions = []string{dto.TaskActionOpen}
		if !ended && v.State != "stopping" {
			t.Actions = append(t.Actions, dto.TaskActionCancel)
		}
		rows = append(rows, tasks.Row{Task: t, At: r.CreatedAt})
	}
	return tasks.SortRows(rows, q.Limit, true), nil
}
