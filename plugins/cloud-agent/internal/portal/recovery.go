package portal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/store"
)

var recoverableRunID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// TrackTask excludes a live handler from recovery until it has persisted its
// own terminal result and archive. Ownership is process-local, never inferred
// from timestamps or the presence of an assistant message in recent history.
func (s *Server) TrackTask(id string) func() { done, _ := s.claimTask(id); return done }
func (s *Server) claimTask(id string) (func(), bool) {
	s.taskMu.Lock()
	if s.taskIDs == nil {
		s.taskIDs = map[string]struct{}{}
	}
	if _, exists := s.taskIDs[id]; exists {
		s.taskMu.Unlock()
		return func() {}, false
	}
	s.taskIDs[id] = struct{}{}
	s.taskMu.Unlock()
	var once sync.Once
	return func() { once.Do(func() { s.taskMu.Lock(); delete(s.taskIDs, id); s.taskMu.Unlock() }) }, true
}

type waitObservation struct {
	RunID        string `json:"runId"`
	Status       string `json:"status"`
	StartedAt    *int64 `json:"startedAt"`
	EndedAt      *int64 `json:"endedAt"`
	PendingError bool   `json:"pendingError"`
}

// The pinned OpenClaw v2026.5.7 public agent.wait contract reports a timeout
// without terminal timestamps when no exact run outcome is known. History rows
// or the absence of an active run are never substituted for terminal evidence.
func confirmedRun(raw string, runID string) (string, string, error) {
	var observed waitObservation
	if err := json.Unmarshal([]byte(raw), &observed); err != nil {
		return "", "", fmt.Errorf("decode Gateway run observation: %w", err)
	}
	if observed.RunID != runID || runID == "" {
		return "", "", errors.New("Gateway returned a different run identity")
	}
	if observed.Status == "timeout" || observed.Status == "pending" || observed.PendingError {
		return "", "Gateway has not confirmed a terminal outcome; task retained", nil
	}
	if observed.Status != "ok" && observed.Status != "error" {
		return "", "", errors.New("Gateway returned an unknown run status")
	}
	if observed.Status == "error" {
		return "", "Gateway reported an error without irreversible terminal proof; task retained", nil
	}
	if observed.EndedAt == nil || *observed.EndedAt <= 0 || (observed.StartedAt != nil && *observed.StartedAt > *observed.EndedAt) {
		return "", "", errors.New("Gateway terminal observation has no valid end timestamp")
	}
	return "completed", "Gateway confirmed completion during recovery; native session history is retained", nil
}

// ReconcileWorkspace never creates, resumes or restarts a sandbox. The shared
// running-lease activity reference excludes idle/drain while observing a run.
func (s *Server) ReconcileWorkspace(ctx context.Context, ws store.Workspace) error {
	owned, err := s.Store.Workspace(ctx, ws.ID, ws.UserID)
	if err != nil {
		return err
	}
	ws = owned
	tasks, err := s.Store.RecoveryTasks(ctx, ws.ID)
	if err != nil {
		return err
	}
	var failures []error
	for _, task := range tasks {
		release, claimed := s.claimTask(task.ID)
		if !claimed {
			continue
		}
		if task.GatewayRunID == "" {
			err = s.Store.MarkUnidentifiedTask(ctx, task.ID)
		} else if !recoverableRunID.MatchString(task.GatewayRunID) {
			err = errors.New("stored Gateway run identity is invalid")
		} else {
			err = s.reconcileRun(ctx, ws, task)
		}
		release()
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
func (s *Server) reconcileRun(ctx context.Context, ws store.Workspace, task store.RecoveryTask) error {
	lease, done, err := s.Life.RunningActivity(ctx, ws, nil)
	if err != nil {
		return err
	}
	defer done()
	active, err := s.Store.RecoveryTasks(ctx, ws.ID)
	if err != nil {
		return err
	}
	found := false
	for _, current := range active {
		if current.ID == task.ID && current.GatewayRunID == task.GatewayRunID {
			found = true
			break
		}
	}
	if !found {
		return nil
	}
	observed, err := s.Life.Runtime.Observe(ctx, scope(ws), lease.SandboxID)
	if err != nil {
		return err
	}
	if !observed.Known || !observed.Running || observed.ID != lease.SandboxID {
		return errors.New("Gateway recovery requires an already running owned sandbox")
	}
	if err = cubesandbox.ValidateStorageBinding(observed, ws.AgentKind, ws.StorageKind); err != nil {
		return err
	}
	if ws.AgentKind == "hermes" {
		return s.reconcileHermes(ctx, ws, lease, task)
	}
	if ws.AgentKind != "openclaw" {
		return errors.New("unsupported workspace Agent")
	}
	params, _ := json.Marshal(struct {
		RunID     string `json:"runId"`
		TimeoutMS int    `json:"timeoutMs"`
	}{task.GatewayRunID, 1000})
	quoted := "'" + strings.ReplaceAll(string(params), "'", "'\"'\"'") + "'"
	command := fmt.Sprintf("openclaw gateway call agent.wait --json --timeout %d --params %s", openclaw.GatewayRPCTimeoutMS, quoted)
	result, err := s.Life.Runtime.Exec(ctx, scope(ws), lease.SandboxID, cubesandbox.ExecRequest{Command: command, TimeoutSeconds: openclaw.GatewayCommandTimeoutSeconds})
	if err != nil {
		return err
	}
	if result.ExitCode != 0 {
		return errors.New("Gateway run observation failed; task remains unresolved")
	}
	state, reason, err := confirmedRun(result.Stdout, task.GatewayRunID)
	if err != nil {
		return err
	}
	if state == "" {
		return s.Store.MarkRecoveryUncertain(ctx, task.ID, task.GatewayRunID, reason)
	}
	// Do not invent an assistant projection from an unrelated latest-history row.
	// The original OpenClaw transcript remains available through agent-history.
	if state == "completed" && s.Archives != nil {
		archiveCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		archiveErr := s.archiveTask(archiveCtx, ws, lease.SandboxID, task.ID)
		cancel()
		if archiveErr != nil {
			reason += "; artifact archive failed: " + archiveErr.Error()
		}
	}
	_, err = s.Store.FinishRecoveredTask(ctx, task.ID, task.GatewayRunID, state, reason)
	return err
}
func (s *Server) reconcileTasks(w http.ResponseWriter, r *http.Request, u store.User) {
	ws, ok := s.owned(w, r, u)
	if !ok {
		return
	}
	if err := s.ReconcileWorkspace(r.Context(), ws); err != nil {
		fail(w, 503, err)
		return
	}
	active, err := s.Store.ActiveTasks(r.Context(), ws.ID)
	if err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, struct {
		Unresolved bool `json:"unresolved"`
	}{active})
}
