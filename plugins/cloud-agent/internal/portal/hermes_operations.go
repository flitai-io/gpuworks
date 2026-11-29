package portal

import (
	"context"
	"errors"
	"net/http"
	"time"
	"unicode/utf8"

	"gpuworks.ai/cloud-agent/internal/store"
)

// The caller holds the running lifecycle reference and exact task ownership.
// A transient status failure keeps the run unresolved and never resubmits it.
func (s *Server) reconcileHermes(ctx context.Context, ws store.Workspace, lease store.Lease, task store.RecoveryTask) error {
	if s.Hermes == nil {
		return errors.New("Hermes adapter is unavailable")
	}
	sb, err := s.gatewayAccess(ctx, scope(ws), lease.SandboxID)
	if err != nil || !sb.Known || !sb.Running {
		return errors.New("Hermes recovery requires an owned running sandbox")
	}
	run, err := s.Hermes.Status(ctx, sb.GatewayURL, sb.GatewayToken, sb.TrafficToken, task.GatewayRunID)
	if err != nil {
		return errors.New("Hermes has not confirmed the original run outcome")
	}
	state, reason, verified := run.Outcome()
	if !verified {
		return s.Store.MarkRecoveryUncertain(ctx, task.ID, task.GatewayRunID, reason)
	}
	output := ""
	if state == "completed" {
		if len(run.Output) > store.MaxRunOutputBytes || !utf8.ValidString(run.Output) {
			return errors.New("Hermes recovery output exceeds the bounded contract")
		}
		output = run.Output
		if s.Archives != nil {
			archiveCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err = s.archiveTask(archiveCtx, ws, lease.SandboxID, task.ID)
			cancel()
			if err != nil {
				reason = "任务已完成，但成果归档失败；原始文件保留在工作空间中。"
			}
		}
	}
	_, err = s.Store.FinishRecoveredTaskWithOutput(ctx, task.ID, task.GatewayRunID, state, reason, output)
	return err
}

func (s *Server) hermesHistory(w http.ResponseWriter, r *http.Request, ws store.Workspace, lease store.Lease) {
	if s.Hermes == nil {
		fail(w, 503, errors.New("Hermes adapter is unavailable"))
		return
	}
	sb, err := s.gatewayAccess(r.Context(), scope(ws), lease.SandboxID)
	if err != nil {
		fail(w, 502, errors.New("Hermes history connection is unavailable"))
		return
	}
	history, err := s.Hermes.History(r.Context(), sb.GatewayURL, sb.GatewayToken, sb.TrafficToken, ws.ID)
	if err != nil {
		fail(w, 502, errors.New("Hermes native history is unavailable; no portal history was substituted"))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", "attachment; filename=hermes-session.json")
	_, _ = w.Write(history)
}

func (s *Server) cancelHermes(w http.ResponseWriter, r *http.Request, ws store.Workspace) {
	if s.Hermes == nil {
		fail(w, 503, errors.New("Hermes adapter is unavailable"))
		return
	}
	lease, release, err := s.Life.RunningActivity(r.Context(), ws, nil)
	if err != nil {
		fail(w, 409, errors.New("no running Hermes environment is available for cancellation"))
		return
	}
	defer release()
	tasks, err := s.Store.RecoveryTasks(r.Context(), ws.ID)
	if err != nil {
		fail(w, 500, errors.New("could not read native task identity"))
		return
	}
	if len(tasks) != 1 || !recoverableRunID.MatchString(tasks[0].GatewayRunID) {
		fail(w, 409, errors.New("native run identity is not confirmed; task retained"))
		return
	}
	sb, err := s.gatewayAccess(r.Context(), scope(ws), lease.SandboxID)
	if err != nil || !sb.Known || !sb.Running {
		fail(w, 502, errors.New("Hermes cancellation requires the owned running environment"))
		return
	}
	_, err = s.Hermes.Stop(r.Context(), sb.GatewayURL, sb.GatewayToken, sb.TrafficToken, tasks[0].GatewayRunID)
	if err != nil {
		fail(w, 502, errors.New("Hermes has not accepted cancellation; task retained"))
		return
	}
	// Acceptance is not terminal evidence. The live stream or status reconciler
	// retains ownership and will release capacity only after confirmed termination.
	jsonOut(w, http.StatusAccepted, struct {
		Requested bool `json:"requested"`
		Confirmed bool `json:"confirmed"`
	}{true, false})
}
