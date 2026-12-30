package diagnostics

import "context"

// Only one stop may write the end record. A failed audit releases the
// claim so a retry, the deadline or a term change can still end the session.
func (rs *runningSession) claimEnd(ctx context.Context) bool {
	select {
	case <-rs.started:
	case <-ctx.Done():
		return false
	}
	if rs.closed.Load() {
		return false
	}
	select {
	case rs.ending <- struct{}{}:
		return true
	case <-rs.finished:
	case <-ctx.Done():
	}
	return false
}

func (rs *runningSession) waitFinal(ctx context.Context) DebugSession {
	select {
	case <-rs.finished:
		return rs.final
	case <-ctx.Done():
		return DebugSession{}
	}
}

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
	recCtx, cancel := context.WithTimeout(ctx, recordWait)
	defer cancel()
	if !rs.claimEnd(recCtx) {
		out := rs.waitFinal(recCtx)
		return out, out.ID != "", recCtx.Err()
	}
	ended := m.now()
	if records := m.records; records != nil {
		if bind != nil {
			records = bind(records)
		}
		if err := records.EndDebugSession(recCtx, rs.session.ID, EndedStopped, ended); err != nil {
			<-rs.ending
			// The term or deadline may have exhausted its wait for this claim.
			switch rs.term.Err() {
			case context.Canceled:
				m.endWithin(rs, m.termEndReason())
			case context.DeadlineExceeded:
				m.endWithin(rs, EndedDeadline)
			}
			return DebugSession{}, false, err
		}
	}
	stopCtx, stop := context.WithTimeout(context.Background(), recordWait)
	defer stop()
	return m.finishSession(stopCtx, rs, EndedStopped, ended, nil), true, nil
}
