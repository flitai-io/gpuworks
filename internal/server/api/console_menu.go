package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Console menu management (ADR 0111). The effective menu travels in the
// console manifest; administrators read the editable model, preview, save
// and reset it here. The rules and their state are the service's
// (internal/server/consolemenu); this file decodes, calls and maps.

// ConsoleMenus is menu management as the API calls it. An invalid save or
// preview is a *messages.ProductError (400); a save over a revision someone
// else saved since is one with code MENU_REVISION_CONFLICT (409).
type ConsoleMenus interface {
	// Contribute records an extension's menu entries, once checked.
	Contribute(extension string, nav []dto.NavContribution)
	// Effective is the side menu of a viewer with the account role, narrowed
	// to the pages the viewer may use: an entry needs a core action may
	// grants and the offer offered grants (the tenants page,
	// tenantsOffer), and extensions' entries need extensions.
	Effective(role string, may func(action string) bool, offered func(offer string) bool, extensions bool, access func(feature string) featuregate.Access) (dto.ConsoleMenu, error)
	Editor() (dto.MenuEditor, error)
	Preview(req dto.MenuSave, access func(feature string) featuregate.Access) (dto.MenuPreview, error)
	// Save and Reset return the new editable model and revision.
	Save(ctx context.Context, req dto.MenuSave, by string) (dto.MenuEditor, int64, error)
	Reset(ctx context.Context, revision int64, by string) (dto.MenuEditor, int64, error)
}

// tenantsOffer is the menu's name of the tenants page's offer
// (menu.OfferTenants, held equal by TestTenantsOfferIsTheMenus): the
// manifest's tenants_available.
const tenantsOffer = "tenants"

// menuBodyLimit bounds a save: 160 entries of a few hundred bytes each.
const menuBodyLimit = 256 << 10

// featureAccess answers a feature key from the server's feature gate.
func (a *apiHandlers) featureAccess(feature string) featuregate.Access {
	return a.d.Extensions.Features.Access(featuregate.Key(feature))
}

// viewerMenu is the side menu of the viewer the claims name; nil without
// menu management (a router built without it). The menu holds only the
// pages the viewer may use: an entry whose page reads with none of the
// viewer's actions (the manifest's actions) is left out, and so are the
// extensions' entries for a viewer outside the default tenant, as the
// manifest's nav is, and the tenants page unless the manifest offers it
// (tenantsAvailable).
func (a *apiHandlers) viewerMenu(claims auth.Claims, signedIn bool, actions []string, tenantsAvailable bool) (*dto.ConsoleMenu, error) {
	if a.d.Menus == nil {
		return nil, nil
	}
	offered := make(map[string]struct{}, len(actions))
	for _, name := range actions {
		offered[name] = struct{}{}
	}
	may := func(action string) bool { _, ok := offered[action]; return ok }
	offers := func(offer string) bool { return offer == tenantsOffer && tenantsAvailable }
	m, err := a.d.Menus.Effective(claims.Role, may, offers, signedIn && claims.InDefaultTenant(), a.featureAccess)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// menusOrMissing answers 404 when the router has no menu management.
func (a *apiHandlers) menusOrMissing(w http.ResponseWriter) bool {
	if a.d.Menus == nil {
		writeProductError(w, http.StatusNotFound, messages.ErrorNotFound, "menu management is not available", nil)
		return false
	}
	return true
}

// mountConsoleMenu mounts the editor's routes. Their action is
// settings.manage (route_actions_table.go); the effective menu is in the
// console manifest.
func (a *apiHandlers) mountConsoleMenu(r chi.Router) {
	r.Get("/console/menu", a.getConsoleMenu)
	r.Put("/console/menu", a.putConsoleMenu)
	r.Post("/console/menu/preview", a.previewConsoleMenu)
	r.Post("/console/menu/reset", a.resetConsoleMenu)
}

// getConsoleMenu answers GET /console/menu: the editable model.
func (a *apiHandlers) getConsoleMenu(w http.ResponseWriter, r *http.Request) {
	if !a.menusOrMissing(w) {
		return
	}
	ed, err := a.d.Menus.Editor()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, ed)
}

// putConsoleMenu answers PUT /console/menu: replace the customization in one
// transaction if nobody saved since the revision the editor read.
func (a *apiHandlers) putConsoleMenu(w http.ResponseWriter, r *http.Request) {
	var req dto.MenuSave
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: menuBodyLimit}) {
		return
	}
	if !a.menusOrMissing(w) {
		return
	}
	by := a.menuActor(r)
	ed, rev, err := a.d.Menus.Save(r.Context(), req, by)
	if menuFailed(w, err) {
		return
	}
	a.logMenuChange(r, "console_menu.save", by, rev)
	writeJSON(w, http.StatusOK, ed)
}

// resetConsoleMenu answers POST /console/menu/reset: drop every override.
func (a *apiHandlers) resetConsoleMenu(w http.ResponseWriter, r *http.Request) {
	var req dto.MenuRevision
	if !decodeJSONBodyAs(w, r, &req, jsonBody{}) {
		return
	}
	if !a.menusOrMissing(w) {
		return
	}
	by := a.menuActor(r)
	ed, rev, err := a.d.Menus.Reset(r.Context(), req.Revision, by)
	if menuFailed(w, err) {
		return
	}
	a.logMenuChange(r, "console_menu.reset", by, rev)
	writeJSON(w, http.StatusOK, ed)
}

// previewConsoleMenu answers POST /console/menu/preview: each role's menu
// under a proposed customization, validated like a save, with nothing stored.
func (a *apiHandlers) previewConsoleMenu(w http.ResponseWriter, r *http.Request) {
	var req dto.MenuSave
	if !decodeJSONBodyAs(w, r, &req, jsonBody{Limit: menuBodyLimit}) {
		return
	}
	if !a.menusOrMissing(w) {
		return
	}
	out, err := a.d.Menus.Preview(req, a.featureAccess)
	if menuFailed(w, err) {
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// menuFailed writes a refusal by its kind: a stale revision 409, any other
// product error 400, anything else 500.
func menuFailed(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	var perr *messages.ProductError
	switch {
	case errors.As(err, &perr) && perr.Code() == messages.ErrorMenuRevisionConflict:
		writeErr(w, http.StatusConflict, perr)
	case errors.As(err, &perr):
		writeErr(w, http.StatusBadRequest, perr)
	default:
		writeErr(w, http.StatusInternalServerError, err)
	}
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
