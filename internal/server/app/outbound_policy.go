package app

import (
	"context"
	"errors"

	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/clustersettings"
	"gpuworks.ai/gpuworks/internal/server/replicated"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
)

var _ api.OutboundPolicyManager = (*serverSettings)(nil)

func (s *serverSettings) OutboundPolicy() (dto.ServerOutboundPolicy, error) {
	if s.cluster != nil {
		return clusterOutboundPolicy(s.cluster), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.outboundPolicyLocked()
}

// clusterOutboundPolicy is a cluster member's policy: the replicated one,
// editable through any member (ADR 0120 decision 6).
func clusterOutboundPolicy(cluster *clustersettings.Settings) dto.ServerOutboundPolicy {
	policy := cluster.Current().Outbound
	return dto.ServerOutboundPolicy{RestrictPrivateHosts: policy.RestrictPrivateHosts, AllowPrivateHosts: append([]string{}, policy.AllowPrivateHosts...), Editable: true,
		Revision: serverconfig.OutboundPolicyRevision(policy.RestrictPrivateHosts, policy.AllowPrivateHosts)}
}

func (s *serverSettings) outboundPolicyLocked() (dto.ServerOutboundPolicy, error) {
	out := dto.ServerOutboundPolicy{RestrictPrivateHosts: s.cfg.OutboundRestrictPrivateHosts, AllowPrivateHosts: append([]string{}, s.cfg.OutboundAllowPrivateHosts...), Editable: s.cfg.ConfigPath != ""}
	if !out.Editable {
		return out, nil
	}
	restrict, hosts, revision, err := serverconfig.ReadOutboundPolicy(s.cfg.ConfigPath)
	if err != nil {
		return dto.ServerOutboundPolicy{}, &api.ServerSettingsError{Code: api.ErrorServerOutboundPolicyUnavailable, Fallback: "the outbound policy configuration could not be read"}
	}
	out.RestrictPrivateHosts, out.AllowPrivateHosts, out.Revision = restrict, append([]string{}, hosts...), revision
	return out, nil
}

func (s *serverSettings) UpdateOutboundPolicy(ctx context.Context, by store.Audit, update dto.ServerOutboundPolicyUpdate) (dto.ServerOutboundPolicy, error) {
	if update.RestrictPrivateHosts == nil || update.AllowPrivateHosts == nil || update.Revision == "" {
		return dto.ServerOutboundPolicy{}, &api.ServerSettingsError{Code: api.ErrorServerOutboundPolicyInvalid, Fallback: "provide a restriction mode, a private-host list and the current revision"}
	}
	if s.cfg.ConfigPath == "" && s.cluster == nil {
		return dto.ServerOutboundPolicy{}, &api.ServerSettingsError{Code: api.ErrorServerOutboundPolicyReadOnly, Fallback: "the server was started without an editable configuration file"}
	}
	hosts, err := serverconfig.NormalizeOutboundPrivateHosts(update.AllowPrivateHosts)
	if err != nil {
		return dto.ServerOutboundPolicy{}, &api.ServerSettingsError{Code: api.ErrorServerOutboundPolicyInvalid, Fallback: "enter valid hostnames, IP addresses or CIDR ranges"}
	}
	if s.cluster != nil {
		err := s.cluster.ReplaceOutboundThrough(ctx, clustersettings.OutboundPolicy{RestrictPrivateHosts: *update.RestrictPrivateHosts, AllowPrivateHosts: hosts}, update.Revision, s.store.SettingRowReplacer(by))
		if errors.Is(err, replicated.ErrChanged) {
			return dto.ServerOutboundPolicy{}, outboundPolicyError(serverconfig.ErrOutboundPolicyConflict)
		}
		if err != nil {
			return dto.ServerOutboundPolicy{}, err
		}
		return clusterOutboundPolicy(s.cluster), nil
	}
	s.mu.Lock()
	revision, err := serverconfig.SaveOutboundPolicy(s.cfg.ConfigPath, *update.RestrictPrivateHosts, hosts, update.Revision)
	s.mu.Unlock()
	if err != nil {
		return dto.ServerOutboundPolicy{}, outboundPolicyError(err)
	}
	if revision == update.Revision {
		by.Mark.NoteUnchanged()
	} else {
		_ = s.store.AppendAudit(ctx, by, store.SettingAuditObject(store.SettingOutboundPolicy), store.AuditResultOK, "")
	}
	return dto.ServerOutboundPolicy{RestrictPrivateHosts: *update.RestrictPrivateHosts, AllowPrivateHosts: append([]string{}, hosts...), Editable: true, Revision: revision}, nil
}

func outboundPolicyError(err error) error {
	switch {
	case errors.Is(err, serverconfig.ErrOutboundPolicyConflict):
		return &api.ServerSettingsError{Code: api.ErrorServerOutboundPolicyConflict, Fallback: "the outbound policy changed; reload it before saving"}
	case errors.Is(err, serverconfig.ErrOutboundPolicyInvalid):
		return &api.ServerSettingsError{Code: api.ErrorServerOutboundPolicyInvalid, Fallback: "enter valid hostnames, IP addresses or CIDR ranges"}
	default:
		return &api.ServerSettingsError{Code: api.ErrorServerOutboundPolicyUnavailable, Fallback: "the outbound policy configuration could not be read or saved"}
	}
}
