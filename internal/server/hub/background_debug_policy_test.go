package hub

import (
	"encoding/json"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestBackgroundDebugPolicyDeliveryTargetsCapableAgents(t *testing.T) {
	h := newTestHub(t)
	settings := make(chan proto.AgentDebugPolicy, 2)
	policy := proto.AgentDebugPolicy{Enabled: false, RetentionMinutes: 15, MaxBytes: 37 << 20}
	var known atomic.Bool
	checkedUnknown := make(chan struct{}, 1)
	h.SetDebugPolicySource(func() (proto.AgentDebugPolicy, bool) {
		if known.Load() {
			return policy, true
		}
		checkedUnknown <- struct{}{}
		return proto.AgentDebugPolicy{}, false
	})
	var modern *Session
	modern = networkTestSession(t, h, []string{proto.CapRollingDebug}, func(kind string, id uint64, data any) error {
		req := data.(rpcRequest)
		if kind != proto.TRPCReq || req.Method != proto.RPCAgentDebugPolicy {
			t.Errorf("unexpected agent RPC: %s %+v", kind, req)
		}
		settings <- req.Params.(proto.AgentDebugPolicy)
		modern.dispatchRPCResp(proto.Envelope{ID: id, D: json.RawMessage(`{"result":{}}`)})
		return nil
	})
	modern.pending = make(map[uint64]chan proto.Envelope)
	legacy := networkTestSession(t, h, nil, func(string, uint64, any) error { t.Error("legacy agent received an unsupported policy"); return nil })
	h.PushDebugPolicy()
	select {
	case <-checkedUnknown:
	case <-time.After(2 * time.Second):
		t.Fatal("new session did not consult the policy source")
	}
	known.Store(true)
	h.PushDebugPolicy()
	select {
	case got := <-settings:
		if got != policy {
			t.Fatalf("delivered policy = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connected agent did not receive the updated policy")
	}
	if legacy.debugPolicySync.notify != nil {
		t.Fatal("unnecessary retry worker for a legacy agent")
	}
}

func TestBackgroundDebugPolicyRefusalDoesNotBlockChangedPolicy(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		calls      int
	}{
		{"rejected limits", proto.ErrorDebugPolicyInvalid, 1},
		{"storage failure", proto.ErrorDebugPolicyApplyFailed, 8},
		{"older agent without code", "", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, s := silentRPCHub("node", false)
				defer close(s.closed)
				s.initialPushDone = make(chan struct{})
				close(s.initialPushDone)
				s.caps = []string{proto.CapRollingDebug}
				var logs strings.Builder
				h.log = slog.New(slog.NewTextHandler(&logs, nil))
				policy := proto.AgentDebugPolicy{Enabled: true, RetentionMinutes: 10, MaxBytes: 30 << 20}
				h.SetDebugPolicySource(func() (proto.AgentDebugPolicy, bool) { return policy, true })
				var sent []proto.AgentDebugPolicy
				s.sendFn = func(_ string, id uint64, data any) error {
					p := data.(rpcRequest).Params.(proto.AgentDebugPolicy)
					sent = append(sent, p)
					resp := rpcResponse{Result: json.RawMessage(`{}`)}
					if p.Enabled {
						resp = rpcResponse{Code: tc.code, Error: "private agent detail"}
					}
					raw, err := json.Marshal(resp)
					s.dispatchRPCResp(proto.Envelope{ID: id, D: raw})
					return err
				}
				h.PushDebugPolicy()
				// A transient failure retries at 1, 3, 7, 15, 31, 63 and 123 seconds.
				time.Sleep(124 * time.Second)
				synctest.Wait()
				if len(sent) != tc.calls {
					t.Fatalf("received %d pushes for one unchanged policy, want %d", len(sent), tc.calls)
				}
				if strings.Count(logs.String(), "level=WARN") != 1 || strings.Contains(logs.String(), "private agent detail") {
					t.Fatalf("want one redacted warning, got %q", logs.String())
				}
				policy.Enabled = false
				h.PushDebugPolicy()
				synctest.Wait()
				if len(sent) != tc.calls+1 || sent[tc.calls] != policy {
					t.Fatalf("a disable must interrupt retries immediately: %+v", sent)
				}
				time.Sleep(2 * time.Minute)
				synctest.Wait()
				if len(sent) != tc.calls+1 {
					t.Fatal("successful update left a pending retry")
				}
			})
		})
	}
}

func TestBackgroundDebugPolicyDoesNotStartWorkWhileSessionsStop(t *testing.T) {
	h := newTestHub(t)
	h.SetDebugPolicySource(func() (proto.AgentDebugPolicy, bool) { return proto.AgentDebugPolicy{}, false })
	s := networkTestSession(t, h, []string{proto.CapRollingDebug}, nil)
	ctx, release, ok := h.sessionWork.begin()
	if !ok {
		t.Fatal("no active session epoch")
	}
	stopped := make(chan struct{})
	go func() {
		h.StopSessions()
		close(stopped)
	}()
	<-ctx.Done()
	h.PushDebugPolicy()
	started := s.debugPolicySync.notify != nil
	s.End(retireSessionClosed)
	release()
	<-stopped
	if started {
		t.Fatal("policy update started a worker in a draining session epoch")
	}
}
