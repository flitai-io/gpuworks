package menu

import "sort"

// LaidGroup is a group with the overrides applied: every group, hidden or
// not, in menu order, holding every item filed under it.
type LaidGroup struct {
	ID       string
	Source   Source
	LabelKey string
	Label    Text
	Hidden   bool
	Items    []LaidItem
}

// LaidItem is an item with the overrides applied.
type LaidItem struct {
	CatalogItem
	// DefaultGroup is where the catalog files the item; empty for a custom
	// item.
	DefaultGroup string
	Label        Text
	Hidden       bool
	// Roles are who sees the item: the override's roles intersected with
	// the entry's rule, or the rule itself when there is no override.
	Roles []Role
}

// shows reports whether the item's visibility includes role.
func (it LaidItem) shows(role Role) bool {
	for _, r := range it.Roles {
		if r == role {
			return true
		}
	}
	return false
}

// Layout applies the overrides to the catalog. Overrides naming an entry the
// catalog lacks (a contributor that is not installed, a stale group) are
// left out; an item whose override names a group that does not exist goes
// back to its default group.
func Layout(c Catalog, o Overrides) []LaidGroup {
	groups := make([]LaidGroup, 0, len(c.Groups)+len(o.Groups))
	var groupOrder []orderable
	defaultGroupOrder := make([]string, 0, len(c.Groups))
	for i, g := range c.Groups {
		lg := LaidGroup{ID: g.ID, Source: SourceBuiltin, LabelKey: g.LabelKey}
		ov, _ := o.groupOverride(g.ID)
		lg.Hidden, lg.Label = ov.Hidden, ov.Label
		groups = append(groups, lg)
		groupOrder = append(groupOrder, orderable{id: g.ID, pos: ov.Position, defaultIndex: i})
		defaultGroupOrder = append(defaultGroupOrder, g.ID)
	}
	for _, ov := range o.Groups {
		if !ov.Custom {
			continue
		}
		groups = append(groups, LaidGroup{ID: ov.ID, Source: SourceCustom, Hidden: ov.Hidden, Label: ov.Label})
		groupOrder = append(groupOrder, orderable{id: ov.ID, pos: ov.Position, defaultIndex: -1})
	}
	byID := make(map[string]*LaidGroup, len(groups))
	for i := range groups {
		byID[groups[i].ID] = &groups[i]
	}

	members := map[string][]orderable{}
	items := map[string]LaidItem{}
	defaultMembers := map[string][]string{}
	for i, ci := range c.Items {
		defaultMembers[ci.Group] = append(defaultMembers[ci.Group], ci.ID)
		ov, _ := o.itemOverride(ci.ID)
		it := LaidItem{CatalogItem: ci, DefaultGroup: ci.Group, Label: ov.Label, Hidden: ov.Hidden, Roles: ci.AllowedRoles()}
		if ov.RolesSet {
			it.Roles = intersect(ov.Roles, it.Roles)
		}
		group, pos, defaultIndex := ci.Group, ov.Position, i
		if ov.Group != "" && ov.Group != ci.Group {
			if _, ok := byID[ov.Group]; ok {
				group, defaultIndex = ov.Group, -1
			} else {
				// Its position was a place in the group that is gone.
				pos = nil
			}
		}
		if _, ok := byID[group]; !ok {
			continue
		}
		it.Group = group
		items[ci.ID] = it
		members[group] = append(members[group], orderable{id: ci.ID, pos: pos, defaultIndex: defaultIndex})
	}
	for _, ov := range o.Items {
		if !ov.Custom {
			continue
		}
		if _, ok := byID[ov.Group]; !ok {
			continue
		}
		it := LaidItem{
			CatalogItem: CatalogItem{ID: ov.ID, Group: ov.Group, Icon: ov.Icon, Target: ov.Target, Source: SourceCustom},
			Label:       ov.Label, Hidden: ov.Hidden, Roles: append([]Role(nil), Roles...),
		}
		if ov.RolesSet {
			it.Roles = intersect(ov.Roles, Roles)
		}
		items[ov.ID] = it
		members[ov.Group] = append(members[ov.Group], orderable{id: ov.ID, pos: ov.Position, defaultIndex: -1})
	}

	out := make([]LaidGroup, 0, len(groups))
	for _, id := range order(groupOrder, defaultGroupOrder) {
		g := *byID[id]
		for _, itemID := range order(members[id], defaultMembers[id]) {
			g.Items = append(g.Items, items[itemID])
		}
		out = append(out, g)
	}
	return out
}

// intersect keeps the roles of want that allowed has, in Roles order.
func intersect(want, allowed []Role) []Role {
	out := []Role{}
	for _, r := range Roles {
		if contains(want, r) && contains(allowed, r) {
			out = append(out, r)
		}
	}
	return out
}

func contains(roles []Role, r Role) bool {
	for _, x := range roles {
		if x == r {
			return true
		}
	}
	return false
}

// orderable is one member of a group (or one group) to be ordered.
type orderable struct {
	id  string
	pos *int
	// defaultIndex is the member's place in the default order, or -1 for
	// one that is not there by default (moved in, or custom).
	defaultIndex int
}

// order lays the members out: the ones with a position in position order;
// then each one without, in default order, right after the nearest member
// that precedes it by default (first when none does). So an entry a later
// release adds lands where it ships even in a group an administrator
// reordered, and a group nobody reordered keeps its default order. Members
// without either go last, by id.
func order(members []orderable, defaultOrder []string) []string {
	var placed, floating, loose []orderable
	for _, m := range members {
		switch {
		case m.pos != nil:
			placed = append(placed, m)
		case m.defaultIndex >= 0:
			floating = append(floating, m)
		default:
			loose = append(loose, m)
		}
	}
	sort.SliceStable(placed, func(i, j int) bool {
		a, b := placed[i], placed[j]
		if *a.pos != *b.pos {
			return *a.pos < *b.pos
		}
		if a.defaultIndex != b.defaultIndex {
			return a.defaultIndex < b.defaultIndex
		}
		return a.id < b.id
	})
	sort.SliceStable(floating, func(i, j int) bool { return floating[i].defaultIndex < floating[j].defaultIndex })
	sort.SliceStable(loose, func(i, j int) bool { return loose[i].id < loose[j].id })

	out := make([]string, 0, len(members))
	for _, m := range placed {
		out = append(out, m.id)
	}
	rank := make(map[string]int, len(defaultOrder))
	for i, id := range defaultOrder {
		rank[id] = i
	}
	for _, m := range floating {
		at := 0
		for k := rank[m.id] - 1; k >= 0; k-- {
			if idx := indexOf(out, defaultOrder[k]); idx >= 0 {
				at = idx + 1
				break
			}
		}
		out = append(out, "")
		copy(out[at+1:], out[at:])
		out[at] = m.id
	}
	for _, m := range loose {
		out = append(out, m.id)
	}
	return out
}

func indexOf(ids []string, id string) int {
	for i, x := range ids {
		if x == id {
			return i
		}
	}
	return -1
}
