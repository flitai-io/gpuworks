package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// CreateSlurmClusterAudited stores a Slurm cluster entry with a fresh
// enrollment token and appends its audit event (never the token) in the same
// transaction.
func (s *Store) CreateSlurmClusterAudited(ctx context.Context, by Audit, c SlurmCluster) (*SlurmCluster, error) {
	c.ID = 0
	c.UUID = auth.NewUUID()
	c.Token = auth.NewToken(24)
	if c.Token == "" {
		return nil, errors.New("generate enrollment token")
	}
	c.TokenHash = HashToken(c.Token)
	c.SlurmClusterName = ""
	c.RevokedAt = nil
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n int64
		if err := tx.Model(&SlurmCluster{}).Where("name = ?", c.Name).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrSlurmClusterNameTaken
		}
		if c.ProviderID != nil {
			if err := tx.Model(&SlurmCluster{}).Where("provider_id = ? AND provider_cluster_id = ?", *c.ProviderID, c.ProviderClusterID).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrSlurmClusterSourceTaken
			}
		}
		if err := tx.Create(&c).Error; err != nil {
			return slurmClusterWriteError(err)
		}
		return rec.ok(SlurmClusterAuditObject(&c))
	})
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func slurmClusterEditableSame(a, b SlurmCluster) bool {
	return a.Name == b.Name && a.AccountUser == b.AccountUser && a.SbatchArgs == b.SbatchArgs &&
		a.IdleReturnSeconds == b.IdleReturnSeconds && a.PendingTimeoutSeconds == b.PendingTimeoutSeconds
}

// UpdateSlurmClusterAudited updates a Slurm cluster's editable settings and
// appends its audit event in the same transaction. Unchanged settings record no
// event.
func (s *Store) UpdateSlurmClusterAudited(ctx context.Context, by Audit, c SlurmCluster) (*SlurmCluster, error) {
	var out SlurmCluster
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.Where("uuid = ?", c.UUID).First(&out).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if slurmClusterEditableSame(out, c) {
			rec.unchanged()
			return nil
		}
		var n int64
		if err := tx.Model(&SlurmCluster{}).Where("name = ? AND id <> ?", c.Name, out.ID).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return ErrSlurmClusterNameTaken
		}
		if err := tx.Model(&out).Select(slurmClusterEditable).Updates(&SlurmCluster{
			Name: c.Name, AccountUser: c.AccountUser, SbatchArgs: c.SbatchArgs,
			IdleReturnSeconds: c.IdleReturnSeconds, PendingTimeoutSeconds: c.PendingTimeoutSeconds,
		}).Error; err != nil {
			return slurmClusterWriteError(err)
		}
		if err := tx.Where("id = ?", out.ID).First(&out).Error; err != nil {
			return err
		}
		return rec.ok(SlurmClusterAuditObject(&out))
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RevokeSlurmClusterAudited revokes a Slurm cluster's enrollment token and
// appends its audit event in the same transaction. Already-revoked clusters
// record no event.
func (s *Store) RevokeSlurmClusterAudited(ctx context.Context, by Audit, uuid string) error {
	now := time.Now().UTC()
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var c SlurmCluster
		if err := tx.Where("uuid = ?", uuid).First(&c).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if c.RevokedAt != nil {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&SlurmCluster{}).Where("id = ?", c.ID).Update("revoked_at", &now).Error; err != nil {
			return err
		}
		return rec.ok(SlurmClusterAuditObject(&c))
	})
}

// DeleteSlurmClusterAudited removes a Slurm cluster none of whose nodes remain
// and appends its audit event in the same transaction.
func (s *Store) DeleteSlurmClusterAudited(ctx context.Context, by Audit, uuid string) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var c SlurmCluster
		if err := tx.Where("uuid = ?", uuid).First(&c).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		var n int64
		if err := tx.Model(&Node{}).Where("slurm_cluster_id > 0 AND slurm_cluster_id = ?", c.ID).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return &InUseError{Code: messages.ErrorSlurmClusterHasNodes, Referrers: []ReferrerGroup{{Kind: "node", Count: int(n)}},
				Fallback: "remove the cluster's nodes first", Err: ErrSlurmClusterHasNodes}
		}
		if err := tx.Where("cluster_id = ?", c.ID).Delete(&SlurmGPUNode{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&c).Error; err != nil {
			return err
		}
		return rec.ok(SlurmClusterAuditObject(&c))
	})
}

// EnrollSlurmNodeAudited is EnrollSlurmNode recording a nodes.enroll audit
// event (actor_kind = enrollment_token, actor_name = cluster.Name) in the same
// transaction strictly when created == true. Idempotent re-enrolls mark the
// request unchanged and write no event (ADR 0104 revision, item 5).
func (s *Store) EnrollSlurmNodeAudited(ctx context.Context, by Audit, token, slurmCluster, nodeName string) (*Node, *SlurmCluster, error) {
	slurmCluster, nodeName = strings.TrimSpace(slurmCluster), strings.TrimSpace(nodeName)
	if slurmCluster == "" || nodeName == "" || len(nodeName) > 64 || len(slurmCluster) > 128 {
		return nil, nil, errors.New("slurm_cluster_name and node_name are required")
	}
	var node Node
	var cluster SlurmCluster
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := tx.Where("token_hash = ? AND revoked_at IS NULL", HashToken(strings.TrimSpace(token))).First(&cluster).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSlurmTokenUnknown
			}
			return err
		}
		switch {
		case cluster.SlurmClusterName == "":
			cluster.SlurmClusterName = slurmCluster
			if err := tx.Model(&cluster).Update("slurm_cluster_name", slurmCluster).Error; err != nil {
				return err
			}
		case cluster.SlurmClusterName != slurmCluster:
			return ErrSlurmClusterMismatch
		}
		if holder, err := slurmNodeHolder(tx, cluster, nodeName, time.Now().UTC()); err != nil || holder != "" {
			if err != nil {
				return err
			}
			return &SlurmNodeTakenError{Entry: holder}
		}
		err := tx.Where(slurmNodeIs, cluster.ID, nodeName).First(&node).Error
		if err == nil {
			rec.unchanged()
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		nodeToken := auth.NewToken(24)
		if nodeToken == "" {
			return errors.New("generate node token")
		}
		node = Node{
			UUID: auth.NewUUID(), Name: nodeName, Token: nodeToken, TokenHash: HashToken(nodeToken),
			State: NodeStateConnecting, ConnectMode: "agent_dial",
			SlurmClusterID: cluster.ID, SlurmNode: nodeName,
		}
		if err := s.insertNodeTx(tx, &node); err != nil {
			return err
		}
		if err := linkSlurmNodeToInstance(tx, cluster, node); err != nil {
			return err
		}
		rec.audit.ActorName = cluster.Name
		n := node
		rec.afterCommit(func() {
			s.publishNode(n.UUID, "pending")
			s.publishNodeFleet(n.ID, NodeInserted)
		})
		return rec.ok(NodeAuditObject(&node))
	})
	if err != nil {
		if cluster.ID != 0 {
			return nil, &cluster, err
		}
		return nil, nil, err
	}
	return &node, &cluster, nil
}
