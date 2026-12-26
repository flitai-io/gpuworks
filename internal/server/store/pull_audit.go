package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// PutSourceCredentialAudited creates or replaces a source credential and
// records its audit event in the same transaction.
func (s *Store) PutSourceCredentialAudited(ctx context.Context, by Audit, id uint, host, username, secret string) (SourceCredentialView, error) {
	host, err := NormalizeCredentialHost(host)
	if err != nil {
		return SourceCredentialView{}, pullSettingError("host", err)
	}
	username = strings.TrimSpace(username)
	if len(username) > 255 {
		return SourceCredentialView{}, pullSettingError("username", fmt.Errorf("username is longer than 255 bytes"))
	}
	if id == 0 && secret == "" {
		return SourceCredentialView{}, pullSettingError("secret", fmt.Errorf("password or token is empty"))
	}
	var cipher string
	if secret != "" {
		if s.secretbox == nil {
			return SourceCredentialView{}, fmt.Errorf("credentials need the server's secret key")
		}
		cipher, err = s.secretbox.Encrypt([]byte(secret))
		if err != nil {
			return SourceCredentialView{}, err
		}
		if len(cipher) > 2048 {
			return SourceCredentialView{}, pullSettingError("secret", fmt.Errorf("password or token is too long"))
		}
	}
	var row SourceCredential
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var clash SourceCredential
		q := tx.Where("host = ?", host)
		if id != 0 {
			q = q.Where("id <> ?", id)
		}
		if err := q.First(&clash).Error; err == nil {
			return pullSettingError("host", fmt.Errorf("a login for %s already exists", host))
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if id != 0 {
			if err := tx.First(&row, id).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNotFound
				}
				return err
			}
		}
		row.Host, row.Username = host, username
		if cipher != "" {
			row.SecretCipher = cipher
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsCredentials) })
		return rec.ok(PullCredentialAuditObject(&row))
	})
	if err != nil {
		return SourceCredentialView{}, err
	}
	return credentialView(row), nil
}

// DeleteSourceCredentialAudited removes a source credential and records its
// audit event in the same transaction.
func (s *Store) DeleteSourceCredentialAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row SourceCredential
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Delete(&SourceCredential{}, id).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsCredentials) })
		return rec.ok(PullCredentialAuditObject(&row))
	})
}

// CreatePullProxyAudited adds a proxy entry and records its audit event in the
// same transaction.
func (s *Store) CreatePullProxyAudited(ctx context.Context, by Audit, spec PullProxySpec, password string) (PullProxySpec, error) {
	spec, err := normalizePullProxy(spec)
	if err != nil {
		return spec, err
	}
	if password != "" && spec.Username == "" {
		return spec, pullSettingError("username", fmt.Errorf("a password needs a user name"))
	}
	cipher, err := s.sealProxyPassword(password)
	if err != nil {
		return spec, err
	}
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var last struct{ Max *int }
		if err := tx.Model(&PullProxy{}).Select("MAX(position) AS max").Scan(&last).Error; err != nil {
			return err
		}
		spec.Position = 0
		if last.Max != nil {
			spec.Position = *last.Max + 1
		}
		row := PullProxy{
			Position: spec.Position, HTTPProxy: spec.HTTPProxy, HTTPSProxy: spec.HTTPSProxy, NoProxy: spec.NoProxy,
			Username: spec.Username, SecretCipher: cipher, ControlPlane: spec.ControlPlane, Note: spec.Note,
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		spec.ID = row.ID
		if err := writeProxyRequirements(tx, row.ID, spec.Requirements); err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsProxies) })
		return rec.ok(PullProxyAuditObject(&row))
	})
	if err != nil {
		return spec, err
	}
	spec.HasSecret, spec.Password = cipher != "", password
	return spec, nil
}

// UpdatePullProxyAudited replaces a proxy entry and records its audit event in
// the same transaction.
func (s *Store) UpdatePullProxyAudited(ctx context.Context, by Audit, id uint, spec PullProxySpec, password *string) (PullProxySpec, error) {
	spec, err := normalizePullProxy(spec)
	if err != nil {
		return spec, err
	}
	var cipher string
	if password != nil {
		if cipher, err = s.sealProxyPassword(*password); err != nil {
			return spec, err
		}
	}
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row PullProxy
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		row.HTTPProxy, row.HTTPSProxy, row.NoProxy = spec.HTTPProxy, spec.HTTPSProxy, spec.NoProxy
		row.Username, row.ControlPlane, row.Note = spec.Username, spec.ControlPlane, spec.Note
		if password != nil {
			row.SecretCipher = cipher
		}
		if row.SecretCipher != "" && row.Username == "" {
			return pullSettingError("username", fmt.Errorf("a password needs a user name"))
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		spec.ID, spec.Position, spec.HasSecret = row.ID, row.Position, row.SecretCipher != ""
		if err := writeProxyRequirements(tx, row.ID, spec.Requirements); err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsProxies) })
		return rec.ok(PullProxyAuditObject(&row))
	})
	if err != nil {
		return spec, err
	}
	return spec, nil
}

// DeletePullProxyAudited removes a proxy entry and records its audit event in
// the same transaction.
func (s *Store) DeletePullProxyAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row PullProxy
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Delete(&PullProxy{}, id).Error; err != nil {
			return err
		}
		if err := tx.Where("proxy_id = ?", id).Delete(&PullProxyRequirement{}).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsProxies) })
		return rec.ok(PullProxyAuditObject(&row))
	})
}

// ReorderPullProxiesAudited sets the match order of proxy entries and records
// one audit event per moved proxy in the same transaction. An unchanged order
// records no event.
func (s *Store) ReorderPullProxiesAudited(ctx context.Context, by Audit, ids []uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var existing []PullProxy
		if err := tx.Find(&existing).Error; err != nil {
			return err
		}
		wrong := pullSettingError("order", fmt.Errorf("the order must name each of the %d proxies exactly once", len(existing)))
		if len(existing) != len(ids) {
			return wrong
		}
		byID := make(map[uint]PullProxy, len(existing))
		for _, row := range existing {
			byID[row.ID] = row
		}
		seen := make(map[uint]bool, len(existing))
		for _, id := range ids {
			if _, ok := byID[id]; !ok || seen[id] {
				return wrong
			}
			seen[id] = true
		}
		var moved []AuditObject
		for i, id := range ids {
			row := byID[id]
			if row.Position == i {
				continue
			}
			if err := tx.Model(&PullProxy{}).Where("id = ?", id).Update("position", i).Error; err != nil {
				return err
			}
			moved = append(moved, PullProxyAuditObject(&row))
		}
		if len(moved) == 0 {
			rec.unchanged()
			return nil
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsProxies) })
		return rec.ok(moved...)
	})
}

// CreatePullSourceRuleAudited adds a source rule and records its audit event
// in the same transaction.
func (s *Store) CreatePullSourceRuleAudited(ctx context.Context, by Audit, spec PullSourceRuleSpec) (PullSourceRuleSpec, error) {
	spec, err := normalizePullSourceRule(spec)
	if err != nil {
		return spec, err
	}
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var last struct{ Max *int }
		if err := tx.Model(&PullSourceRule{}).Select("MAX(position) AS max").Scan(&last).Error; err != nil {
			return err
		}
		spec.Position = 0
		if last.Max != nil {
			spec.Position = *last.Max + 1
		}
		row := PullSourceRule{Position: spec.Position, Match: spec.Match, AllowUpstream: spec.AllowUpstream, ControlPlane: spec.ControlPlane, Note: spec.Note}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		spec.ID = row.ID
		if err := writeRuleChildren(tx, row.ID, spec); err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsRules) })
		return rec.ok(PullSourceRuleAuditObject(&row))
	})
	if err != nil {
		return spec, err
	}
	return spec, nil
}

// UpdatePullSourceRuleAudited replaces a source rule and records its audit
// event in the same transaction.
func (s *Store) UpdatePullSourceRuleAudited(ctx context.Context, by Audit, id uint, spec PullSourceRuleSpec) (PullSourceRuleSpec, error) {
	spec, err := normalizePullSourceRule(spec)
	if err != nil {
		return spec, err
	}
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row PullSourceRule
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		row.Match, row.AllowUpstream, row.ControlPlane, row.Note = spec.Match, spec.AllowUpstream, spec.ControlPlane, spec.Note
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		spec.ID, spec.Position = row.ID, row.Position
		if err := writeRuleChildren(tx, row.ID, spec); err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsRules) })
		return rec.ok(PullSourceRuleAuditObject(&row))
	})
	if err != nil {
		return spec, err
	}
	return spec, nil
}

// DeletePullSourceRuleAudited removes a source rule and records its audit
// event in the same transaction.
func (s *Store) DeletePullSourceRuleAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row PullSourceRule
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Delete(&PullSourceRule{}, id).Error; err != nil {
			return err
		}
		if err := tx.Where("rule_id = ?", id).Delete(&PullSourceRuleEndpoint{}).Error; err != nil {
			return err
		}
		if err := tx.Where("rule_id = ?", id).Delete(&PullSourceRuleRequirement{}).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsRules) })
		return rec.ok(PullSourceRuleAuditObject(&row))
	})
}

// ReorderPullSourceRulesAudited sets the order of pull source rules and
// records one audit event per moved rule in the same transaction. An unchanged
// order records no event.
func (s *Store) ReorderPullSourceRulesAudited(ctx context.Context, by Audit, ids []uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var existing []PullSourceRule
		if err := tx.Find(&existing).Error; err != nil {
			return err
		}
		wrong := pullSettingError("order", fmt.Errorf("the order must name each of the %d rules exactly once", len(existing)))
		if len(existing) != len(ids) {
			return wrong
		}
		byID := make(map[uint]PullSourceRule, len(existing))
		for _, row := range existing {
			byID[row.ID] = row
		}
		seen := make(map[uint]bool, len(existing))
		for _, id := range ids {
			if _, ok := byID[id]; !ok || seen[id] {
				return wrong
			}
			seen[id] = true
		}
		var moved []AuditObject
		for i, id := range ids {
			row := byID[id]
			if row.Position == i {
				continue
			}
			if err := tx.Model(&PullSourceRule{}).Where("id = ?", id).Update("position", i).Error; err != nil {
				return err
			}
			moved = append(moved, PullSourceRuleAuditObject(&row))
		}
		if len(moved) == 0 {
			rec.unchanged()
			return nil
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsRules) })
		return rec.ok(moved...)
	})
}

// CreateSyncGroupAudited adds a sync group and records its audit event in the
// same transaction.
func (s *Store) CreateSyncGroupAudited(ctx context.Context, by Audit, spec SyncGroupSpec) (SyncGroupSpec, error) {
	spec, err := normalizeSyncGroup(spec)
	if err != nil {
		return spec, err
	}
	if err := s.checkSyncGroupName(spec.Name, 0); err != nil {
		return spec, err
	}
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		row := SyncGroup{Name: spec.Name, RateLimitKiB: spec.RateLimitKiB}
		if err := tx.Create(&row).Error; err != nil {
			return syncGroupWriteError(err)
		}
		spec.ID = row.ID
		if err := writeGroupRequirements(tx, row.ID, spec.Requirements); err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsSyncGroups) })
		return rec.ok(SyncGroupAuditObject(&row))
	})
	if err != nil {
		return spec, err
	}
	return spec, nil
}

// UpdateSyncGroupAudited replaces a sync group and records its audit event in
// the same transaction.
func (s *Store) UpdateSyncGroupAudited(ctx context.Context, by Audit, id uint, spec SyncGroupSpec) (SyncGroupSpec, error) {
	var exists SyncGroup
	if err := s.db.Select("id").First(&exists, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return spec, ErrNotFound
		}
		return spec, err
	}
	spec, err := normalizeSyncGroup(spec)
	if err != nil {
		return spec, err
	}
	if err := s.checkSyncGroupName(spec.Name, id); err != nil {
		return spec, err
	}
	err = s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		result := tx.Model(&SyncGroup{}).Where("id = ?", id).Updates(map[string]any{"name": spec.Name, "rate_limit_ki_b": spec.RateLimitKiB})
		if result.Error != nil {
			return syncGroupWriteError(result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrNotFound
		}
		spec.ID = id
		if err := writeGroupRequirements(tx, id, spec.Requirements); err != nil {
			return err
		}
		row := SyncGroup{ID: id, Name: spec.Name, RateLimitKiB: spec.RateLimitKiB}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsSyncGroups) })
		return rec.ok(SyncGroupAuditObject(&row))
	})
	if err != nil {
		return spec, err
	}
	return spec, nil
}

// DeleteSyncGroupAudited removes a sync group and records its audit event in
// the same transaction.
func (s *Store) DeleteSyncGroupAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var row SyncGroup
		if err := tx.First(&row, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Delete(&SyncGroup{}, id).Error; err != nil {
			return err
		}
		if err := tx.Where("group_id = ?", id).Delete(&SyncGroupRequirement{}).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.pullSettingsChanged(PullSettingsSyncGroups) })
		return rec.ok(SyncGroupAuditObject(&row))
	})
}
