package diagnostics

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"time"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/replicated"
)

const (
	MaxRetentionMinutes = proto.DebugMaxRetentionMinutes
	MaxServerMiB        = debuglog.MaxServerMiB
	MaxAgentMiB         = proto.DebugMaxAgentMiB
)

type BackgroundPolicy struct {
	Enabled          bool `json:"enabled"`
	RetentionMinutes int  `json:"retention_minutes"`
	ServerMaxMiB     int  `json:"server_max_mib"`
	AgentMaxMiB      int  `json:"agent_max_mib"`
}

func DefaultBackgroundPolicy() BackgroundPolicy {
	return BackgroundPolicy{Enabled: true, RetentionMinutes: MaxRetentionMinutes, ServerMaxMiB: int(debuglog.ServerMaxBytes >> 20), AgentMaxMiB: int(debuglog.AgentMaxBytes >> 20)}
}

func (p BackgroundPolicy) validated() (BackgroundPolicy, error) {
	var field string
	switch {
	case p.RetentionMinutes < 1 || p.RetentionMinutes > MaxRetentionMinutes:
		field = "retention_minutes"
	case p.ServerMaxMiB < 1 || p.ServerMaxMiB > MaxServerMiB:
		field = "server_max_mib"
	case p.AgentMaxMiB < 1 || p.AgentMaxMiB > MaxAgentMiB:
		field = "agent_max_mib"
	}
	if field != "" {
		return p, messages.NewProductError(messages.ErrorBackgroundDebugPolicyInvalid, "invalid background logging policy", map[string]any{"field": field})
	}
	return p, nil
}

type backgroundSettings struct {
	setting     *replicated.Setting[BackgroundPolicy]
	applyFailed atomic.Bool
}

// BackgroundPolicies is the management API for the shared logging policy.
type BackgroundPolicies interface {
	BackgroundPolicy() (BackgroundPolicy, bool)
	BackgroundPolicyNeedsRepair() bool
	BackgroundPolicyApplyFailed() bool
	UpdateBackgroundPolicy(context.Context, BackgroundPolicy, replicated.Write) (BackgroundPolicy, error)
}

type DebugPolicyAgents interface {
	SetDebugPolicySource(func() (proto.AgentDebugPolicy, bool))
	PushDebugPolicy()
}

// InitServer prepares online diagnostics. Offline collections must not
// reclaim a running server's downloads or follow its live settings.
func (m *Manager) InitServer(r *debuglog.Rolling, group *replicated.Group, rows replicated.Rows, key string, agents DebugPolicyAgents) {
	if err := m.ReclaimSessionDownloads(); err != nil {
		m.log.Warn("could not remove stale debug download files", "err", err)
	}
	agents.SetDebugPolicySource(m.AgentDebugPolicy)
	if err := m.AttachBackground(r, group, rows, key, agents.PushDebugPolicy); err != nil {
		m.log.Warn("could not apply initial background debug policy", "err", err)
	}
}

func (m *Manager) AttachBackground(r *debuglog.Rolling, group *replicated.Group, rows replicated.Rows, key string, notifyAgents func()) error {
	m.rolling = r
	setting, err := replicated.New(group, rows, replicated.Spec[BackgroundPolicy]{
		Key: key, Fallback: DefaultBackgroundPolicy(),
		Codec: replicated.Codec[BackgroundPolicy]{Decode: decodeBackgroundPolicy, Encode: func(p BackgroundPolicy) (string, error) {
			if _, err := p.validated(); err != nil {
				return "", err
			}
			raw, err := json.Marshal(p)
			return string(raw), err
		}},
	})
	m.background.setting = setting
	var sent proto.AgentDebugPolicy
	setting.OnConfirm(func(p BackgroundPolicy, changed bool) {
		if changed || m.background.applyFailed.Load() {
			m.applyBackground(p)
		}
		if agent := p.agentPolicy(); notifyAgents != nil && agent != sent {
			sent = agent
			notifyAgents()
		}
	})
	return err
}

func decodeBackgroundPolicy(raw string) (BackgroundPolicy, error) {
	var stored struct {
		BackgroundPolicy
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return BackgroundPolicy{}, err
	}
	if stored.Enabled == nil {
		return BackgroundPolicy{}, errors.New("background debug policy requires enabled")
	}
	stored.BackgroundPolicy.Enabled = *stored.Enabled
	return stored.BackgroundPolicy.validated()
}

func (m *Manager) applyBackground(p BackgroundPolicy) {
	if m.rolling == nil {
		m.background.applyFailed.Store(p.Enabled)
		return
	}
	err := m.rolling.Configure(p.Enabled, time.Duration(p.RetentionMinutes)*time.Minute, int64(p.ServerMaxMiB)<<20)
	wasFailed := m.background.applyFailed.Swap(err != nil)
	if err != nil {
		if !wasFailed {
			m.log.Warn("could not apply committed background debug policy locally", "err", err)
		}
		return
	}
	if m.tee != nil {
		m.tee.SetRolling(m.rolling)
	}
}

// BackgroundPolicy reports the last valid declaration read from the settings store.
func (m *Manager) BackgroundPolicy() (BackgroundPolicy, bool) {
	if m.background.setting == nil {
		return BackgroundPolicy{}, false
	}
	return m.background.setting.Confirmed()
}

// BackgroundPolicyNeedsRepair distinguishes an undecodable initial row from a
// failed read. A missing row already confirms the default policy.
func (m *Manager) BackgroundPolicyNeedsRepair() bool {
	s := m.background.setting
	if s == nil || s.ReadErr() != nil {
		return false
	}
	_, known := s.Confirmed()
	return !known
}

// BackgroundPolicyApplyFailed reports this member's last attempt to apply a known declaration.
func (m *Manager) BackgroundPolicyApplyFailed() bool {
	return m.background.applyFailed.Load()
}

func (p BackgroundPolicy) agentPolicy() proto.AgentDebugPolicy {
	return proto.AgentDebugPolicy{Enabled: p.Enabled, RetentionMinutes: p.RetentionMinutes, MaxBytes: int64(p.AgentMaxMiB) << 20}
}

func (m *Manager) AgentDebugPolicy() (proto.AgentDebugPolicy, bool) {
	p, ok := m.BackgroundPolicy()
	if !ok {
		return proto.AgentDebugPolicy{}, false
	}
	return p.agentPolicy(), true
}

func (m *Manager) UpdateBackgroundPolicy(ctx context.Context, p BackgroundPolicy, write replicated.Write) (BackgroundPolicy, error) {
	if m.background.setting == nil {
		return p, errors.New("background diagnostics storage is unavailable")
	}
	return p, m.background.setting.SaveThrough(ctx, p, write)
}
