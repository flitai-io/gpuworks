// Package consolemenu is menu management's service: it resolves the console
// menu each viewer sees and serves the administrators' editor (read, preview,
// save, reset) in the API's wire types, over the rules of internal/server/menu
// and the overrides the store keeps. The api only decodes, calls and maps
// status codes (ADR 0111).
package consolemenu

import (
	"context"
	"errors"
	"sync"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/menu"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Store is what the service reads and writes: *store.Store as is.
type Store interface {
	MenuRevision() (int64, error)
	MenuOverrides() (menu.Overrides, error)
	SaveMenu(ctx context.Context, base int64, o menu.Overrides, keep []string, by string) (int64, error)
	ResetMenu(ctx context.Context, base int64, by string) (int64, error)
}

// Access answers a feature key's availability.
type Access = func(feature string) featuregate.Access

// Service is menu management for one server.
type Service struct {
	st Store

	mu            sync.Mutex
	contributions map[string][]menu.Contribution
	order         []string
	cache         *menu.Cache
}

// New returns the service over st.
func New(st Store) *Service {
	return &Service{st: st, contributions: map[string][]menu.Contribution{}}
}

// Contribute records the menu entries an extension adds (checked by the api
// when it mounts the extension). Calling it again for the same extension
// replaces its entries, so a router built twice adds nothing twice.
func (s *Service) Contribute(extension string, nav []dto.NavContribution) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.contributions[extension]; !ok {
		s.order = append(s.order, extension)
	}
	entries := make([]menu.Contribution, 0, len(nav))
	for _, n := range nav {
		entries = append(entries, menu.Contribution{
			Contributor: extension, ID: n.ID, Group: n.Group, LabelKey: n.LabelKey, Icon: n.Icon, Path: n.Route, Feature: n.Feature,
		})
	}
	s.contributions[extension] = entries
	s.cache = nil
}

// resolver is the cache over the current catalog, made on first use after
// the extensions contributed.
func (s *Service) resolver() *menu.Cache {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache == nil {
		var all []menu.Contribution
		for _, name := range s.order {
			all = append(all, s.contributions[name]...)
		}
		s.cache = menu.NewCache(menu.Builtin().WithContributions(all))
	}
	return s.cache
}

func menuAccess(access Access) menu.AccessFunc {
	return func(feature string) menu.Access {
		if access == nil {
			return menu.AccessShown
		}
		switch access(feature) {
		case featuregate.Hidden:
			return menu.AccessHidden
		case featuregate.Locked:
			return menu.AccessLocked
		default:
			return menu.AccessShown
		}
	}
}

// Effective is the side menu of a viewer whose account role is role: one
// primary-key read of the revision, then the menu cached for (revision,
// role, feature access), narrowed to what the viewer may use (menu.ForViewer:
// no store read, no resolving): may answers the core actions the viewer may
// take, and extensions is whether extension pages reach the viewer.
func (s *Service) Effective(role string, may func(action string) bool, offered func(offer string) bool, extensions bool, access Access) (dto.ConsoleMenu, error) {
	revision, err := s.st.MenuRevision()
	if err != nil {
		return dto.ConsoleMenu{}, err
	}
	m, err := s.resolver().Menu(revision, menu.RoleOf(role), menuAccess(access), s.st.MenuOverrides)
	if err != nil {
		return dto.ConsoleMenu{}, err
	}
	return consoleMenuDTO(revision, m.ForViewer(menu.Viewer{May: may, Offered: offered, Extensions: extensions})), nil
}

// defaultTenantViewer is an account of the default tenant with role: the
// actions its role ceiling offers (no restrictions), every page the server
// offers by a judgment of its own (the preview shows what the role may come
// to see, the tenants page included), and the extensions' entries.
func defaultTenantViewer(role menu.Role) menu.Viewer {
	claims := auth.Claims{Role: string(role), TenantID: auth.DefaultTenantID}
	offered := map[string]bool{}
	for _, name := range claims.Actions() {
		offered[name] = true
	}
	return menu.Viewer{May: func(action string) bool { return offered[action] }, Offered: func(string) bool { return true }, Extensions: true}
}

// Editor is the editable model.
func (s *Service) Editor() (dto.MenuEditor, error) {
	o, err := s.st.MenuOverrides()
	if err != nil {
		return dto.MenuEditor{}, err
	}
	return menuEditorDTO(s.resolver().Catalog(), o), nil
}

// Preview is each role's menu under the proposed customization, as an account
// of the default tenant with that role and no action restrictions sees it;
// an invalid one is a *messages.ProductError.
func (s *Service) Preview(req dto.MenuSave, access Access) (dto.MenuPreview, error) {
	catalog := s.resolver().Catalog()
	proposed := overridesFromSave(catalog, req)
	if perr := menu.Validate(catalog, proposed); perr != nil {
		return dto.MenuPreview{}, perr
	}
	layout := menu.Layout(catalog, proposed)
	out := dto.MenuPreview{Roles: []dto.MenuRolePreview{}}
	for _, role := range menu.Roles {
		m := menu.Resolve(layout, proposed.Landing, role, menuAccess(access)).ForViewer(defaultTenantViewer(role))
		out.Roles = append(out.Roles, dto.MenuRolePreview{Role: string(role), Menu: consoleMenuDTO(req.Revision, m)})
	}
	return out, nil
}

// Save replaces the customization and returns the new editable model. An
// invalid save, or one based on a revision someone else saved over
// (MENU_REVISION_CONFLICT), is a *messages.ProductError. The overrides of
// extensions that are not installed now are kept.
func (s *Service) Save(ctx context.Context, req dto.MenuSave, by string) (dto.MenuEditor, int64, error) {
	catalog := s.resolver().Catalog()
	proposed := overridesFromSave(catalog, req)
	if perr := menu.Validate(catalog, proposed); perr != nil {
		return dto.MenuEditor{}, 0, perr
	}
	stored, err := s.st.MenuOverrides()
	if err != nil {
		return dto.MenuEditor{}, 0, err
	}
	rev, err := s.st.SaveMenu(ctx, req.Revision, proposed, stored.Dormant(catalog), by)
	if err != nil {
		return dto.MenuEditor{}, 0, s.conflict(err)
	}
	ed, err := s.Editor()
	return ed, rev, err
}

// Reset drops every override, the dormant ones included.
func (s *Service) Reset(ctx context.Context, revision int64, by string) (dto.MenuEditor, int64, error) {
	rev, err := s.st.ResetMenu(ctx, revision, by)
	if err != nil {
		return dto.MenuEditor{}, 0, s.conflict(err)
	}
	ed, err := s.Editor()
	return ed, rev, err
}

// conflict turns a stale revision into its product error, naming the current
// revision.
func (s *Service) conflict(err error) error {
	if !errors.Is(err, menu.ErrRevisionConflict) {
		return err
	}
	current, _ := s.st.MenuRevision()
	return messages.WrapProductError(messages.ErrorMenuRevisionConflict,
		"the menu was saved by someone else; reload it and apply the changes again", map[string]any{"revision": current}, err)
}
