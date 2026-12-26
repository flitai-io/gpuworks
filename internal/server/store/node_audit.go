package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// PendingNodeOptions are the initial fields of a manually created or SSH-installed
// pending node, stored atomically with its audit event.
type PendingNodeOptions struct {
	Name              string
	ConnectMode       string
	ServerURL         string
	ServerDialListen  string
	ServerDialAddress string
	RuntimePreference string
}

// CreateNodePendingAudited creates a pending node with its initial connection
// settings and records the enrollment event in the same transaction.
func (s *Store) CreateNodePendingAudited(ctx context.Context, by Audit, opt PendingNodeOptions) (*Node, string, error) {
	name := strings.TrimSpace(opt.Name)
	if len(name) > 255 {
		return nil, "", errors.New("node name is too long")
	}
	connectMode := "agent_dial"
	if strings.TrimSpace(opt.ConnectMode) == "server_dial" {
		connectMode = "server_dial"
	}
	runtimePref := strings.ToLower(strings.TrimSpace(opt.RuntimePreference))
	if runtimePref != "" && !proto.ValidRuntimePreference(runtimePref) {
		return nil, "", fmt.Errorf("invalid runtime preference %q", runtimePref)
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
		ServerURL:         strings.TrimRight(strings.TrimSpace(opt.ServerURL), "/"),
		ServerDialListen:  strings.TrimSpace(opt.ServerDialListen),
		ServerDialAddress: strings.TrimSpace(opt.ServerDialAddress),
		RuntimePreference: runtimePref,
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		if err := s.insertNodeTx(tx, n); err != nil {
			return err
		}
		rec.afterCommit(func() {
			s.publishNode(n.UUID, "pending")
			s.publishNodeFleet(n.ID, NodeInserted)
		})
		return rec.ok(NodeAuditObject(n))
	})
	if err != nil {
		return nil, "", err
	}
	return n, token, nil
}

// RenameNodeAudited changes a node's display name and records the audit event
// in the same transaction. An unchanged name records no event.
func (s *Store) RenameNodeAudited(ctx context.Context, by Audit, uuid, name string) (*Node, error) {
	name = strings.TrimSpace(name)
	if len(name) > 255 {
		return nil, errors.New("node name is too long")
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Node
		if err := tx.Where("uuid = ?", uuid).First(&n).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if n.Name == name {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&Node{}).Where("id = ?", n.ID).Update("name", name).Error; err != nil {
			return err
		}
		n.Name = name
		rec.afterCommit(func() { s.publishNode(uuid, "name") })
		return rec.ok(NodeAuditObject(&n))
	})
	if err != nil {
		return nil, err
	}
	return s.NodeWithGPUs(uuid)
}

// RegenerateNodeTokenAudited replaces a node's authentication token and records
// the audit event (never the token) in the same transaction.
func (s *Store) RegenerateNodeTokenAudited(ctx context.Context, by Audit, uuid string) (*Node, string, error) {
	token := auth.NewToken(24)
	if token == "" {
		return nil, "", errors.New("generate node token")
	}
	err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Node
		if err := tx.Where("uuid = ?", uuid).First(&n).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Model(&Node{}).Where("id = ?", n.ID).Updates(map[string]any{
			"token": token, "token_hash": HashToken(token),
		}).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishNode(uuid, "token") })
		return rec.ok(NodeAuditObject(&n))
	})
	if err != nil {
		return nil, "", err
	}
	n, err := s.NodeWithGPUs(uuid)
	return n, token, err
}

// SetNodeRuntimePreferenceAudited persists the operator's runtime preference
// and records the audit event in the same transaction.
func (s *Store) SetNodeRuntimePreferenceAudited(ctx context.Context, by Audit, uuid, preference string) error {
	preference = strings.ToLower(strings.TrimSpace(preference))
	if preference == "" {
		preference = proto.RuntimePreferenceAuto
	}
	if !proto.ValidRuntimePreference(preference) {
		return fmt.Errorf("invalid runtime preference %q", preference)
	}
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Node
		if err := tx.Where("uuid = ?", uuid).First(&n).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Model(&Node{}).Where("id = ?", n.ID).Update("runtime_preference", preference).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishNode(uuid, "runtime_preference") })
		return rec.ok(NodeAuditObject(&n))
	})
}

// SetNodeServerDialAddressAudited updates the server-dial endpoint and records
// the audit event in the same transaction. An unchanged value records no event.
func (s *Store) SetNodeServerDialAddressAudited(ctx context.Context, by Audit, uuid, addr string) error {
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Node
		if err := tx.Where("uuid = ?", uuid).First(&n).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if n.ServerDialAddress == addr {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&Node{}).Where("id = ?", n.ID).Update("server_dial_address", addr).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishNode(uuid, "server_dial_address") })
		return rec.ok(NodeAuditObject(&n))
	})
}

// SetNodeServerURLAudited updates the control-plane server URL for a node and
// records the audit event in the same transaction. An unchanged value records
// no event.
func (s *Store) SetNodeServerURLAudited(ctx context.Context, by Audit, uuid, serverURL string) error {
	serverURL = strings.TrimRight(strings.TrimSpace(serverURL), "/")
	return s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var n Node
		if err := tx.Where("uuid = ?", uuid).First(&n).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if n.ServerURL == serverURL {
			rec.unchanged()
			return nil
		}
		if err := tx.Model(&Node{}).Where("id = ?", n.ID).Update("server_url", serverURL).Error; err != nil {
			return err
		}
		rec.afterCommit(func() { s.publishNode(uuid, "server_url") })
		return rec.ok(NodeAuditObject(&n))
	})
}

// NodeEvictionItem identifies one replica leader to drain as part of evicting
// a node.
type NodeEvictionItem struct {
	DeploymentID uint
	TenantID     TenantID
	LeaderUUID   string
}

// EvictNodeLeaders drains every leader in items that is still filling its
// replica. Each leader is its own write so a failure on a later leader leaves
// earlier evictions committed and recorded; the first transitioned leader
// commits the node audit event in the same transaction. Leaders that already
// moved on are skipped; if none were transitioned, the request is marked
// unchanged.
func (s *Store) EvictNodeLeaders(ctx context.Context, by Audit, nodeUUID string, items []NodeEvictionItem, message, actor string) ([]string, error) {
	node, err := s.NodeByUUID(nodeUUID)
	if err != nil {
		return nil, err
	}
	evicted := []string{}
	recorded := false
	for _, item := range items {
		if !recorded {
			err := s.auditedTx(ctx, by, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
				rows, err := transitionInstances(tx, item.DeploymentID, []string{item.LeaderUUID}, ReplicaFillingStates(), proto.InstDraining, message)
				if err != nil {
					return err
				}
				rec.afterCommit(func() {
					s.announceTransition(rows, proto.InstDraining, message)
					s.recordNodeEvictionEvent(item, node.UUID, actor)
				})
				return rec.ok(NodeAuditObject(node))
			})
			if errors.Is(err, ErrStateChanged) {
				continue
			}
			if err != nil {
				return nil, err
			}
			recorded = true
			evicted = append(evicted, item.LeaderUUID)
			continue
		}
		err := s.TransitionInstances(item.DeploymentID, []string{item.LeaderUUID}, ReplicaFillingStates(), proto.InstDraining, message)
		if errors.Is(err, ErrStateChanged) {
			continue
		}
		if err != nil {
			return nil, err
		}
		evicted = append(evicted, item.LeaderUUID)
		s.recordNodeEvictionEvent(item, node.UUID, actor)
	}
	if !recorded {
		by.Mark.NoteUnchanged()
	}
	slices.Sort(evicted)
	return evicted, nil
}

func (s *Store) recordNodeEvictionEvent(item NodeEvictionItem, nodeUUID, actor string) {
	params := map[string]any{"instance": item.LeaderUUID, "drain": true, "evicted_from": nodeUUID}
	if actor != "" {
		params["actor"] = actor
	}
	s.AddDeploymentEventCode(item.TenantID, item.DeploymentID, EventKindSchedule, EventReplicaRestarted, params)
}
