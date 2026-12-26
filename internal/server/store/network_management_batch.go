package store

import (
	"context"
	"fmt"
	"sort"

	"gorm.io/gorm"
)

// ManagementRolesNotFoundError names a node of a batch that does not exist.
type ManagementRolesNotFoundError struct{ UUID string }

func (e *ManagementRolesNotFoundError) Error() string {
	return fmt.Sprintf("node %s not found", e.UUID)
}

func (e *ManagementRolesNotFoundError) Unwrap() error { return ErrNotFound }

// UpdateManagementRolesOff rewrites the switched-off management roles of every
// listed node to next(current) in one transaction: all nodes change or none
// does, and no concurrent batch interleaves. It returns how many nodes changed;
// a node whose set of roles stays the same is not written.
func (s *Store) UpdateManagementRolesOff(uuids []string, next func(current []string) []string) (int, error) {
	return s.updateManagementRolesOff(context.Background(), nil, uuids, next)
}

// UpdateManagementRolesOffAudited is UpdateManagementRolesOff recording one
// audit event per changed node in the same transaction; an unchanged batch
// records no event.
func (s *Store) UpdateManagementRolesOffAudited(ctx context.Context, by Audit, uuids []string, next func(current []string) []string) (int, error) {
	return s.updateManagementRolesOff(ctx, &by, uuids, next)
}

func (s *Store) updateManagementRolesOff(ctx context.Context, by *Audit, uuids []string, next func(current []string) []string) (int, error) {
	unique := map[string]bool{}
	var ordered []string
	for _, uuid := range uuids {
		if !unique[uuid] {
			unique[uuid] = true
			ordered = append(ordered, uuid)
		}
	}
	var changed []string
	write := func(tx *gorm.DB, rec *auditTx) error {
		var nodes []Node
		if err := tx.Select("id", "uuid", "name", "hostname", "management_roles_off").Where("uuid IN ?", ordered).Find(&nodes).Error; err != nil {
			return err
		}
		byUUID := map[string]Node{}
		for _, n := range nodes {
			byUUID[n.UUID] = n
		}
		var objs []AuditObject
		for _, uuid := range ordered {
			node, ok := byUUID[uuid]
			if !ok {
				return &ManagementRolesNotFoundError{UUID: uuid}
			}
			current := DecodeStringList(node.ManagementRolesOff)
			updated := next(current)
			if sameStringSet(current, updated) {
				continue
			}
			if err := tx.Model(&Node{}).Where("id = ?", node.ID).Update("management_roles_off", EncodeStringList(updated)).Error; err != nil {
				return err
			}
			changed = append(changed, uuid)
			objs = append(objs, NodeAuditObject(&node))
		}
		if rec != nil {
			if len(objs) == 0 {
				rec.unchanged()
				return nil
			}
			pub := append([]string(nil), changed...)
			rec.afterCommit(func() {
				for _, uuid := range pub {
					s.publishNode(uuid, "management_roles")
				}
			})
			return rec.ok(objs...)
		}
		return nil
	}
	var err error
	if by != nil {
		err = s.auditedTx(ctx, *by, txOn(s.db), write)
	} else {
		err = s.db.Transaction(func(tx *gorm.DB) error { return write(tx, nil) })
		if err == nil {
			for _, uuid := range changed {
				s.publishNode(uuid, "management_roles")
			}
		}
	}
	if err != nil {
		return 0, err
	}
	return len(changed), nil
}

func sameStringSet(a, b []string) bool {
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	return EncodeStringList(x) == EncodeStringList(y)
}
