package menu

import (
	"errors"
	"time"
)

// ErrRevisionConflict: the menu was saved by someone else since the revision
// a save was based on.
var ErrRevisionConflict = errors.New("the menu changed since it was read")

// Text is a name in the console's languages. An empty language falls back to
// the entry's default name in that language (a built-in or contributed
// entry), or to the other language (a custom entry).
type Text struct {
	EN string
	ZH string
}

// Empty reports whether neither language is set.
func (t Text) Empty() bool { return t.EN == "" && t.ZH == "" }

// GroupOverride is an administrator's change to one group, or a group the
// administrator created (Custom). A field left at its zero value keeps the
// default.
type GroupOverride struct {
	ID     string
	Custom bool
	// Position places the group among the groups; nil keeps its default
	// place.
	Position *int
	Hidden   bool
	Label    Text
}

// ItemOverride is an administrator's change to one item, or an item the
// administrator created (Custom).
type ItemOverride struct {
	ID     string
	Custom bool
	// Group moves the item to another group; empty keeps its default group.
	Group string
	// Position places the item in its group; nil keeps its default place.
	Position *int
	Hidden   bool
	Label    Text
	// RolesSet says Roles replaces the default visibility (every role the
	// entry's rule allows). Roles is then who sees the item; Resolve
	// intersects it with the entry's rule.
	RolesSet bool
	Roles    []Role
	// Icon and Target belong to a custom item only.
	Icon   string
	Target Target
}

// Overrides is the administrator's customization of the menu: only what
// differs from the catalog, keyed by stable entry ids, so an entry a later
// release adds appears at its default place even when the menu was
// customized before it existed.
type Overrides struct {
	// Revision counts saves; a save names the revision it was based on.
	Revision int64
	// Landing is the item "/" opens; empty keeps the default.
	Landing   string
	UpdatedBy string
	UpdatedAt time.Time
	Groups    []GroupOverride
	Items     []ItemOverride
}

func (o Overrides) groupOverride(id string) (GroupOverride, bool) {
	for _, g := range o.Groups {
		if g.ID == id {
			return g, true
		}
	}
	return GroupOverride{}, false
}

func (o Overrides) itemOverride(id string) (ItemOverride, bool) {
	for _, it := range o.Items {
		if it.ID == id {
			return it, true
		}
	}
	return ItemOverride{}, false
}

// Dormant lists the stored item overrides of contributed entries whose
// contributor is not installed now. They stay stored, out of the menu and
// the editor, so an extension installed again finds its entries where the
// administrator put them; a save keeps them and a reset clears them.
func (o Overrides) Dormant(c Catalog) []string {
	var out []string
	for _, it := range o.Items {
		if !IsContributedID(it.ID) {
			continue
		}
		if _, ok := c.Item(it.ID); !ok {
			out = append(out, it.ID)
		}
	}
	return out
}

// customPrefix starts the id of every custom group and item; the editor
// picks the rest (customID).
const customPrefix = "custom."
