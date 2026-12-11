package menu

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Limits of a saved menu.
const (
	// MaxLabel is the longest name, in characters, per language.
	MaxLabel = 64
	// MaxURL is the longest external address.
	MaxURL = 2048
	// MaxPosition bounds a position; a menu never holds this many entries.
	MaxPosition = 999
	// MaxCustomGroups and MaxCustomItems bound what an administrator adds.
	MaxCustomGroups = 32
	MaxCustomItems  = 128
)

// customIDPattern is the grammar of a custom entry's id: "custom." and 4 to
// 32 lowercase letters and digits.
var customIDPattern = regexp.MustCompile(`^custom\.[a-z0-9]{4,32}$`)

// Validate checks a proposed customization against the catalog: every id is
// known (built-in, an installed contribution) or a well-formed custom id,
// given once; custom entries are complete; no item is shown to a role its
// rule forbids; administrators keep the settings entry; the landing item is
// a console page of the menu. The first problem is returned.
func Validate(c Catalog, o Overrides) *messages.ProductError {
	groups := map[string]bool{}
	customGroups, customItems := 0, 0
	hiddenGroups := map[string]bool{}
	for _, g := range o.Groups {
		if groups[g.ID] {
			return entryInvalid(g.ID, "id", "the group is given twice")
		}
		groups[g.ID] = true
		if g.Custom {
			customGroups++
			if !customIDPattern.MatchString(g.ID) {
				return entryInvalid(g.ID, "id", "a custom group's id is custom. and 4 to 32 lowercase letters or digits")
			}
			if g.Label.Empty() {
				return entryInvalid(g.ID, "label", "a custom group needs a name")
			}
		} else if _, ok := c.group(g.ID); !ok {
			return messages.NewProductError(messages.ErrorMenuEntryUnknown, "the menu has no group "+g.ID, map[string]any{"id": g.ID})
		}
		if err := validPosition(g.ID, g.Position); err != nil {
			return err
		}
		if err := validLabel(g.ID, g.Label); err != nil {
			return err
		}
		if g.Hidden {
			hiddenGroups[g.ID] = true
		}
	}
	if customGroups > MaxCustomGroups {
		return messages.NewProductError(messages.ErrorMenuTooManyEntries, "too many custom groups", map[string]any{"max": MaxCustomGroups})
	}
	groupExists := func(id string) bool {
		if _, ok := c.group(id); ok {
			return true
		}
		g, ok := o.groupOverride(id)
		return ok && g.Custom
	}

	items := map[string]ItemOverride{}
	for _, it := range o.Items {
		if _, dup := items[it.ID]; dup {
			return entryInvalid(it.ID, "id", "the item is given twice")
		}
		items[it.ID] = it
		allowed := Roles
		if it.Custom {
			customItems++
			if err := validCustomItem(c, it); err != nil {
				return err
			}
		} else {
			ci, ok := c.Item(it.ID)
			if !ok {
				return messages.NewProductError(messages.ErrorMenuEntryUnknown, "the menu has no item "+it.ID, map[string]any{"id": it.ID})
			}
			if it.Icon != "" || it.Target != (Target{}) {
				return entryInvalid(it.ID, "target", "only a custom item has its own icon and target")
			}
			allowed = ci.AllowedRoles()
		}
		if it.Group != "" && !groupExists(it.Group) {
			return messages.NewProductError(messages.ErrorMenuGroupUnknown, "the menu has no group "+it.Group,
				map[string]any{"id": it.ID, "group": it.Group, "field": "group"})
		}
		if err := validPosition(it.ID, it.Position); err != nil {
			return err
		}
		if err := validLabel(it.ID, it.Label); err != nil {
			return err
		}
		if it.RolesSet {
			seen := map[Role]bool{}
			for _, r := range it.Roles {
				if seen[r] || !contains(allowed, r) {
					return messages.NewProductError(messages.ErrorMenuRoleNotAllowed, "the item cannot be shown to role "+string(r),
						map[string]any{"id": it.ID, "role": string(r), "field": "roles"})
				}
				seen[r] = true
			}
		}
	}
	if customItems > MaxCustomItems {
		return messages.NewProductError(messages.ErrorMenuTooManyEntries, "too many custom items", map[string]any{"max": MaxCustomItems})
	}

	settings := items[SettingsItem]
	settingsGroup := GroupAdmin
	if settings.Group != "" {
		settingsGroup = settings.Group
	}
	if settings.Hidden || (settings.RolesSet && !contains(settings.Roles, RoleAdmin)) || hiddenGroups[settingsGroup] {
		return messages.NewProductError(messages.ErrorMenuSettingsRequired,
			"administrators keep the settings entry: menu management is on the settings page", map[string]any{"id": SettingsItem})
	}

	if o.Landing != "" && !landingTarget(c, items, o.Landing) {
		return messages.NewProductError(messages.ErrorMenuLandingInvalid, "the landing page is no console page of the menu",
			map[string]any{"id": o.Landing, "field": "landing"})
	}
	return nil
}

func landingTarget(c Catalog, items map[string]ItemOverride, id string) bool {
	if ci, ok := c.Item(id); ok {
		return ci.Target.Kind == TargetInternal
	}
	it, ok := items[id]
	return ok && it.Custom && it.Target.Kind == TargetInternal
}

func validCustomItem(c Catalog, it ItemOverride) *messages.ProductError {
	if !customIDPattern.MatchString(it.ID) {
		return entryInvalid(it.ID, "id", "a custom item's id is custom. and 4 to 32 lowercase letters or digits")
	}
	if it.Group == "" {
		return entryInvalid(it.ID, "group", "a custom item needs a group")
	}
	if it.Label.Empty() {
		return entryInvalid(it.ID, "label", "a custom item needs a name")
	}
	if !KnownIcon(it.Icon) {
		return messages.NewProductError(messages.ErrorMenuIconUnknown, "the menu has no icon "+it.Icon,
			map[string]any{"id": it.ID, "icon": it.Icon, "field": "icon"})
	}
	return validTarget(c, it.ID, it.Target)
}

// validTarget checks a custom item's target for its kind. A new target kind
// adds its case here.
func validTarget(c Catalog, id string, t Target) *messages.ProductError {
	switch t.Kind {
	case TargetExternal:
		if t.Path != "" {
			return entryInvalid(id, "target.path", "an external target has an address, not a path")
		}
		if !externalURL(t.URL) {
			return messages.NewProductError(messages.ErrorMenuTargetURLInvalid, "an external target is an absolute http or https address",
				map[string]any{"id": id, "field": "target.url"})
		}
	case TargetInternal:
		if t.URL != "" {
			return entryInvalid(id, "target.url", "an internal target has a path, not an address")
		}
		if !KnownPath(t.Path, c.Paths()) {
			return messages.NewProductError(messages.ErrorMenuTargetPathUnknown, "no console page has the path "+t.Path,
				map[string]any{"id": id, "path": t.Path, "field": "target.path"})
		}
	default:
		return messages.NewProductError(messages.ErrorMenuTargetKindUnknown, "unknown target kind "+string(t.Kind),
			map[string]any{"id": id, "kind": string(t.Kind), "field": "target.kind"})
	}
	return nil
}

func externalURL(raw string) bool {
	if raw == "" || len(raw) > MaxURL || strings.TrimSpace(raw) != raw {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

func validPosition(id string, p *int) *messages.ProductError {
	if p != nil && (*p < 0 || *p > MaxPosition) {
		return entryInvalid(id, "position", "a position is between 0 and 999")
	}
	return nil
}

func validLabel(id string, t Text) *messages.ProductError {
	for _, l := range []struct{ field, text string }{{"label.en", t.EN}, {"label.zh", t.ZH}} {
		if strings.TrimSpace(l.text) != l.text {
			return entryInvalid(id, l.field, "a name has no leading or trailing spaces")
		}
		if utf8.RuneCountInString(l.text) > MaxLabel {
			return entryInvalid(id, l.field, "a name is at most 64 characters")
		}
		for _, r := range l.text {
			if unicode.IsControl(r) {
				return entryInvalid(id, l.field, "a name is one line of text")
			}
		}
	}
	return nil
}

func entryInvalid(id, field, why string) *messages.ProductError {
	return messages.NewProductError(messages.ErrorMenuEntryInvalid, why, map[string]any{"id": id, "field": field})
}
