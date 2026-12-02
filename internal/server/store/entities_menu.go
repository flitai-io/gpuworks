package store

import "time"

// The console menu's customization (internal/server/menu, ADR 0111): what an
// administrator changed about the built-in menu, kept as overrides keyed by
// stable entry ids, never as a copy of the menu. An entry without a row is
// exactly as the catalog defines it, so an entry a later release adds shows
// up at its default place. Typed columns throughout; a new kind of item
// target adds its own columns.

// MenuState is the header of the menu's customization: one row, id 1,
// written by every save and reset. Revision is what a save names to detect
// another administrator's save in between (MENU_REVISION_CONFLICT); a read
// of it by primary key is all the console manifest costs while the cached
// menus are current.
//
// Ownership: platform.
type MenuState struct {
	ID       uint  `gorm:"primaryKey"`
	Revision int64 `gorm:"not null;default:0"`
	// LandingItem is the item id "/" opens; empty keeps the default.
	LandingItem string `gorm:"size:96;not null;default:''"`
	// UpdatedBy is the username of the administrator who saved last.
	UpdatedBy string `gorm:"size:64;not null;default:''"`
	UpdatedAt time.Time
}

// MenuGroupOverride is one group's change, or a group an administrator
// created (Custom). Zero values keep the default.
//
// Ownership: platform.
type MenuGroupOverride struct {
	// EntryID is the group's stable id: a built-in id (menu/builtin.go) or
	// "custom.<id>".
	EntryID string `gorm:"primaryKey;size:96"`
	Custom  bool   `gorm:"not null;default:false"`
	// Position orders the group among the groups; NULL keeps its default
	// place.
	Position *int
	Hidden   bool   `gorm:"not null;default:false"`
	LabelEN  string `gorm:"column:label_en;size:64;not null;default:''"`
	LabelZH  string `gorm:"column:label_zh;size:64;not null;default:''"`
}

// TableName keeps the table named after what it holds.
func (MenuGroupOverride) TableName() string { return "menu_groups" }

// MenuItemOverride is one item's change, or an item an administrator created
// (Custom).
//
// Ownership: platform.
type MenuItemOverride struct {
	// EntryID is the item's stable id: a built-in id, "ext:<contributor>:<id>"
	// for an extension's entry (kept while the extension is away), or
	// "custom.<id>".
	EntryID string `gorm:"primaryKey;size:160"`
	Custom  bool   `gorm:"not null;default:false"`
	// GroupID moves the item to another group; empty keeps its default.
	GroupID  string `gorm:"size:96;not null;default:''"`
	Position *int
	Hidden   bool   `gorm:"not null;default:false"`
	LabelEN  string `gorm:"column:label_en;size:64;not null;default:''"`
	LabelZH  string `gorm:"column:label_zh;size:64;not null;default:''"`
	// RolesSet says the item's menu_item_roles rows replace its default
	// visibility; with no rows it is then shown to nobody.
	RolesSet bool `gorm:"not null;default:false"`
	// Icon names an icon of the menu's icon set; custom items only.
	Icon string `gorm:"size:32;not null;default:''"`
	// TargetKind is menu.TargetKind (internal, external); custom items only.
	// Each kind has its own target columns below.
	TargetKind string `gorm:"size:16;not null;default:''"`
	TargetURL  string `gorm:"column:target_url;size:2048;not null;default:''"`
	TargetPath string `gorm:"size:512;not null;default:''"`
}

// TableName keeps the table named after what it holds.
func (MenuItemOverride) TableName() string { return "menu_items" }

// MenuItemRole is one role an item with RolesSet is shown to.
//
// Ownership: platform.
type MenuItemRole struct {
	EntryID string `gorm:"primaryKey;size:160"`
	// Role is a menu.Role (admin, user).
	Role string `gorm:"primaryKey;size:16"`
}

// TableName keeps the table named after what it holds.
func (MenuItemRole) TableName() string { return "menu_item_roles" }
