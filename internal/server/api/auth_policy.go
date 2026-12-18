package api

import (
	"context"
	"time"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// AuthSessionSettings is the server's optional live auth and session duration
// policy. On a control plane cluster it reads the replicated settings; on a
// single server it reads server.yaml's values. Static callers without Server
// continue using the SessionPolicy passed to Router.
type AuthSessionSettings interface {
	AuthLocalPassword() string
	SessionDurations() (idleTimeout, maxLifetime time.Duration)
}

// AuthSessionPolicyManager saves auth_policy and session_policy through the
// server's live settings (replicated DB on a cluster member, server.yaml on a
// single server).
type AuthSessionPolicyManager interface {
	SetAuthPolicy(ctx context.Context, localPassword, externalProvision string) error
	SetSessionPolicy(ctx context.Context, idleTimeout, maxLifetime time.Duration) error
}

func (a *apiHandlers) currentSessionPolicy() auth.SessionPolicy {
	policy := a.sessionPolicy
	if settings, ok := a.d.Server.(AuthSessionSettings); ok {
		if lp := settings.AuthLocalPassword(); lp != "" {
			policy.LocalPassword = lp
		}
		idle, maxLife := settings.SessionDurations()
		if idle > 0 {
			policy.IdleTimeout = idle
		}
		if maxLife > 0 {
			policy.MaxLifetime = maxLife
		}
	}
	return policy.Normalized()
}

// saveAuthOrSessionSetting routes auth_policy and session_policy saves through
// the server's live settings when wired so the saving cluster member enforces
// the change immediately and a single server persists it to server.yaml.
func (a *apiHandlers) saveAuthOrSessionSetting(ctx context.Context, key store.SettingKey, body []byte) (handled bool, err error) {
	mgr, ok := a.d.Server.(AuthSessionPolicyManager)
	if !ok {
		return false, nil
	}
	switch key {
	case store.SettingAuthPolicy:
		p, err := auth.DecodePolicySetting(string(body))
		if err != nil {
			return true, err
		}
		return true, mgr.SetAuthPolicy(ctx, p.LocalPassword, p.ExternalProvision)
	case store.SettingSessionPolicy:
		p, err := auth.DecodeSessionPolicySetting(string(body))
		if err != nil {
			return true, err
		}
		return true, mgr.SetSessionPolicy(ctx, p.IdleTimeout, p.MaxLifetime)
	default:
		return false, nil
	}
}
