package dto

import "time"

// ConsoleMenu is the side menu one viewer sees, resolved by the server
// (internal/server/menu): the built-in entries, the installed extensions'
// entries and the administrator's customization, after roles and feature
// access. The console renders it in order and decides nothing.
type ConsoleMenu struct {
	// Revision is the customization's revision the menu was resolved at.
	Revision int64 `json:"revision"`
	// Landing is the console path "/" opens.
	Landing string             `json:"landing"`
	Groups  []ConsoleMenuGroup `json:"groups"`
}

// MenuText is a name in the console's languages; an empty language falls
// back to the entry's default name (label_key) in that language, or, for a
// custom entry, to the other language.
type MenuText struct {
	EN string `json:"en"`
	ZH string `json:"zh"`
}

// MenuTarget is where an item leads. kind is internal (path, a console page,
// opened in the console) or external (url, opened in a new browser tab);
// only the kind's own field is present.
type MenuTarget struct {
	Kind string `json:"kind"`
	Path string `json:"path,omitempty"`
	URL  string `json:"url,omitempty"`
}

// ConsoleMenuGroup is a group of the effective menu.
type ConsoleMenuGroup struct {
	ID string `json:"id"`
	// LabelKey is the console's i18n key of the default name; absent for a
	// custom group and for the unnamed group above the first heading.
	LabelKey string `json:"label_key,omitempty"`
	// Label is the administrator's name; absent when none was given.
	Label *MenuText         `json:"label,omitempty"`
	Items []ConsoleMenuItem `json:"items"`
}

// ConsoleMenuItem is an entry of the effective menu.
type ConsoleMenuItem struct {
	ID string `json:"id"`
	// Source is builtin, contributed (an extension's) or custom.
	Source   string    `json:"source"`
	LabelKey string    `json:"label_key,omitempty"`
	Label    *MenuText `json:"label,omitempty"`
	// Icon names an icon of the menu's icon set.
	Icon   string     `json:"icon"`
	Target MenuTarget `json:"target"`
	// Also are other first path segments whose pages highlight this entry.
	Also []string `json:"also,omitempty"`
	// Locked marks an entry whose feature is locked: it opens a page that
	// says why.
	Locked bool `json:"locked,omitempty"`
}

// MenuEditor is GET /api/v1/console/menu: the editable model of the menu,
// for administrators. Groups is the current layout (every group and item,
// hidden ones included, in menu order); Defaults is the layout without any
// customization, what "reset" returns to.
type MenuEditor struct {
	Revision int64 `json:"revision"`
	// UpdatedBy and UpdatedAt say who saved last and when; absent before
	// the first save.
	UpdatedBy string     `json:"updated_by,omitempty"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	// Landing is the chosen landing item's id; empty is the default,
	// DefaultLanding.
	Landing        string `json:"landing"`
	DefaultLanding string `json:"default_landing"`
	// Roles are the roles visibility can be set for; Icons the icon set a
	// custom item picks from, in picker order.
	Roles    []string           `json:"roles"`
	Icons    []string           `json:"icons"`
	Groups   []MenuEditorGroup  `json:"groups"`
	Defaults []MenuDefaultGroup `json:"defaults"`
	Limits   MenuEditorLimits   `json:"limits"`
}

// MenuEditorLimits are the bounds a save is checked against.
type MenuEditorLimits struct {
	Label        int `json:"label"`
	URL          int `json:"url"`
	CustomGroups int `json:"custom_groups"`
	CustomItems  int `json:"custom_items"`
}

// MenuDefaultGroup is a group of the default layout and its items' ids, in
// order.
type MenuDefaultGroup struct {
	ID    string   `json:"id"`
	Items []string `json:"items"`
}

// MenuEditorGroup is a group of the editable model.
type MenuEditorGroup struct {
	ID string `json:"id"`
	// Source is builtin or custom. A built-in group can be hidden, never
	// deleted.
	Source   string           `json:"source"`
	LabelKey string           `json:"label_key,omitempty"`
	Label    MenuText         `json:"label"`
	Hidden   bool             `json:"hidden"`
	Items    []MenuEditorItem `json:"items"`
}

// MenuEditorItem is an item of the editable model.
type MenuEditorItem struct {
	ID       string     `json:"id"`
	Source   string     `json:"source"`
	LabelKey string     `json:"label_key,omitempty"`
	Label    MenuText   `json:"label"`
	Icon     string     `json:"icon"`
	Target   MenuTarget `json:"target"`
	Hidden   bool       `json:"hidden"`
	// Roles are who sees the item now; RolesSet says they were chosen
	// rather than the default (every allowed role). AllowedRoles are the
	// roles the item's own rule allows: the most a choice can show it to.
	Roles        []string `json:"roles"`
	RolesSet     bool     `json:"roles_set"`
	AllowedRoles []string `json:"allowed_roles"`
	// DefaultGroup is where the item is filed by default; absent for a
	// custom item.
	DefaultGroup string `json:"default_group,omitempty"`
	// Required marks the entry administrators always keep (Settings): it
	// cannot be hidden from them, nor its group hidden.
	Required bool `json:"required,omitempty"`
}

// MenuSave is PUT /api/v1/console/menu: the whole customization, replacing
// the stored one. It lists only what differs from the default. Revision is
// the revision the editor read; another save since is refused with 409
// MENU_REVISION_CONFLICT.
type MenuSave struct {
	Revision int64             `json:"revision"`
	Landing  string            `json:"landing"`
	Groups   []MenuGroupChange `json:"groups"`
	Items    []MenuItemChange  `json:"items"`
}

// MenuGroupChange is one group's change, or a custom group.
type MenuGroupChange struct {
	ID     string `json:"id"`
	Custom bool   `json:"custom,omitempty"`
	// Position places the group among the groups; absent keeps its default
	// place.
	Position *int     `json:"position,omitempty"`
	Hidden   bool     `json:"hidden,omitempty"`
	Label    MenuText `json:"label"`
}

// MenuItemChange is one item's change, or a custom item.
type MenuItemChange struct {
	ID     string `json:"id"`
	Custom bool   `json:"custom,omitempty"`
	// Group moves the item; absent keeps its default group.
	Group    string   `json:"group,omitempty"`
	Position *int     `json:"position,omitempty"`
	Hidden   bool     `json:"hidden,omitempty"`
	Label    MenuText `json:"label"`
	// Roles, when present, are who sees the item; absent keeps the default.
	Roles *[]string `json:"roles,omitempty"`
	// Icon and Target are a custom item's own.
	Icon   string      `json:"icon,omitempty"`
	Target *MenuTarget `json:"target,omitempty"`
}

// MenuRevision is the body of POST /api/v1/console/menu/reset.
type MenuRevision struct {
	Revision int64 `json:"revision"`
}

// MenuPreview is POST /api/v1/console/menu/preview: the menu each role would
// see with a proposed customization, resolved exactly like the saved one.
type MenuPreview struct {
	Roles []MenuRolePreview `json:"roles"`
}

// MenuRolePreview is one role's menu in a preview.
type MenuRolePreview struct {
	Role string      `json:"role"`
	Menu ConsoleMenu `json:"menu"`
}
