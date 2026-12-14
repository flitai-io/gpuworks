package menu

import (
	"slices"
	"strings"
)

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
	// chosen is the landing item the administrator chose, kept so
	// ForViewer can choose again over what a viewer may use.
	chosen string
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
	// Reads and Action are the core actions the item's page needs
	// (CatalogItem); a custom item opening a console page takes those of
	// the built-in entry filed for the page's section.
	Reads  []string
	Action string
	// Offer is the offer the item's page needs (CatalogItem.Offer).
	Offer string
	// required marks the settings entry kept only so that whoever manages
	// the menu can reach it (the overrides would hide it): it shows only
	// to a viewer who may take SettingsManage (Viewer.shows).
	required bool
}

// SettingsManage is the core action of menu management (the editor's
// routes); a viewer who may take it always keeps the settings entry.
const SettingsManage = "settings.manage"

// Resolve is the menu role sees: the laid-out groups without hidden groups
// and items, items the role is not shown, and items whose feature is
// hidden; groups left empty are dropped. The settings entry stays even when
// stored overrides hide it, its group or it from role, marked required, so
// that ForViewer shows it to whoever may manage the menu (SettingsManage)
// and to nobody else: menu management stays reachable whatever is stored.
func Resolve(groups []LaidGroup, landing string, role Role, access AccessFunc) Menu {
	out := Menu{Groups: []MenuGroup{}}
	for _, g := range groups {
		mg := MenuGroup{ID: g.ID, LabelKey: g.LabelKey, Label: g.Label, Items: []MenuItem{}}
		for _, it := range g.Items {
			required := g.Hidden || it.Hidden || !it.shows(role)
			if required && it.ID != SettingsItem {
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
			reads, action, offer := it.Reads, it.Action, it.Offer
			if it.Source == SourceCustom {
				reads, action, offer = sectionNeeds(it.Target)
			}
			mg.Items = append(mg.Items, MenuItem{
				ID: it.ID, Source: it.Source, LabelKey: it.LabelKey, Label: it.Label, Icon: it.Icon,
				Target: it.Target, Also: it.Also, Locked: locked, Reads: reads, Action: action, Offer: offer, required: required,
			})
		}
		if len(mg.Items) > 0 {
			out.Groups = append(out.Groups, mg)
		}
	}
	out.chosen = landing
	out.Landing = landingPath(out, landing)
	return out
}

// sectionNeeds are the core actions and the offer a custom item's console
// page needs: those of the built-in entry filed for the page's first path
// segment (its own or one it also covers); none for an address or a page no
// built-in entry covers.
func sectionNeeds(t Target) (reads []string, action, offer string) {
	if t.Kind != TargetInternal {
		return nil, "", ""
	}
	section := firstSegment(t.Path)
	for _, it := range builtin.Items {
		if firstSegment(it.Target.Path) == section || slices.Contains(it.Also, section) {
			return it.Reads, it.Action, it.Offer
		}
	}
	return nil, "", ""
}

// firstSegment is the first segment of a console path, without its query or
// fragment.
func firstSegment(p string) string {
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.TrimPrefix(p, "/")
	if i := strings.IndexByte(p, '/'); i >= 0 {
		p = p[:i]
	}
	return p
}

// Viewer is what the menu needs of its reader beyond the role.
type Viewer struct {
	// May reports whether the viewer may take a core action now: their
	// role ceiling less the action restrictions (auth.Claims.Actions). Nil
	// may take none.
	May func(action string) bool
	// Offered reports whether the server offers the viewer a page by a
	// judgment of its own (CatalogItem.Offer), as the console manifest's
	// flags say. Nil offers none.
	Offered func(offer string) bool
	// Extensions is whether extension pages reach the viewer; false
	// outside the default tenant, where no extension route answers (ADR
	// 0101 decision 7).
	Extensions bool
}

// shows reports whether v may use the item: its Action when it names one,
// its Offer when it names one, one of its Reads when it names any, a contributed item only when
// extensions reach v, and the required settings entry only when v may
// manage the menu.
func (v Viewer) shows(it MenuItem) bool {
	if it.Source == SourceContributed && !v.Extensions {
		return false
	}
	may := func(action string) bool { return v.May != nil && v.May(action) }
	if it.required && !may(SettingsManage) {
		return false
	}
	if it.Action != "" && !may(it.Action) {
		return false
	}
	if it.Offer != "" && (v.Offered == nil || !v.Offered(it.Offer)) {
		return false
	}
	return len(it.Reads) == 0 || slices.ContainsFunc(it.Reads, may)
}

// ForViewer is m without the items v may not use, the groups left empty
// dropped, and the landing chosen again over what is left, so "/" opens a
// page the viewer may read. Resolve's menu depends on the role and feature
// access only, which the cache keys on; this narrows it per request without
// resolving again. The settings entry administrators always keep follows
// the viewer's actions too: an administrator outside the default tenant
// reads no settings, and the settings entry the overrides hide shows only to
// whoever may manage the menu. m itself is not changed (it is the cache's).
func (m Menu) ForViewer(v Viewer) Menu {
	drops := false
	for _, g := range m.Groups {
		for _, it := range g.Items {
			if !v.shows(it) {
				drops = true
			}
		}
	}
	if !drops {
		return m
	}
	out := Menu{Groups: make([]MenuGroup, 0, len(m.Groups)), chosen: m.chosen}
	for _, g := range m.Groups {
		items := make([]MenuItem, 0, len(g.Items))
		for _, it := range g.Items {
			if v.shows(it) {
				items = append(items, it)
			}
		}
		if len(items) > 0 {
			g.Items = items
			out.Groups = append(out.Groups, g)
		}
	}
	out.Landing = landingPath(out, m.chosen)
	return out
}

// landingPath is where "/" goes: the chosen landing item when the viewer
// sees it, else the default landing item when the viewer sees it, else the
// viewer's first console page that is not an extension's (an extension's
// entry is the start page only when the administrator chose it, or when the
// menu holds nothing else), else the default landing item's page (the page
// answers for itself).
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
	for _, core := range []bool{true, false} {
		for _, g := range m.Groups {
			for _, it := range g.Items {
				if it.Target.Kind == TargetInternal && (!core || it.Source != SourceContributed) {
					return it.Target.Path
				}
			}
		}
	}
	def, _ := builtin.Item(DefaultLanding)
	return def.Target.Path
}
