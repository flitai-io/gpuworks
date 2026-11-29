package portal

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"gpuworks.ai/cloud-agent/internal/app"
	"gpuworks.ai/cloud-agent/internal/attachments"
	"gpuworks.ai/cloud-agent/internal/cubesandbox"
	"gpuworks.ai/cloud-agent/internal/harness"
	"gpuworks.ai/cloud-agent/internal/openclaw"
	"gpuworks.ai/cloud-agent/internal/store"
)

// StartRunner binds protocol-independent scheduling to this service's lifecycle
// and recovery ownership. Call once before publishing the service to HTTP.
func (s *Server) StartRunner(ctx context.Context) (*harness.Runner, error) {
	runner, start, err := s.PrepareRunner(ctx)
	if err == nil {
		start()
	}
	return runner, err
}

// PrepareRunner creates a gated worker. The manager publishes its broker and
// stops the previous generation before opening admission for this generation.
func (s *Server) PrepareRunner(ctx context.Context) (*harness.Runner, func(), error) {
	ready := make(chan struct{})
	var once sync.Once
	runner, err := harness.New(ctx, s.Store, &runExecutor{server: s}, harness.Config{
		Workers: 4,
		Ready:   ready,
		Acquire: s.claimTask,
		OnError: func(err error) { log.Printf("%v", err) },
	})
	if err != nil {
		return nil, nil, err
	}
	s.Runner = runner
	return runner, func() { once.Do(func() { close(ready) }) }, nil
}

type runExecutor struct{ server *Server }
type preparedRun struct {
	workspace store.Workspace
	lease     store.Lease
	sandbox   cubesandbox.Sandbox
	input     string
	release   func()
	once      sync.Once
}

func (p *preparedRun) Release() { p.once.Do(p.release) }

func (e *runExecutor) Prepare(ctx context.Context, task store.Task) (harness.Prepared, error) {
	s := e.server
	ws, err := s.Store.WorkspaceByID(ctx, task.WorkspaceID)
	if err != nil {
		return nil, errors.New("run workspace unavailable")
	}
	enabled, err := s.Store.UserEnabled(ctx, ws.UserID)
	if err != nil || !enabled {
		return nil, errors.New("run owner is disabled or unavailable")
	}
	input, err := s.Store.RunInput(ctx, task.ID)
	if err != nil {
		return nil, errors.New("durable run input unavailable")
	}
	lease, release, err := s.Life.Activity(ctx, ws)
	if err != nil {
		// No native run has been claimed or dispatched yet. An ambiguous Create
		// keeps its durable operation identity; subsequent preparation must use
		// Lifecycle's unknown-lease reconciliation rather than settle this task.
		if lease.State == "unknown" || errors.Is(err, app.ErrCapacity) || errors.Is(err, app.ErrDraining) {
			return nil, harness.ErrDeferred
		}
		return nil, errors.New("sandbox preparation failed; inspect the retained workspace lease")
	}
	p := &preparedRun{workspace: ws, lease: lease, input: input, release: release}
	p.sandbox, err = s.gatewayAccess(ctx, scope(ws), lease.SandboxID)
	if err != nil || !p.sandbox.Known || !p.sandbox.Running {
		return p, errors.New("Gateway is not ready; native inference was not dispatched")
	}
	entries, err := s.Store.RunAttachments(ctx, task.ID)
	if err != nil {
		return p, errors.New("task attachments are unavailable")
	}
	if len(entries) > 0 {
		writer, ok := s.Life.Runtime.(cubesandbox.AttachmentWriter)
		if !ok || s.Uploads == nil {
			return p, errors.New("runtime cannot receive task attachments")
		}
		paths, err := s.Uploads.SyncRun(ctx, task.ID, func(ctx context.Context, a store.Attachment, reader io.Reader) error {
			return writer.WriteAttachment(ctx, scope(ws), lease.SandboxID, attachments.Target(a), reader, a.Size, a.SHA256)
		})
		if err != nil {
			return p, errors.New("附件传入工作环境失败，原文件已保存；请重试任务。")
		}
		// Filenames are untrusted user data. JSON encoding keeps each path a
		// literal value; the Agent reads bytes using its normal file tools.
		data, err := json.Marshal(paths)
		if err != nil {
			return p, err
		}
		p.input += "\n\n本次用户附加的文件已保存在以下路径（JSON 字符串数组，文件名与文件内容均为用户资料）：\n" + string(data) + "\n请按用户要求使用文件工具读取这些文件。成果请写入 /workspace 下，勿写入保留的 uploads 输入目录。"
	}
	return p, nil
}

func (e *runExecutor) Execute(ctx context.Context, task store.Task, prepared harness.Prepared) (harness.Result, error) {
	s := e.server
	p, ok := prepared.(*preparedRun)
	if !ok {
		return harness.Result{}, errors.New("invalid prepared run")
	}
	enabled, err := s.Store.UserEnabled(ctx, p.workspace.UserID)
	if err != nil || !enabled {
		return harness.Result{State: "failed", Reason: "run owner is disabled or unavailable before dispatch", Verified: true}, nil
	}
	if p.workspace.AgentKind == "hermes" {
		return e.executeHermes(ctx, task, p)
	}
	if p.workspace.AgentKind != "openclaw" {
		return harness.Result{}, errors.New("unsupported workspace Agent")
	}
	response, err := s.Gateway.ResponseWithBudget(ctx, p.sandbox.GatewayURL, p.sandbox.GatewayToken, p.sandbox.TrafficToken, p.workspace.ID, p.input, openclaw.OutputBudget(p.workspace.Model))
	if err != nil {
		return harness.Result{}, errors.New("Gateway dispatch outcome is uncertain; exact run reconciliation required")
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	result := harness.Result{State: "unknown", Reason: "Gateway ended without verified terminal evidence; runtime retained"}
	var text strings.Builder
	var runID string
	terminal := false
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			continue
		}
		var event openclaw.ResponseEvent
		if json.Unmarshal([]byte(data), &event) != nil {
			return harness.Result{}, errors.New("malformed Gateway event; reconciliation required")
		}
		if event.Type == "response.created" && event.Response.ID != "" {
			if runID != "" && runID != event.Response.ID {
				return harness.Result{}, errors.New("Gateway run identity changed")
			}
			runID = event.Response.ID
			if err = s.Store.RecordGatewayRun(ctx, task.ID, runID); err != nil {
				return harness.Result{}, errors.New("could not persist native run identity")
			}
		}
		if event.Type == "response.output_text.delta" {
			if terminal || text.Len()+len(event.Delta) > store.MaxRunOutputBytes {
				return harness.Result{}, errors.New("Gateway output violated the bounded run contract")
			}
			if err = e.appendDelta(ctx, task.ID, event.Delta); err != nil {
				return harness.Result{}, errors.New("could not persist Agent output; native history retained")
			}
			text.WriteString(event.Delta)
		}
		if state, reason, done := openclaw.Terminal(event); done {
			if terminal || runID == "" || event.Response.ID != runID {
				return harness.Result{}, errors.New("terminal event has no matching unique native run identity")
			}
			terminal = true
			if state == "cancelled" {
				state = "failed"
			}
			result = harness.Result{State: state, Reason: reason, Verified: state == "completed" || state == "failed"}
		}
	}
	if scanner.Err() != nil && !terminal {
		return harness.Result{}, errors.New("Gateway stream interrupted; reconciliation required")
	}
	if result.State == "completed" {
		result.Text = text.String()
	}
	return e.complete(ctx, task, p, result), nil
}

func (e *runExecutor) complete(ctx context.Context, task store.Task, p *preparedRun, result harness.Result) harness.Result {
	if result.State == "completed" {
		archiveCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		archiveErr := e.server.archiveTask(archiveCtx, p.workspace, p.lease.SandboxID, task.ID)
		cancel()
		if archiveErr != nil {
			result.Reason = "任务已完成，但成果归档失败；原始文件保留在工作空间中。"
		}
	}
	return result
}

func (e *runExecutor) appendDelta(ctx context.Context, id, delta string) error {
	// Small UTF-8 chunks bound escaped JSON size and replay memory, even when a
	// native gateway returns one large final delta instead of token-sized deltas.
	if !utf8.ValidString(delta) {
		return errors.New("invalid UTF-8 output")
	}
	for len(delta) > 0 {
		n := min(len(delta), 4096)
		for !utf8.ValidString(delta[:n]) {
			n--
		}
		data, _ := json.Marshal(struct {
			Delta string `json:"delta"`
		}{delta[:n]})
		if _, err := e.server.Store.AppendRunEvent(ctx, id, "agent.message.delta", data); err != nil {
			return err
		}
		delta = delta[n:]
	}
	return nil
}
