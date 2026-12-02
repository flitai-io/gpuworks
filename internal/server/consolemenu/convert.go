package consolemenu

// Conversions between the wire types and the menu rules.

import (
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/menu"
)

// overridesFromSave turns a save into overrides: labels trimmed, a move to
// the item's own default group dropped, entries that change nothing left out.
func overridesFromSave(c menu.Catalog, req dto.MenuSave) menu.Overrides {
	o := menu.Overrides{Revision: req.Revision, Landing: strings.TrimSpace(req.Landing)}
	for _, g := range req.Groups {
		ov := menu.GroupOverride{ID: g.ID, Custom: g.Custom, Position: g.Position, Hidden: g.Hidden, Label: menuText(g.Label)}
		if c.HasGroup(ov.ID) && !ov.Custom && ov.Position == nil && !ov.Hidden && ov.Label.Empty() {
			continue
		}
		o.Groups = append(o.Groups, ov)
	}
	for _, it := range req.Items {
		ov := menu.ItemOverride{ID: it.ID, Custom: it.Custom, Group: it.Group, Position: it.Position, Hidden: it.Hidden,
			Label: menuText(it.Label), Icon: it.Icon}
		ci, known := c.Item(it.ID)
		if known && ci.Group == ov.Group && !ov.Custom {
			ov.Group = ""
		}
		if it.Roles != nil {
			ov.RolesSet, ov.Roles = true, []menu.Role{}
			for _, r := range *it.Roles {
				ov.Roles = append(ov.Roles, menu.Role(r))
			}
		}
		if it.Target != nil {
			ov.Target = menu.Target{Kind: menu.TargetKind(it.Target.Kind), Path: strings.TrimSpace(it.Target.Path), URL: strings.TrimSpace(it.Target.URL)}
		}
		// Only a known entry is dropped: an unknown one goes on to be
		// refused by name.
		if known && !ov.Custom && ov.Group == "" && ov.Position == nil && !ov.Hidden && ov.Label.Empty() && !ov.RolesSet && ov.Icon == "" && ov.Target == (menu.Target{}) {
			continue
		}
		o.Items = append(o.Items, ov)
	}
	return o
}

func menuText(t dto.MenuText) menu.Text {
	return menu.Text{EN: strings.TrimSpace(t.EN), ZH: strings.TrimSpace(t.ZH)}
}

func menuTextDTO(t menu.Text) *dto.MenuText {
	if t.Empty() {
		return nil
	}
	return &dto.MenuText{EN: t.EN, ZH: t.ZH}
}

func menuTargetDTO(t menu.Target) dto.MenuTarget {
	return dto.MenuTarget{Kind: string(t.Kind), Path: t.Path, URL: t.URL}
}

func consoleMenuDTO(revision int64, m menu.Menu) dto.ConsoleMenu {
	out := dto.ConsoleMenu{Revision: revision, Landing: m.Landing, Groups: make([]dto.ConsoleMenuGroup, 0, len(m.Groups))}
	for _, g := range m.Groups {
		dg := dto.ConsoleMenuGroup{ID: g.ID, LabelKey: g.LabelKey, Label: menuTextDTO(g.Label), Items: make([]dto.ConsoleMenuItem, 0, len(g.Items))}
		for _, it := range g.Items {
			dg.Items = append(dg.Items, dto.ConsoleMenuItem{
				ID: it.ID, Source: string(it.Source), LabelKey: it.LabelKey, Label: menuTextDTO(it.Label), Icon: it.Icon,
				Target: menuTargetDTO(it.Target), Also: append([]string(nil), it.Also...), Locked: it.Locked,
			})
		}
		out.Groups = append(out.Groups, dg)
	}
	return out
}

func roleStrings(roles []menu.Role) []string {
	out := make([]string, 0, len(roles))
	for _, r := range roles {
		out = append(out, string(r))
	}
	return out
}

func menuEditorDTO(c menu.Catalog, o menu.Overrides) dto.MenuEditor {
	out := dto.MenuEditor{
		Revision: o.Revision, UpdatedBy: o.UpdatedBy, Landing: o.Landing, DefaultLanding: menu.DefaultLanding,
		Roles: roleStrings(menu.Roles), Icons: append([]string(nil), menu.Icons...),
		Groups: []dto.MenuEditorGroup{}, Defaults: []dto.MenuDefaultGroup{},
		Limits: dto.MenuEditorLimits{Label: menu.MaxLabel, URL: menu.MaxURL, CustomGroups: menu.MaxCustomGroups, CustomItems: menu.MaxCustomItems},
	}
	if !o.UpdatedAt.IsZero() {
		at := o.UpdatedAt.UTC()
		out.UpdatedAt = &at
	}
	for _, g := range menu.Layout(c, o) {
		eg := dto.MenuEditorGroup{ID: g.ID, Source: string(g.Source), LabelKey: g.LabelKey,
			Label: dto.MenuText{EN: g.Label.EN, ZH: g.Label.ZH}, Hidden: g.Hidden, Items: []dto.MenuEditorItem{}}
		for _, it := range g.Items {
			ov, _ := itemOverride(o, it.ID)
			allowed := menu.Roles
			if it.Source != menu.SourceCustom {
				allowed = it.AllowedRoles()
			}
			eg.Items = append(eg.Items, dto.MenuEditorItem{
				ID: it.ID, Source: string(it.Source), LabelKey: it.LabelKey, Label: dto.MenuText{EN: it.Label.EN, ZH: it.Label.ZH},
				Icon: it.Icon, Target: menuTargetDTO(it.Target), Hidden: it.Hidden,
				Roles: roleStrings(it.Roles), RolesSet: ov.RolesSet, AllowedRoles: roleStrings(allowed),
				DefaultGroup: it.DefaultGroup, Required: it.ID == menu.SettingsItem,
			})
		}
		out.Groups = append(out.Groups, eg)
	}
	for _, g := range menu.Layout(c, menu.Overrides{}) {
		dg := dto.MenuDefaultGroup{ID: g.ID, Items: []string{}}
		for _, it := range g.Items {
			dg.Items = append(dg.Items, it.ID)
		}
		out.Defaults = append(out.Defaults, dg)
	}
	return out
}

func itemOverride(o menu.Overrides, id string) (menu.ItemOverride, bool) {
	for _, it := range o.Items {
		if it.ID == id {
			return it, true
		}
	}
	return menu.ItemOverride{}, false
}
