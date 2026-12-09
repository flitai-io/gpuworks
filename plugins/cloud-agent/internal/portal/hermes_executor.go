package portal

import (
	"bufio"
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"gpuworks.ai/cloud-agent/internal/harness"
	"gpuworks.ai/cloud-agent/internal/hermes"
	"gpuworks.ai/cloud-agent/internal/store"
)

func (e *runExecutor) executeHermes(ctx context.Context, task store.Task, p *preparedRun) (harness.Result, error) {
	c := e.server.Hermes
	if c == nil {
		return harness.Result{State: "failed", Reason: "Hermes runtime is not configured", Verified: true}, nil
	}
	sb := p.sandbox
	run, err := c.Start(ctx, sb.GatewayURL, sb.GatewayToken, sb.TrafficToken, p.workspace.ID, task.ID, p.input)
	if err != nil {
		return harness.Result{}, errors.New("Hermes dispatch outcome is uncertain; exact run reconciliation required")
	}
	if err = e.server.Store.RecordGatewayRun(ctx, task.ID, run.RunID); err != nil {
		return harness.Result{}, errors.New("could not persist Hermes run identity")
	}
	response, err := c.Events(ctx, sb.GatewayURL, sb.GatewayToken, sb.TrafficToken, run.RunID)
	if err != nil {
		return harness.Result{}, errors.New("Hermes event stream unavailable; native run retained")
	}
	defer response.Body.Close()
	scanner := bufio.NewScanner(response.Body)
	scanner.Buffer(make([]byte, 4096), store.MaxRunOutputBytes+65536)
	lastSeq := int64(-1)
	outputBytes := 0
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		event, err := hermes.DecodeEvent([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), run.RunID)
		if err != nil {
			return harness.Result{}, errors.New("Hermes returned invalid run evidence")
		}
		if event.Seq != nil {
			if *event.Seq <= lastSeq {
				continue
			}
			lastSeq = *event.Seq
		}
		if event.Event == "message.delta" {
			outputBytes += len(event.Delta)
			if outputBytes > store.MaxRunOutputBytes {
				return harness.Result{}, errors.New("Hermes output exceeded the bounded run contract")
			}
			if err = e.appendDelta(ctx, task.ID, event.Delta); err != nil {
				return harness.Result{}, err
			}
		}
		if state, reason, done := hermes.Terminal(event); done {
			result := harness.Result{State: state, Reason: reason, Verified: state == "completed" || state == "failed"}
			if state == "completed" {
				if len(event.Output) > store.MaxRunOutputBytes || !utf8.ValidString(event.Output) {
					return harness.Result{}, errors.New("Hermes final output exceeded the bounded run contract")
				}
				// Native final output may differ from interim commentary/deltas.
				result.Text = event.Output
			}
			return e.complete(ctx, task, p, result), nil
		}
	}
	return harness.Result{}, errors.New("Hermes stream ended without verified terminal evidence; native run retained")
}
