package menu

// Access is how a feature-keyed entry shows, as the menu needs it.
type Access uint8

const (
	// AccessShown: the feature is usable (fully or read-only).
	AccessShown Access = iota
	// AccessLocked: the entry shows, marked locked; its page says why.
	AccessLocked
	// AccessHidden: the entry is left out.
	AccessHidden
)

// AccessFunc answers a feature key's access. Entries without a feature key
// never ask.
type AccessFunc func(feature string) Access

// Menu is the effective menu of one viewer: what the side menu renders, in
// order, with nothing left to decide.
type Menu struct {
	// Landing is the console path "/" opens.
	Landing string
	Groups  []MenuGroup
}

// MenuGroup is a group of the effective menu.
type MenuGroup struct {
	ID       string
	LabelKey string
	Label    Text
	Items    []MenuItem
}

// MenuItem is an entry of the effective menu.
type MenuItem struct {
	ID       string
	Source   Source
	LabelKey string
	Label    Text
	Icon     string
	Target   Target
	Also     []string
	Locked   bool
}

// Resolve is the menu role sees: the laid-out groups without hidden groups
// and items, items the role is not shown, and items whose feature is
// hidden; groups left empty are dropped. Administrators always see the
// settings entry, even when stored overrides hide it or its group, so menu
// management stays reachable.
func Resolve(groups []LaidGroup, landing string, role Role, access AccessFunc) Menu {
	out := Menu{Groups: []MenuGroup{}}
	for _, g := range groups {
		mg := MenuGroup{ID: g.ID, LabelKey: g.LabelKey, Label: g.Label, Items: []MenuItem{}}
		for _, it := range g.Items {
			forced := role == RoleAdmin && it.ID == SettingsItem
			if !forced && (g.Hidden || it.Hidden || !it.shows(role)) {
				continue
			}
			locked := false
			if it.Feature != "" && access != nil {
				switch access(it.Feature) {
				case AccessHidden:
					continue
				case AccessLocked:
					locked = true
				}
			}
			mg.Items = append(mg.Items, MenuItem{
				ID: it.ID, Source: it.Source, LabelKey: it.LabelKey, Label: it.Label, Icon: it.Icon,
				Target: it.Target, Also: it.Also, Locked: locked,
			})
		}
		if len(mg.Items) > 0 {
			out.Groups = append(out.Groups, mg)
		}
	}
	out.Landing = landingPath(out, landing)
	return out
}

// landingPath is where "/" goes: the chosen landing item when the viewer
// sees it, else the default landing item when the viewer sees it, else the
// viewer's first console page, else the default landing item's page (the
// page answers for itself).
func landingPath(m Menu, chosen string) string {
	find := func(id string) (string, bool) {
		for _, g := range m.Groups {
			for _, it := range g.Items {
				if it.ID == id && it.Target.Kind == TargetInternal {
					return it.Target.Path, true
				}
			}
		}
		return "", false
	}
	if chosen != "" {
		if p, ok := find(chosen); ok {
			return p
		}
	}
	if p, ok := find(DefaultLanding); ok {
		return p
	}
	for _, g := range m.Groups {
		for _, it := range g.Items {
			if it.Target.Kind == TargetInternal {
				return it.Target.Path
			}
		}
	}
	def, _ := builtin.Item(DefaultLanding)
	return def.Target.Path
}
