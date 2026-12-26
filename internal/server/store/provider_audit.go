package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
	cloudstore "gpuworks.ai/gpuworks/internal/server/store/zstack/cloud"
)

// CreateProviderAudited persists a provider with pre-encrypted credentials and
// records its audit event in the same transaction.
func (s *Store) CreateProviderAudited(ctx context.Context, by Audit, p *Provider) (*Provider, error) {
	if p.State == "" {
		p.State = "valid"
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.Create(p).Error; err != nil {
			return err
		}
		id := p.ID
		rec.afterCommit(func() { s.Bus.PublishChange("provider", uintKey(id), "created") })
		return rec.ok(ProviderAuditObject(p))
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}

// UpdateProviderAudited updates a provider's display name, encrypted
// credentials, and state and records its audit event in the same transaction.
func (s *Store) UpdateProviderAudited(ctx context.Context, by Audit, id uint, name, credsCipher, state string) (*Provider, error) {
	var updated Provider
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var existing Provider
		if err := tx.First(&existing, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		updates := map[string]any{
			"name":         name,
			"creds_cipher": credsCipher,
		}
		if state != "" {
			updates["state"] = state
		}
		if err := tx.Model(&Provider{}).Where("id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.First(&updated, id).Error; err != nil {
			return err
		}
		return rec.ok(ProviderAuditObject(&updated))
	})
	if err != nil {
		return nil, err
	}
	return &updated, nil
}

// DeleteProviderAudited removes a provider and its instances, recording its
// audit event in the same transaction. Deleting an absent provider is
// idempotent and leaves no event.
func (s *Store) DeleteProviderAudited(ctx context.Context, by Audit, id uint) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var p Provider
		err := tx.First(&p, id).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			rec.unchanged()
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Where("provider_id = ?", id).Delete(&ProviderInstance{}).Error; err != nil {
			return err
		}
		if err := tx.Where("provider_id = ?", id).Delete(&ProviderBootstrapToken{}).Error; err != nil {
			return err
		}
		if err := tx.Where("provider_id = ?", id).Delete(&cloudstore.CloudHost{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&KubeCluster{}).Where("provider_id = ?", id).Updates(map[string]any{"provider_id": nil, "provider_cluster_id": ""}).Error; err != nil {
			return err
		}
		if err := tx.Model(&SlurmCluster{}).Where("provider_id = ?", id).Updates(map[string]any{"provider_id": nil, "provider_cluster_id": ""}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&Provider{}, id).Error; err != nil {
			return err
		}
		return rec.ok(ProviderAuditObject(&p))
	})
}

// SyncProviderInstancesAudited updates a provider's state, synced_at, and
// instance rows in one transaction together with its audit event.
func (s *Store) SyncProviderInstancesAudited(ctx context.Context, by Audit, providerID uint, state string, listed []ProviderInstance) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var p Provider
		if err := tx.First(&p, providerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		updates := map[string]any{"synced_at": time.Now().UTC()}
		if state != "" {
			updates["state"] = state
		}
		if err := tx.Model(&Provider{}).Where("id = ?", providerID).UpdateColumns(updates).Error; err != nil {
			return err
		}
		keep := make([]string, 0, len(listed))
		for i := range listed {
			pi := listed[i]
			pi.ProviderID = providerID
			if err := upsertProviderInstance(tx, &pi); err != nil {
				return fmt.Errorf("persist provider instance %s: %w", pi.ExternalID, err)
			}
			keep = append(keep, pi.ExternalID)
		}
		query := tx.Where("provider_id = ?", providerID)
		if len(keep) > 0 {
			query = query.Where("external_id NOT IN ?", keep)
		}
		var gone []ProviderInstance
		if err := query.Find(&gone).Error; err != nil {
			return err
		}
		stopped, err := removeProviderInstances(tx, gone)
		if err != nil {
			return err
		}
		rec.afterCommit(func() {
			s.publishRecoveryStopped(stopped)
			s.Bus.PublishChange("provider", uintKey(providerID), "synced")
		})
		return rec.ok(ProviderAuditObject(&p))
	})
}

// DeleteProviderInstanceAudited removes one instance row after vendor release
// and records its audit event in the same transaction.
func (s *Store) DeleteProviderInstanceAudited(ctx context.Context, by Audit, providerID uint, externalID string) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var p Provider
		if err := tx.First(&p, providerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var gone []ProviderInstance
		if err := tx.Where("provider_id = ? AND external_id = ?", providerID, externalID).Find(&gone).Error; err != nil {
			return err
		}
		stopped, err := removeProviderInstances(tx, gone)
		if err != nil {
			return err
		}
		rec.afterCommit(func() {
			s.publishRecoveryStopped(stopped)
			s.Bus.PublishChange("provider", uintKey(providerID), "instance_deleted")
		})
		return rec.ok(ProviderAuditObject(&p))
	})
}

// ProviderInstallNodeOptions configures the pending node created for a cloud
// provider agent installation.
type ProviderInstallNodeOptions struct {
	ProviderID        uint
	ExternalID        string
	Name              string
	ConnectMode       string
	ServerURL         string
	ServerDialAddress string
	ServerDialListen  string
}

// CreateProviderInstallNodeAudited creates the pending node, links it to the
// provider instance, stores its connection settings, and records the audit
// event in one transaction.
func (s *Store) CreateProviderInstallNodeAudited(ctx context.Context, by Audit, opts ProviderInstallNodeOptions) (*Node, string, error) {
	name := strings.TrimSpace(opts.Name)
	if len(name) > 255 {
		return nil, "", errors.New("node name is too long")
	}
	connectMode := "agent_dial"
	if strings.TrimSpace(opts.ConnectMode) == "server_dial" {
		connectMode = "server_dial"
	}
	token := auth.NewToken(24)
	if token == "" {
		return nil, "", errors.New("generate node token")
	}
	n := &Node{
		UUID:              auth.NewUUID(),
		Name:              name,
		Token:             token,
		TokenHash:         HashToken(token),
		State:             NodeStateConnecting,
		ConnectMode:       connectMode,
		ServerURL:         strings.TrimRight(strings.TrimSpace(opts.ServerURL), "/"),
		ServerDialAddress: opts.ServerDialAddress,
		ServerDialListen:  strings.TrimSpace(opts.ServerDialListen),
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := s.insertNodeTx(tx, n); err != nil {
			return err
		}
		if err := tx.Model(&ProviderInstance{}).
			Where("provider_id = ? AND external_id = ?", opts.ProviderID, opts.ExternalID).
			Update("node_id", n.ID).Error; err != nil {
			return err
		}
		nodeID, nodeUUID := n.ID, n.UUID
		rec.afterCommit(func() {
			s.publishNode(nodeUUID, "pending")
			s.publishNodeFleet(nodeID, NodeInserted)
		})
		return rec.ok(NodeAuditObject(n))
	})
	if err != nil {
		return nil, "", err
	}
	return n, token, nil
}
