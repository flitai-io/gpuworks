// Package menu is the console's side menu: what each entry is (the catalog of
// built-in entries and the entries extensions contribute), the
// administrator's customization of it (Overrides), and the effective menu a
// viewer sees (Resolve). It is a leaf: no store, no HTTP. The store keeps the
// overrides in typed tables; internal/server/consolemenu serves the menu to
// the console manifest and the editor. See docs/adr/0111-console-menu-management.md.
package menu

import "strings"

// Role is a viewer's role as the menu knows it: the account roles of the
// platform (store.User.Role).
type Role string

const (
	RoleAdmin Role = "admin"
	RoleUser  Role = "user"
)

// Roles are every role, in the order the editor lists them.
var Roles = []Role{RoleAdmin, RoleUser}

// RoleOf maps an account's role to the menu's: anything but "admin" sees the
// menu as a user does, so an unknown role never sees more.
func RoleOf(accountRole string) Role {
	if accountRole == string(RoleAdmin) {
		return RoleAdmin
	}
	return RoleUser
}

// Source says where an entry comes from.
type Source string

const (
	// SourceBuiltin entries ship with the server (builtin.go).
	SourceBuiltin Source = "builtin"
	// SourceContributed entries come from an extension, while it is
	// installed.
	SourceContributed Source = "contributed"
	// SourceCustom entries were created by an administrator.
	SourceCustom Source = "custom"
)

// TargetKind is what an item opens. Each kind has its own typed fields on
// Target and its own columns in the store; a new kind (an installed
// application, say) adds a constant, its fields, its validation in
// validTarget and its columns, and changes nothing else.
type TargetKind string

const (
	// TargetInternal opens a console page (Target.Path) in the console.
	TargetInternal TargetKind = "internal"
	// TargetExternal opens an http or https address (Target.URL) in a new
	// browser tab.
	TargetExternal TargetKind = "external"
)

// Target is where an item leads. Only the field of its Kind is set.
type Target struct {
	Kind TargetKind
	// Path is a console path, with an optional query or fragment
	// ("/settings#branding"), for TargetInternal.
	Path string
	// URL is an absolute http or https address, for TargetExternal.
	URL string
}

// CatalogGroup is a group as the server defines it.
type CatalogGroup struct {
	// ID is stable across releases: overrides are keyed by it.
	ID string
	// LabelKey is the console's i18n key of the default name; empty for the
	// unnamed group above the first heading (the overview).
	LabelKey string
}

// CatalogItem is an entry as the server defines it: built in, or
// contributed by an extension.
type CatalogItem struct {
	// ID is stable across releases: overrides are keyed by it.
	ID string
	// Group is the id of the group the entry is filed under by default.
	Group    string
	LabelKey string
	// Icon names an icon of the menu's icon set (icons.go).
	Icon   string
	Target Target
	// Also are other first path segments filed under this entry, so their
	// pages highlight it (the deploy page under the deployments list).
	Also []string
	// Roles are the roles the entry may be shown to; customization can
	// narrow this, never widen it. Nil means every role.
	Roles []Role
	// Feature is the optional feature whose access the entry follows: a
	// hidden feature hides it, a locked one marks it locked.
	Feature string
	// Reads are the core actions (auth.Action names) the entry's page reads
	// with, any one of which serves it; Action is the one core action the
	// page exists for. A viewer whose actions list none of Reads, or not
	// Action, does not see the entry (Menu.ForViewer). Both empty: the
	// viewer's actions do not decide.
	Reads  []string
	Action string
	// Offer names a page the server offers the viewer by a judgment of its
	// own besides the viewer's actions (OfferTenants); a viewer it is not
	// offered to does not see the entry. Empty: no offer decides.
	Offer       string
	Source      Source
	Contributor string
}

// allows reports whether the entry's own rule lets role see it.
func (c CatalogItem) allows(role Role) bool {
	if c.Roles == nil {
		return true
	}
	for _, r := range c.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// AllowedRoles are the roles the entry may be shown to, in Roles order.
func (c CatalogItem) AllowedRoles() []Role {
	out := make([]Role, 0, len(Roles))
	for _, r := range Roles {
		if c.allows(r) {
			out = append(out, r)
		}
	}
	return out
}

// Catalog is every group and item the server defines right now, each list in
// default order.
type Catalog struct {
	Groups []CatalogGroup
	Items  []CatalogItem
}

func (c Catalog) group(id string) (CatalogGroup, bool) {
	for _, g := range c.Groups {
		if g.ID == id {
			return g, true
		}
	}
	return CatalogGroup{}, false
}

// HasGroup reports whether the catalog defines the group id.
func (c Catalog) HasGroup(id string) bool {
	_, ok := c.group(id)
	return ok
}

// Item returns the catalog entry with id.
func (c Catalog) Item(id string) (CatalogItem, bool) {
	for _, it := range c.Items {
		if it.ID == id {
			return it, true
		}
	}
	return CatalogItem{}, false
}

// Contribution is a menu entry an extension adds: a compiled server module
// today (api.NavContributor), an installable package's console bundle later.
type Contribution struct {
	// Contributor is the extension's name; ID the entry's id within it.
	Contributor string
	ID          string
	// Group names the group the entry joins by default. A group the menu
	// does not have files it under administration.
	Group    string
	LabelKey string
	Icon     string
	// Path is the console path the entry opens.
	Path    string
	Feature string
	// AdminOnly shows the entry to administrators only.
	AdminOnly bool
}

// ContributedID is the stable id of a contributed entry:
// "ext:<contributor>:<entry id>". The prefix keeps it apart from built-in
// ids (lower_snake) and custom ids ("custom.").
func ContributedID(contributor, id string) string {
	return contributedPrefix + contributor + ":" + id
}

const contributedPrefix = "ext:"

// IsContributedID reports whether id has the contributed form, whether or not
// its contributor is installed now.
func IsContributedID(id string) bool { return strings.HasPrefix(id, contributedPrefix) }

// WithContributions returns the catalog with the extensions' entries added at
// the end of their groups, in the order given.
func (c Catalog) WithContributions(contributions []Contribution) Catalog {
	if len(contributions) == 0 {
		return c
	}
	out := Catalog{Groups: c.Groups, Items: append([]CatalogItem(nil), c.Items...)}
	for _, n := range contributions {
		group := n.Group
		if _, ok := c.group(group); !ok {
			group = GroupAdmin
		}
		icon := n.Icon
		if !KnownIcon(icon) {
			icon = DefaultContributedIcon
		}
		item := CatalogItem{
			ID: ContributedID(n.Contributor, n.ID), Group: group, LabelKey: n.LabelKey, Icon: icon,
			Target: Target{Kind: TargetInternal, Path: n.Path}, Feature: n.Feature,
			Source: SourceContributed, Contributor: n.Contributor,
		}
		if n.AdminOnly {
			item.Roles = []Role{RoleAdmin}
		}
		out.Items = append(out.Items, item)
	}
	return out
}

// Paths are the console paths of the catalog's internal entries, for
// validating an internal target against what is installed now.
func (c Catalog) Paths() []string {
	out := make([]string, 0, len(c.Items))
	for _, it := range c.Items {
		if it.Target.Kind == TargetInternal {
			out = append(out, it.Target.Path)
		}
	}
	return out
}
