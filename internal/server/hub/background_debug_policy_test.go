package hub

import (
	"encoding/json"
	"sync/atomic"
	"testing"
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
