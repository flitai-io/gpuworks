package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
)

func (n *nodeDiagnostics) rpcRollingDebugPolicy(raw json.RawMessage) (any, error) {
	if n.rolling == nil {
		return nil, proto.UnknownRPCMethod(proto.RPCAgentDebugPolicy)
	}
	var wire struct {
		proto.AgentDebugPolicy
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, err
	}
	if wire.Enabled == nil {
		return nil, errors.New("debug.policy requires enabled")
	}
	p := wire.AgentDebugPolicy
	p.Enabled = *wire.Enabled
	if p.RetentionMinutes < 1 || p.RetentionMinutes > int(debuglog.MaxRetention/time.Minute) || p.MaxBytes < 1<<20 || p.MaxBytes > debuglog.MaxAgentMiB<<20 {
		return nil, errors.New("invalid rolling DEBUG retention or capacity")
	}
	if err := n.rolling.Configure(p.Enabled, time.Duration(p.RetentionMinutes)*time.Minute, p.MaxBytes); err != nil {
		return nil, err
	}
	return p, nil
}

func (n *NodeRuntime) RollingDebugAvailable() bool { return n.debugWork().rolling != nil }

func (n *NodeRuntime) StreamRollingDebug(ctx context.Context, from, to time.Time, w io.Writer) error {
	rolling := n.debugWork().rolling
	if rolling == nil {
		return errors.New("rolling DEBUG unavailable")
	}
	return rolling.WriteLogs(ctx, from, to, w)
}
