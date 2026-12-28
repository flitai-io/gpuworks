package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// AccessAddress is the replicated platform access address setting (ADR 0153
// decision 1). An absent row means "unset".
// Ownership: platform.
type AccessAddress struct {
	URL string `json:"url"`
}

func decodeAccessAddress(raw string) (AccessAddress, error) {
	if isJSONNull(raw) {
		return AccessAddress{}, errors.New("access_address must be a JSON object")
	}
	var value AccessAddress
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return AccessAddress{}, fmt.Errorf("access_address must be a JSON object: %w", err)
	}
	value.URL = strings.TrimSpace(value.URL)
	return value, nil
}

// ReadAccessAddress returns the saved platform access address and whether one
// is set. A missing setting row returns (AccessAddress{}, false, nil).
func (s *Store) ReadAccessAddress() (AccessAddress, bool, error) {
	raw, err := s.LookupSetting(SettingAccessAddress)
	if err != nil {
		return AccessAddress{}, false, fmt.Errorf("read access address: %w", err)
	}
	if strings.TrimSpace(raw) == "" {
		return AccessAddress{}, false, nil
	}
	value, err := decodeAccessAddress(raw)
	if err != nil {
		return AccessAddress{}, false, InvalidSettingError(SettingAccessAddress, err)
	}
	if value.URL == "" {
		return AccessAddress{}, false, nil
	}
	return value, true, nil
}

// AccessAddress returns the current access address URL, or "" when unset or
// unreadable.
func (s *Store) AccessAddress() string {
	v, ok, err := s.ReadAccessAddress()
	if err != nil || !ok {
		return ""
	}
	return v.URL
}

// AccessAddressContext returns the saved platform access address URL, or ""
// when unset, respecting ctx cancellation.
func (s *Store) AccessAddressContext(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	v, _, err := s.ReadAccessAddress()
	return v.URL, err
}

// SetAccessAddress stores the platform access address inside a replicated
// business write transaction. When rewriteEntries is non-nil it runs in the
// same transaction so setting and Kubernetes/Slurm entry updates commit or
// roll back together (ADR 0153 decision 9).
func (s *Store) SetAccessAddress(ctx context.Context, rawURL string, rewriteEntries func(tx *gorm.DB) error) error {
	return s.setAccessAddress(ctx, nil, rawURL, func(tx *gorm.DB) (bool, error) {
		if rewriteEntries == nil {
			return false, nil
		}
		return true, rewriteEntries(tx)
	})
}

// SetAccessAddressWithEntries stores the platform access address and rewrites
// Kubernetes/Slurm entries in one audited business write transaction.
func (s *Store) SetAccessAddressWithEntries(ctx context.Context, a Audit, rawURL string) (int, error) {
	staying := 0
	err := s.setAccessAddress(ctx, &a, rawURL, func(tx *gorm.DB) (bool, error) {
		var updated int64
		var rerr error
		staying, updated, rerr = rewriteEntryServerURLsTx(tx, rawURL)
		return updated > 0, rerr
	})
	return staying, err
}

func (s *Store) setAccessAddress(ctx context.Context, a *Audit, rawURL string, rewriteEntries func(tx *gorm.DB) (bool, error)) error {
	trimmed := strings.TrimSpace(rawURL)
	raw, err := json.Marshal(AccessAddress{URL: trimmed})
	if err != nil {
		return err
	}
	var by Audit
	if a != nil {
		by = *a
	}
	return s.auditedTx(ctx, by, s.withBusinessWriteTx, func(tx *gorm.DB, rec *auditTx) error {
		var prior Setting
		hadPrior := false
		if err := tx.First(&prior, "key = ?", string(SettingAccessAddress)).Error; err == nil {
			hadPrior = true
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		sameURL := false
		if hadPrior {
			if decoded, err := decodeAccessAddress(prior.Value); err == nil && decoded.URL == trimmed {
				sameURL = true
			}
		}
		entriesChanged := false
		if rewriteEntries != nil {
			var rerr error
			entriesChanged, rerr = rewriteEntries(tx)
			if rerr != nil {
				return rerr
			}
		}
		if sameURL && !entriesChanged && a != nil {
			rec.unchanged()
			return nil
		}
		if err := saveBusinessSetting(tx, SettingAccessAddress, string(raw)); err != nil {
			return err
		}
		rec.afterCommit(func() {
			if s.Bus != nil {
				s.Bus.PublishChange("setting", string(SettingAccessAddress), "updated")
			}
		})
		if a == nil {
			return nil
		}
		return rec.ok(SettingAuditObject(SettingAccessAddress))
	})
}

// ClearAccessAddress removes the platform access address setting row inside a
// replicated business write transaction.
func (s *Store) ClearAccessAddress(ctx context.Context) error {
	return s.clearAccessAddress(ctx, nil)
}

// ClearAccessAddressAudited removes the platform access address setting row in
// an audited business write transaction, marking a unchanged if already unset.
func (s *Store) ClearAccessAddressAudited(ctx context.Context, a Audit) error {
	return s.clearAccessAddress(ctx, &a)
}

func (s *Store) clearAccessAddress(ctx context.Context, a *Audit) error {
	var by Audit
	if a != nil {
		by = *a
	}
	return s.auditedTx(ctx, by, s.withBusinessWriteTx, func(tx *gorm.DB, rec *auditTx) error {
		res := tx.Where("key = ?", string(SettingAccessAddress)).Delete(&Setting{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 && a != nil {
			rec.unchanged()
			return nil
		}
		if err := saveUnpublishedNotification(tx, CommittedNotification{
			RequestKey: settingNotifyKey(string(SettingAccessAddress)), ResourceID: string(SettingAccessAddress), Topic: "setting", Reason: "deleted",
		}); err != nil {
			return err
		}
		rec.afterCommit(func() {
			if s.Bus != nil {
				s.Bus.PublishChange("setting", string(SettingAccessAddress), "deleted")
			}
		})
		if a == nil {
			return nil
		}
		return rec.ok(SettingAuditObject(SettingAccessAddress))
	})
}

// NodeServerURLRow is a narrow projection of a node's stored server_url and
// connect mode for access-address checks and convergence pagination.
type NodeServerURLRow struct {
	ID             uint
	UUID           string
	Name           string
	ServerURL      string
	ConnectMode    string
	State          string
	KubeClusterID  uint
	SlurmClusterID uint
}

// ListNodeServerURLs returns the narrow projection of all nodes needed by
// access-address checks, convergence, and entry status without loading full
// node/GPU rows.
func (s *Store) ListNodeServerURLs() ([]NodeServerURLRow, error) {
	var rows []NodeServerURLRow
	err := s.db.Model(&Node{}).
		Select("id, uuid, name, server_url, connect_mode, state, kube_cluster_id, slurm_cluster_id").
		Order("id ASC").
		Scan(&rows).Error
	return rows, err
}

// SetNodeHandshakeInfo persists handshake facts (agent version, remote address,
// connect mode, and optionally server_url when the agent dialed the saved
// access address) in a single write statement without an extra transaction
// (ADR 0153 decision 8).
func (s *Store) SetNodeHandshakeInfo(uuid, version, remoteAddr, connectMode, serverURL string) error {
	mode := "agent_dial"
	if strings.TrimSpace(connectMode) == "server_dial" {
		mode = "server_dial"
	}
	updates := map[string]any{
		"agent_version":      strings.TrimSpace(version),
		"last_remote_addr":   strings.TrimSpace(remoteAddr),
		"last_reject_reason": "",
		"last_reject_at":     nil,
		"connect_mode":       mode,
	}
	if u := strings.TrimSpace(serverURL); u != "" {
		updates["server_url"] = u
	}
	res := s.db.Model(&Node{}).Where("uuid = ?", uuid).Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	s.publishNode(uuid, "agent_info")
	return nil
}

// RewriteEntryServerURLsTx updates Kubernetes and Slurm entries' server_url
// inside the caller's access-address save transaction (ADR 0153 decision 9).
// Saving an https address rewrites every entry. Saving an http address leaves
// existing https entries untouched and returns how many stayed on https.
func RewriteEntryServerURLsTx(tx *gorm.DB, targetURL string) (httpsEntriesStaying int, err error) {
	staying, _, err := rewriteEntryServerURLsTx(tx, targetURL)
	return staying, err
}

func rewriteEntryServerURLsTx(tx *gorm.DB, targetURL string) (httpsEntriesStaying int, updated int64, err error) {
	targetURL = strings.TrimSpace(targetURL)
	isHTTPS := strings.HasPrefix(strings.ToLower(targetURL), "https://")
	now := time.Now().UTC()

	rewriteTable := func(model any) error {
		if isHTTPS {
			res := tx.Model(model).Where("server_url <> ?", targetURL).Updates(map[string]any{
				"server_url": targetURL,
				"updated_at": now,
			})
			updated += res.RowsAffected
			return res.Error
		}
		var staying int64
		if err := tx.Model(model).Where("LOWER(server_url) LIKE ?", "https://%").Count(&staying).Error; err != nil {
			return err
		}
		httpsEntriesStaying += int(staying)
		res := tx.Model(model).Where("LOWER(server_url) NOT LIKE ? AND server_url <> ?", "https://%", targetURL).Updates(map[string]any{
			"server_url": targetURL,
			"updated_at": now,
		})
		updated += res.RowsAffected
		return res.Error
	}

	if err := rewriteTable(&KubeCluster{}); err != nil {
		return 0, 0, err
	}
	if err := rewriteTable(&SlurmCluster{}); err != nil {
		return 0, 0, err
	}
	return httpsEntriesStaying, updated, nil
}
