package api

import (
	"errors"
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/menu"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Console menu management (ADR 0111). The effective menu travels in the
// console manifest (viewerMenu); administrators read the editable model,
// preview, save and reset it here. The rules live in internal/server/menu;
// this file decodes, calls and maps.

// menuBodyLimit bounds a save: 160 entries of a few hundred bytes each.
const menuBodyLimit = 256 << 10

// menuCache is the resolved-menu cache over the built-in entries and the
// compiled extensions' contributions, made once their entries are known.
func (a *apiHandlers) menuCache() *menu.Cache {
	a.menusOnce.Do(func() {
		a.menus = menu.NewCache(menu.Builtin().WithContributions(a.menuContributions))
	})
	return a.menus
}

// menuAccess answers a feature key from the server's feature gate.
func (a *apiHandlers) menuAccess(feature string) menu.Access {
	switch a.d.Extensions.Features.Access(featuregate.Key(feature)) {
	case featuregate.Hidden:
		return menu.AccessHidden
	case featuregate.Locked:
		return menu.AccessLocked
	default:
		return menu.AccessShown
	}
}

// menuOverrides reads the stored customization; a router without a store
// (some handler tests) has none.
func (a *apiHandlers) menuOverrides() (menu.Overrides, error) {
	if a.d.Store == nil {
		return menu.Overrides{}, nil
	}
	return a.d.Store.MenuOverrides()
}

// viewerMenu is the side menu of the viewer with role: a primary-key read of
// the revision, then the cached menu for (revision, role, feature access).
func (a *apiHandlers) viewerMenu(role string) (dto.ConsoleMenu, error) {
	var revision int64
	if a.d.Store != nil {
		rev, err := a.d.Store.MenuRevision()
		if err != nil {
			return dto.ConsoleMenu{}, err
		}
		revision = rev
	}
	m, err := a.menuCache().Menu(revision, menu.RoleOf(role), a.menuAccess, a.menuOverrides)
	if err != nil {
		return dto.ConsoleMenu{}, err
	}
	return consoleMenuDTO(revision, m), nil
}

// getConsoleMenu answers GET /console/menu: the editable model.
func (a *apiHandlers) getConsoleMenu(w http.ResponseWriter, r *http.Request) {
	o, err := a.menuOverrides()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, menuEditorDTO(a.menuCache().Catalog(), o))
}

// putConsoleMenu answers PUT /console/menu: validate, then replace the
// customization in one transaction if nobody saved since the revision the
// editor read.
func (a *apiHandlers) putConsoleMenu(w http.ResponseWriter, r *http.Request) {
	var req dto.MenuSave
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: menuBodyLimit}) {
		return
	}
	catalog := a.menuCache().Catalog()
	proposed := overridesFromSave(catalog, req)
	if perr := menu.Validate(catalog, proposed); perr != nil {
		writeErr(w, http.StatusBadRequest, perr)
		return
	}
	stored, err := a.menuOverrides()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	by := a.menuActor(r)
	rev, err := a.d.Store.SaveMenu(r.Context(), req.Revision, proposed, stored.Dormant(catalog), by)
	if a.menuWriteFailed(w, err) {
		return
	}
	a.logMenuChange(r, "console_menu.save", by, rev)
	a.getConsoleMenu(w, r)
}

// resetConsoleMenu answers POST /console/menu/reset: drop every override.
func (a *apiHandlers) resetConsoleMenu(w http.ResponseWriter, r *http.Request) {
	var req dto.MenuRevision
	if !decodeJSONBodyAs(w, r, &req, jsonBody{}) {
		return
	}
	by := a.menuActor(r)
	rev, err := a.d.Store.ResetMenu(r.Context(), req.Revision, by)
	if a.menuWriteFailed(w, err) {
		return
	}
	a.logMenuChange(r, "console_menu.reset", by, rev)
	a.getConsoleMenu(w, r)
}

// previewConsoleMenu answers POST /console/menu/preview: each role's menu
// under a proposed customization, validated and resolved like a save, with
// nothing stored.
func (a *apiHandlers) previewConsoleMenu(w http.ResponseWriter, r *http.Request) {
	var req dto.MenuSave
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: menuBodyLimit}) {
		return
	}
	catalog := a.menuCache().Catalog()
	proposed := overridesFromSave(catalog, req)
	if perr := menu.Validate(catalog, proposed); perr != nil {
		writeErr(w, http.StatusBadRequest, perr)
		return
	}
	layout := menu.Layout(catalog, proposed)
	out := dto.MenuPreview{Roles: []dto.MenuRolePreview{}}
	for _, role := range menu.Roles {
		m := menu.Resolve(layout, proposed.Landing, role, a.menuAccess)
		out.Roles = append(out.Roles, dto.MenuRolePreview{Role: string(role), Menu: consoleMenuDTO(req.Revision, m)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *apiHandlers) menuWriteFailed(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, store.ErrMenuRevisionConflict) {
		current, _ := a.d.Store.MenuRevision()
		writeProductError(w, http.StatusConflict, messages.ErrorMenuRevisionConflict,
			"the menu was saved by someone else; reload it and apply the changes again", map[string]any{"revision": current})
		return true
	}
	writeErr(w, http.StatusInternalServerError, err)
	return true
}

func (a *apiHandlers) menuActor(r *http.Request) string {
	claims, _ := a.claimsFromRequest(r)
	return claims.Username
}

// logMenuChange records who changed the menu: the menu's header row keeps the
// last saver and time, and this audit line keeps every change.
func (a *apiHandlers) logMenuChange(r *http.Request, action, by string, revision int64) {
	if a.d.Log == nil {
		return
	}
	claims, _ := a.claimsFromRequest(r)
	a.d.Log.Info("console menu changed", "audit", true, "action", action, "actor_user_id", claims.UserID, "actor", by, "revision", revision)
}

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
