package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

// Bounds for TerminalSettings. Exported so the API layer validates against the
// same limits the store clamps to, rather than keeping a second copy.
const (
	TerminalIdleTimeoutMinLo = 1
	TerminalIdleTimeoutMinHi = 1440 // 24h; a longer-lived root shell should not be a setting
	TerminalGraceSecLo       = 1
	TerminalGraceSecHi       = 120
	TerminalMaxPerNodeLo     = 1
	TerminalMaxPerNodeHi     = 64
	TerminalMaxGlobalLo      = 1
	TerminalMaxGlobalHi      = 512
)

// TerminalSettings is the operator-configurable web terminal policy.
//
// Enabled is a master kill switch; HostEnabled and ContainerEnabled govern
// host root shells and container terminals independently; AllowedCIDRs
// restricts source IPs (resolved via TrustedProxies) when non-empty.
type TerminalSettings struct {
	Enabled          bool     `json:"enabled"`
	HostEnabled      bool     `json:"host_enabled"`
	ContainerEnabled bool     `json:"container_enabled"`
	AllowedCIDRs     []string `json:"allowed_cidrs,omitempty"`
	IdleTimeoutMin   int      `json:"idle_timeout_min"`
	GraceSec         int      `json:"grace_sec"`
	MaxPerNode       int      `json:"max_per_node"`
	MaxGlobal        int      `json:"max_global"`
}

// DefaultTerminalSettings returns the seeded defaults. Existing deployments
// and fresh installs keep host and container terminals enabled with no CIDR
// restriction until an administrator tightens them.
func DefaultTerminalSettings() TerminalSettings {
	return TerminalSettings{
		Enabled:          true,
		HostEnabled:      true,
		ContainerEnabled: true,
		IdleTimeoutMin:   15,
		GraceSec:         6,
		MaxPerNode:       4,
		MaxGlobal:        32,
	}
}

// EffectiveHostEnabled reports whether host web terminals are enabled by
// platform settings.
func (t TerminalSettings) EffectiveHostEnabled() bool {
	return t.Enabled && t.HostEnabled
}

// EffectiveContainerEnabled reports whether container web terminals are
// enabled by platform settings.
func (t TerminalSettings) EffectiveContainerEnabled() bool {
	return t.Enabled && t.ContainerEnabled
}

// TargetEnabled reports whether target ("host" or "container") is enabled.
func (t TerminalSettings) TargetEnabled(target string) bool {
	switch target {
	case "host":
		return t.EffectiveHostEnabled()
	case "container":
		return t.EffectiveContainerEnabled()
	default:
		return false
	}
}

// AllowsIP reports whether clientAddr is allowed by t.AllowedCIDRs.
func (t TerminalSettings) AllowsIP(clientAddr string) bool {
	return webterm.CIDRAllowsIP(t.AllowedCIDRs, clientAddr)
}

// Allows reports whether target and clientAddr are both permitted by t.
func (t TerminalSettings) Allows(target, clientAddr string) bool {
	return t.TargetEnabled(target) && t.AllowsIP(clientAddr)
}

// Equal reports whether t and other have identical field values.
func (t TerminalSettings) Equal(other TerminalSettings) bool {
	return t.Enabled == other.Enabled &&
		t.HostEnabled == other.HostEnabled &&
		t.ContainerEnabled == other.ContainerEnabled &&
		slices.Equal(t.AllowedCIDRs, other.AllowedCIDRs) &&
		t.IdleTimeoutMin == other.IdleTimeoutMin &&
		t.GraceSec == other.GraceSec &&
		t.MaxPerNode == other.MaxPerNode &&
		t.MaxGlobal == other.MaxGlobal
}

// IdleTimeout returns the idle timeout as a duration.
func (t TerminalSettings) IdleTimeout() time.Duration {
	return time.Duration(t.IdleTimeoutMin) * time.Minute
}

// Grace returns the SIGTERM-to-SIGKILL grace period as a duration.
func (t TerminalSettings) Grace() time.Duration {
	return time.Duration(t.GraceSec) * time.Second
}

// ValidateTerminalSettings rejects values outside the supported bounds. Zero is
// never silently accepted: a zero concurrency limit would disable the feature
// while still looking enabled, and a zero timeout would kill every session
// immediately.
func ValidateTerminalSettings(t TerminalSettings) error {
	for _, c := range []struct {
		name      string
		v, lo, hi int
	}{
		{"idle_timeout_min", t.IdleTimeoutMin, TerminalIdleTimeoutMinLo, TerminalIdleTimeoutMinHi},
		{"grace_sec", t.GraceSec, TerminalGraceSecLo, TerminalGraceSecHi},
		{"max_per_node", t.MaxPerNode, TerminalMaxPerNodeLo, TerminalMaxPerNodeHi},
		{"max_global", t.MaxGlobal, TerminalMaxGlobalLo, TerminalMaxGlobalHi},
	} {
		if c.v < c.lo || c.v > c.hi {
			return fmt.Errorf("terminal.%s must be between %d and %d", c.name, c.lo, c.hi)
		}
	}
	if t.MaxGlobal < t.MaxPerNode {
		return fmt.Errorf("terminal.max_global (%d) must be at least terminal.max_per_node (%d)", t.MaxGlobal, t.MaxPerNode)
	}
	if _, err := webterm.NormalizeCIDRs(t.AllowedCIDRs); err != nil {
		return err
	}
	return nil
}

// NormalizeTerminalSettings validates t and canonicalizes AllowedCIDRs
// (trimming, masking host bits, converting bare IPs to /32 or /128, and
// deduplicating).
func NormalizeTerminalSettings(t TerminalSettings) (TerminalSettings, error) {
	cidrs, err := webterm.NormalizeCIDRs(t.AllowedCIDRs)
	if err != nil {
		return t, err
	}
	t.AllowedCIDRs = cidrs
	if err := ValidateTerminalSettings(t); err != nil {
		return t, err
	}
	return t, nil
}

// EnsureTerminalSettings seeds defaults when the key is unset. A read that
// fails is returned and nothing is written, so it never replaces a policy an
// operator saved with the defaults.
func (s *Store) EnsureTerminalSettings() error {
	raw, err := s.LookupSetting(SettingTerminalPolicy)
	if err != nil {
		return fmt.Errorf("read terminal policy: %w", err)
	}
	if strings.TrimSpace(raw) != "" {
		return nil
	}
	b, err := json.Marshal(DefaultTerminalSettings())
	if err != nil {
		return err
	}
	return s.SetSetting(SettingTerminalPolicy, string(b))
}

// ReadTerminalSettings reads the current terminal policy and returns any
// database or decode error so security checks can fail closed.
func (s *Store) ReadTerminalSettings() (TerminalSettings, error) {
	raw, err := s.LookupSetting(SettingTerminalPolicy)
	if err != nil {
		return TerminalSettings{}, err
	}
	if strings.TrimSpace(raw) == "" {
		return DefaultTerminalSettings(), nil
	}
	return decodeTerminalSettings(raw)
}

// TerminalSettings returns the current policy, falling back to defaults when the
// key is missing or unparseable. A corrupt setting must not take the feature
// down, and it must not silently unlock a larger limit either, so any field left
// out of the stored JSON keeps its default.
func (s *Store) TerminalSettings() TerminalSettings {
	raw := strings.TrimSpace(s.GetSetting(SettingTerminalPolicy))
	if raw == "" {
		return DefaultTerminalSettings()
	}
	out, err := decodeTerminalSettings(raw)
	if err != nil {
		return DefaultTerminalSettings()
	}
	return out
}

// ErrTerminalSettingsInvalid is matched by errors.Is when the persisted
// terminal setting cannot be decoded or violates value bounds (distinct from a
// database read failure).
var ErrTerminalSettingsInvalid = errors.New("terminal settings invalid")

type terminalSettingsInvalidError struct {
	msg string
	err error
}

func (e terminalSettingsInvalidError) Error() string { return e.msg }
func (e terminalSettingsInvalidError) Unwrap() []error {
	if e.err != nil {
		return []error{ErrTerminalSettingsInvalid, e.err}
	}
	return []error{ErrTerminalSettingsInvalid}
}

// decodeTerminalSettings reads a terminal value: a JSON object laid over the
// defaults whose limits ValidateTerminalSettings accepts, the same bounds
// PUT /settings/terminal enforces.
func decodeTerminalSettings(raw string) (TerminalSettings, error) {
	out := DefaultTerminalSettings()
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return DefaultTerminalSettings(), terminalSettingsInvalidError{msg: "terminal must be a JSON object of the web terminal switch and limits"}
	}
	normalized, err := NormalizeTerminalSettings(out)
	if err != nil {
		return DefaultTerminalSettings(), terminalSettingsInvalidError{msg: err.Error(), err: err}
	}
	return normalized, nil
}

// CreateTerminalSession opens an audit record and returns it with its ID set.
func (s *Store) CreateTerminalSession(sess *TerminalSession) (*TerminalSession, error) {
	if sess.StartedAt.IsZero() {
		sess.StartedAt = time.Now().UTC()
	}
	if err := s.db.Create(sess).Error; err != nil {
		return nil, err
	}
	s.Bus.PublishChange("terminal", uintKey(sess.ID), "started")
	return sess, nil
}

// CreateTerminalSessionAudited inserts the TerminalSession row and appends the
// nodes.terminal audit event naming that session in the same transaction
// (ADR 0104 decision 4). A session in something with an owner names that as
// object instead, so that the event is its tenant's.
func (s *Store) CreateTerminalSessionAudited(ctx context.Context, by Audit, sess *TerminalSession, object *AuditObject) (*TerminalSession, error) {
	if sess.StartedAt.IsZero() {
		sess.StartedAt = time.Now().UTC()
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.Create(sess).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.Bus.PublishChange("terminal", uintKey(sess.ID), "started") })
		if object != nil {
			return rec.ok(*object)
		}
		return rec.ok(TerminalSessionAuditObject(sess))
	})
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// TerminalTargetSSH is the Target of an SSH connection into a compute
// container through the gateway, kept beside the terminal sessions.
const TerminalTargetSSH = "ssh"

// SSHLogin is who connects to a compute container by SSH.
type SSHLogin struct {
	Account     auth.Claims
	Fingerprint string // of the key
	ClientAddr  string // IP:port
}

// RecordSSHSession records that login connects to compute container id, with its audit
// event; ended closes the record with what went in and came out.
func (s *Store) RecordSSHSession(ctx context.Context, login SSHLogin, id string) (ended func(in, out int64), err error) {
	cc, err := s.GetComputeContainerAcrossTenants(id)
	if err != nil {
		return nil, err
	}
	node, err := s.NodeByIDContext(ctx, cc.NodeID)
	if err != nil {
		return nil, err
	}
	ip, _, err := net.SplitHostPort(login.ClientAddr)
	if err != nil {
		ip = login.ClientAddr
	}
	who, object := login.Account, ComputeContainerAuditObject(cc)
	sess, err := s.CreateTerminalSessionAudited(ctx, Audit{Tenant: TenantID(who.TenantID), ActorKind: auditlog.ActorSession, ActorUserID: who.UserID, ActorName: who.Username,
		Action: auth.ActionComputeContainersConnect.Name(), ClientAddr: ip, CredentialRef: login.Fingerprint},
		&TerminalSession{UserID: who.UserID, Username: who.Username, NodeUUID: node.UUID, Target: TerminalTargetSSH, Ref: cc.ID, ClientIP: ip}, &object)
	if err != nil {
		return nil, err
	}
	return func(in, out int64) {
		// Left open, it is closed when the server starts next.
		_ = s.CloseTerminalSession(sess.ID, in, out, "closed")
	}, nil
}

// CloseTerminalSession finalises an audit record with its transfer totals.
//
// Byte counts come from the io.Copy return values at teardown, so accounting
// costs nothing on the data path.
func (s *Store) CloseTerminalSession(id uint, bytesIn, bytesOut int64, reason string) error {
	now := time.Now().UTC()
	err := s.db.Model(&TerminalSession{}).Where("id = ? AND ended_at IS NULL", id).Updates(map[string]any{
		"ended_at":     now,
		"bytes_in":     bytesIn,
		"bytes_out":    bytesOut,
		"close_reason": reason,
	}).Error
	if err != nil {
		return err
	}
	s.Bus.PublishChange("terminal", uintKey(id), "closed")
	return nil
}

// CloseOrphanTerminalSessions finalises records left open by a server that
// stopped mid-session. Terminal sessions are process-scoped: when the server
// exits, every stream dies with it, so a record still marked open on startup
// describes a session that cannot exist. Leaving those rows open would make the
// audit table claim sessions are live indefinitely.
func (s *Store) CloseOrphanTerminalSessions() (int64, error) {
	res := s.db.Model(&TerminalSession{}).Where("ended_at IS NULL").Updates(map[string]any{
		"ended_at":     time.Now().UTC(),
		"close_reason": "server_restart",
	})
	return res.RowsAffected, res.Error
}

// OpenTerminalSessionCount reports how many records are still open. Used by
// tests and diagnostics; live concurrency limits are enforced in memory.
func (s *Store) OpenTerminalSessionCount() (int64, error) {
	var n int64
	err := s.db.Model(&TerminalSession{}).Where("ended_at IS NULL").Count(&n).Error
	return n, err
}

// TerminalSessions returns the most recent audit records, newest first.
func (s *Store) TerminalSessions(limit int) ([]TerminalSession, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []TerminalSession
	err := s.db.Order("started_at desc").Limit(limit).Find(&out).Error
	return out, err
}
