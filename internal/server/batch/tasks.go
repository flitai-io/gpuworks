package batch

import (
	"context"
	"errors"
	"net/url"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/tasks"
	"gpuworks.ai/gpuworks/internal/server/tasks/taskrow"
)

// TaskRepo is the repository's read of batches for the task center (ADR
// 0148): the window's batches, one user's when the window names one.
type TaskRepo interface {
	TaskBatches(w taskrow.Window) ([]Batch, error)
}

// batchStates is what a batch's statuses are to the task center.
var batchStates = tasks.StateWords{
	StatusValidating: tasks.Word(dto.TaskPhasePending, "", "Validating", "校验中"),
	StatusInProgress: tasks.Word(dto.TaskPhaseRunning, "", "In progress", "进行中"),
	StatusFinalizing: tasks.Word(dto.TaskPhaseRunning, "", "Finalizing", "收尾中"),
	StatusCancelling: tasks.Word(dto.TaskPhaseStopping, "", "Cancelling", "取消中"),
	StatusCompleted:  tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeSucceeded, "Completed", "已完成"),
	StatusFailed:     tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Failed", "失败"),
	StatusExpired:    tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeFailed, "Expired", "已过期"),
	StatusCancelled:  tasks.Word(dto.TaskPhaseEnded, dto.TaskOutcomeCanceled, "Cancelled", "已取消"),
}

// Tasks is the task center's provider of batches: an administrator sees
// every user's, a user their own, as the batches page shows them. Only an
// administrator may cancel one from the console.
func (s *Service) Tasks() tasks.Provider { return batchTasks{s} }

type batchTasks struct{ s *Service }

func (batchTasks) Kind() string              { return "batch" }
func (batchTasks) Label() dto.LabelText      { return tasks.Label("Batch", "批处理任务") }
func (batchTasks) Category() string          { return dto.TaskCategorySubmitted }
func (batchTasks) Visible(tasks.Caller) bool { return true }

var errNoTaskRepo = errors.New("the batch repository lists no tasks")

func (p batchTasks) List(_ context.Context, q tasks.Query) ([]tasks.Row, error) {
	repo, ok := p.s.repo.(TaskRepo)
	if !ok {
		return nil, errNoTaskRepo
	}
	active, ended := batchStates.Split()
	list, err := repo.TaskBatches(q.Window(p.Kind(), active, ended, batchStates.PhaseOf))
	if err != nil {
		return nil, err
	}
	rows := make([]tasks.Row, 0, len(list))
	for _, b := range list {
		title := b.Model
		if title == "" {
			title = b.ID
		}
		t := dto.Task{
			Kind: p.Kind(), KindLabel: p.Label(), ID: b.ID, Title: title + " · " + b.Endpoint,
			Link:      "/batches?" + url.Values{"detail": {b.ID}}.Encode(),
			CreatedAt: b.CreatedAt.UTC(), StartedAt: tasks.UTC(b.InProgressAt),
		}
		batchStates.Apply(&t, b.Status, endOf(b))
		if b.Total > 0 {
			t.Progress = &dto.TaskProgress{Done: int64(b.Completed + b.Failed), Total: int64(b.Total), Unit: "requests"}
		}
		if b.Status == StatusFailed {
			t.Failure = &dto.TaskFailure{Code: b.ErrorCode, Params: map[string]string{}, Message: b.ErrorMessage}
		}
		t.Actions = []string{dto.TaskActionOpen}
		if q.Caller.Admin && Cancellable(b.Status) {
			t.Actions = append(t.Actions, dto.TaskActionCancel)
		}
		rows = append(rows, tasks.Row{Task: t, At: b.CreatedAt, UserID: b.UserID})
	}
	return tasks.SortRows(rows, q.Limit, false), nil
}

// endOf is when a batch ended, nil while it has not.
func endOf(b Batch) *time.Time {
	for _, at := range []*time.Time{b.CompletedAt, b.FailedAt, b.ExpiredAt, b.CancelledAt} {
		if at != nil {
			return at
		}
	}
	return nil
}
