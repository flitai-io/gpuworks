package app

import (
	"context"
	"encoding/json"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func (l *nodeLogs) rpcRollingDebugPolicy(_ context.Context, raw json.RawMessage) (any, error) {
	if l.rolling == nil {
		return nil, proto.UnknownRPCMethod(proto.RPCAgentDebugPolicy)
	}
	var wire struct {
		proto.AgentDebugPolicy
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil || wire.Enabled == nil {
		return nil, proto.ErrDebugPolicyInvalid
	}
	p := wire.AgentDebugPolicy
	p.Enabled = *wire.Enabled
	if p.RetentionMinutes < 1 || p.RetentionMinutes > proto.DebugMaxRetentionMinutes || p.MaxBytes < 1<<20 || p.MaxBytes > proto.DebugMaxAgentMiB<<20 {
		return nil, proto.ErrDebugPolicyInvalid
	}
	if err := l.rolling.Configure(p.Enabled, time.Duration(p.RetentionMinutes)*time.Minute, p.MaxBytes); err != nil {
		return nil, proto.ErrDebugPolicyApplyFailed
	}
	return p, nil
}
