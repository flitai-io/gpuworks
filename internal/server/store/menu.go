package store

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"gpuworks.ai/gpuworks/internal/server/menu"
)

// ErrMenuRevisionConflict: the menu was saved by someone else since the
// revision the caller based its save on.
var ErrMenuRevisionConflict = errors.New("the menu changed since it was read")

const menuStateID = 1

// menuEvent is the bus topic of menu saves and resets.
const menuEvent = "console_menu"

// MenuRevision is the revision of the stored customization (0 before the
// first save): one read by primary key, what decides whether cached menus
// are current.
func (s *Store) MenuRevision() (int64, error) {
	var state MenuState
	err := s.reader().Select("revision").Where("id = ?", menuStateID).Take(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	return state.Revision, err
}

// MenuOverrides reads the whole customization in one read transaction, so the
// header and the rows belong to the same revision.
func (s *Store) MenuOverrides() (menu.Overrides, error) {
	var out menu.Overrides
	err := s.reader().Transaction(func(tx *gorm.DB) error {
		var state MenuState
		if err := tx.Where("id = ?", menuStateID).Take(&state).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var groups []MenuGroupOverride
		if err := tx.Order("entry_id").Find(&groups).Error; err != nil {
			return err
		}
		var items []MenuItemOverride
		if err := tx.Order("entry_id").Find(&items).Error; err != nil {
			return err
		}
		var roles []MenuItemRole
		if err := tx.Order("entry_id, role").Find(&roles).Error; err != nil {
			return err
		}
		out = menuOverridesFromRows(state, groups, items, roles)
		return nil
	})
	return out, err
}

func menuOverridesFromRows(state MenuState, groups []MenuGroupOverride, items []MenuItemOverride, roles []MenuItemRole) menu.Overrides {
	out := menu.Overrides{Revision: state.Revision, Landing: state.LandingItem, UpdatedBy: state.UpdatedBy, UpdatedAt: state.UpdatedAt}
	for _, g := range groups {
		out.Groups = append(out.Groups, menu.GroupOverride{
			ID: g.EntryID, Custom: g.Custom, Position: g.Position, Hidden: g.Hidden,
			Label: menu.Text{EN: g.LabelEN, ZH: g.LabelZH},
		})
	}
	byItem := map[string][]menu.Role{}
	for _, r := range roles {
		byItem[r.EntryID] = append(byItem[r.EntryID], menu.Role(r.Role))
	}
	for _, it := range items {
		ov := menu.ItemOverride{
			ID: it.EntryID, Custom: it.Custom, Group: it.GroupID, Position: it.Position, Hidden: it.Hidden,
			Label: menu.Text{EN: it.LabelEN, ZH: it.LabelZH}, RolesSet: it.RolesSet, Icon: it.Icon,
			Target: menu.Target{Kind: menu.TargetKind(it.TargetKind), URL: it.TargetURL, Path: it.TargetPath},
		}
		if it.RolesSet {
			ov.Roles = append([]menu.Role{}, byItem[it.EntryID]...)
		}
		out.Items = append(out.Items, ov)
	}
	return out
}

// SaveMenu replaces the customization with o in one transaction, unless the
// stored revision is no longer base (ErrMenuRevisionConflict). Item rows
// named in keep (contributed entries whose extension is not installed now)
// survive the replacement untouched. It returns the new revision.
func (s *Store) SaveMenu(ctx context.Context, base int64, o menu.Overrides, keep []string, by string) (int64, error) {
	return s.writeMenu(ctx, base, by, func(tx *gorm.DB) error {
		if err := tx.Where("1 = 1").Delete(&MenuGroupOverride{}).Error; err != nil {
			return err
		}
		del := tx.Where("1 = 1")
		if len(keep) > 0 {
			del = tx.Where("entry_id NOT IN ?", keep)
		}
		if err := del.Delete(&MenuItemOverride{}).Error; err != nil {
			return err
		}
		delRoles := tx.Where("1 = 1")
		if len(keep) > 0 {
			delRoles = tx.Where("entry_id NOT IN ?", keep)
		}
		if err := delRoles.Delete(&MenuItemRole{}).Error; err != nil {
			return err
		}
		groups, items, roles := menuRows(o)
		if len(groups) > 0 {
			if err := tx.Create(&groups).Error; err != nil {
				return err
			}
		}
		if len(items) > 0 {
			if err := tx.Create(&items).Error; err != nil {
				return err
			}
		}
		if len(roles) > 0 {
			return tx.Create(&roles).Error
		}
		return nil
	}, o.Landing)
}

// ResetMenu drops every override, the dormant ones included, and the landing
// choice: the menu is the catalog's again.
func (s *Store) ResetMenu(ctx context.Context, base int64, by string) (int64, error) {
	return s.writeMenu(ctx, base, by, func(tx *gorm.DB) error {
		for _, model := range []any{&MenuGroupOverride{}, &MenuItemOverride{}, &MenuItemRole{}} {
			if err := tx.Where("1 = 1").Delete(model).Error; err != nil {
				return err
			}
		}
		return nil
	}, "")
}

// writeMenu checks the revision, runs replace and moves the header to the
// next revision, all in one business write transaction, and announces the
// change after the commit.
func (s *Store) writeMenu(ctx context.Context, base int64, by string, replace func(*gorm.DB) error, landing string) (int64, error) {
	var next int64
	err := s.withBusinessWriteTx(ctx, func(tx *gorm.DB) error {
		var state MenuState
		err := tx.Where("id = ?", menuStateID).Take(&state).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if state.Revision != base {
			return ErrMenuRevisionConflict
		}
		if err := replace(tx); err != nil {
			return err
		}
		next = base + 1
		state = MenuState{ID: menuStateID, Revision: next, LandingItem: landing, UpdatedBy: by, UpdatedAt: time.Now().UTC()}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&state).Error
	})
	if err != nil {
		return 0, err
	}
	s.Bus.PublishChange(menuEvent, "", "updated")
	return next, nil
}

func menuRows(o menu.Overrides) ([]MenuGroupOverride, []MenuItemOverride, []MenuItemRole) {
	groups := make([]MenuGroupOverride, 0, len(o.Groups))
	for _, g := range o.Groups {
		groups = append(groups, MenuGroupOverride{
			EntryID: g.ID, Custom: g.Custom, Position: g.Position, Hidden: g.Hidden,
			LabelEN: g.Label.EN, LabelZH: g.Label.ZH,
		})
	}
	items := make([]MenuItemOverride, 0, len(o.Items))
	var roles []MenuItemRole
	for _, it := range o.Items {
		items = append(items, MenuItemOverride{
			EntryID: it.ID, Custom: it.Custom, GroupID: it.Group, Position: it.Position, Hidden: it.Hidden,
			LabelEN: it.Label.EN, LabelZH: it.Label.ZH, RolesSet: it.RolesSet, Icon: it.Icon,
			TargetKind: string(it.Target.Kind), TargetURL: it.Target.URL, TargetPath: it.Target.Path,
		})
		if it.RolesSet {
			for _, r := range it.Roles {
				roles = append(roles, MenuItemRole{EntryID: it.ID, Role: string(r)})
			}
		}
	}
	return groups, items, roles
}
