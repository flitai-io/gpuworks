package diagnostics

import (
	"context"
	"slices"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

// StopDebugWith ends the open session while recording the end through bind
// (if m.records is set) before tearing down the session. When recording fails,
// the session remains open and the error is returned so an audit failure rolls
// back the stop. ok is false when no session is open.
func (m *Manager) StopDebugWith(ctx context.Context, bind func(Records) Records) (DebugSession, bool, error) {
	m.mu.Lock()
	rs := m.current
	m.mu.Unlock()
	if rs == nil {
		return DebugSession{}, false, nil
	}
	ended := m.now()
	records := m.records
	if records != nil && bind != nil {
		records = bind(records)
	}
	if records != nil {
		recCtx, cancel := context.WithTimeout(ctx, recordWait)
		err := records.EndDebugSession(recCtx, rs.session.ID, EndedStopped, ended)
		cancel()
		if err != nil {
			return DebugSession{}, false, err
		}
	}
	if !rs.closed.CompareAndSwap(false, true) {
		out, ok := m.DebugStatus()
		return out, ok, nil
	}
	m.mu.Lock()
	timer := rs.timer
	rs.timer = nil
	nodes := slices.Clone(rs.session.Nodes)
	m.mu.Unlock()
	if timer != nil {
		timer.Stop()
	}
	m.tee.Stop(rs.session.ID)
	stopCtx, cancel := context.WithTimeout(context.Background(), recordWait)
	defer cancel()
	var wg sync.WaitGroup
	for _, node := range nodes {
		if node.State != "collecting" {
			continue
		}
		wg.Add(1)
		go func(uuid string) {
			defer wg.Done()
			callCtx, c := context.WithTimeout(stopCtx, 10*time.Second)
			defer c()
			_, _ = m.nodes.CallNode(callCtx, uuid, proto.RPCDebugStop, proto.DebugStopParams{SessionID: rs.session.ID})
		}(node.UUID)
	}
	wg.Wait()
	m.mu.Lock()
	out := m.snapshotLocked(rs)
	out.Open, out.Ended, out.EndedAt = false, EndedStopped, &ended
	if m.current == rs {
		m.current = nil
	}
	m.last = &out
	m.mu.Unlock()
	m.writeManifest(rs.dir, out)
	m.log.Warn("debug session ended", "session", out.ID, "reason", EndedStopped, "server_log_bytes", out.ServerLogBytes,
		"request_bytes", out.RequestBytes, "requests", out.Requests)
	return out, true, nil
}
