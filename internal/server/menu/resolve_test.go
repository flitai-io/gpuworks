package menu

import (
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func ip(v int) *int { return &v }

// ids flattens a menu into "group:item,item" strings for compact comparison.
func ids(m Menu) []string {
	out := []string{}
	for _, g := range m.Groups {
		var items []string
		for _, it := range g.Items {
			items = append(items, it.ID)
		}
		out = append(out, g.ID+":"+strings.Join(items, ","))
	}
	return out
}

// defaultUser is the default menu a user's role resolves to; defaultAdmin
// adds the apps group and the tenants entry, which the catalog shows to
// administrators only.
var defaultUser = []string{
	"overview:dashboard",
	"observability:monitor,scheduling,analytics,task_center",
	"compute:providers,nodes,gpus,storage,networks",
	"models:models,inference_templates,images",
	"inference:deployments,batches,playground,evaluations",
	"admin:api_keys,logs,settings",
}

var defaultAdmin = withApps(replace(defaultUser, 5, "admin:api_keys,logs,settings,tenants"))

// withApps is menu with the apps group before its last group (the
// administration), as an administrator's menu has it.
func withApps(menu []string) []string {
	out := append([]string(nil), menu[:len(menu)-1]...)
	return append(out, "apps:app_center,my_apps", menu[len(menu)-1])
}

func resolve(c Catalog, o Overrides, role Role, access AccessFunc) Menu {
	return Resolve(Layout(c, o), o.Landing, role, access)
}

func TestResolveTable(t *testing.T) {
	gated := Builtin()
	gated.Items = append(gated.Items, CatalogItem{ID: "audit", Group: GroupAdmin, LabelKey: "x", Icon: "logs",
		Target: Target{Kind: TargetInternal, Path: "/audit"}, Feature: "ee.audit", Source: SourceBuiltin, Roles: []Role{RoleAdmin}})
	accessOf := func(a Access) AccessFunc { return func(string) Access { return a } }

	cases := []struct {
		name    string
		catalog Catalog
		o       Overrides
		role    Role
		access  AccessFunc
		want    []string
		landing string
	}{
		{name: "defaults only, admin", catalog: Builtin(), role: RoleAdmin, want: defaultAdmin, landing: "/dashboard"},
		{name: "defaults only, user", catalog: Builtin(), role: RoleUser, want: defaultUser, landing: "/dashboard"},
		{name: "reorder within a group", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: "analytics", Position: ip(0)}, {ID: "monitor", Position: ip(1)}, {ID: "scheduling", Position: ip(2)}}},
			want: replace(defaultUser, 1, "observability:analytics,task_center,monitor,scheduling"), landing: "/dashboard"},
		{name: "move to another group", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: "logs", Group: GroupOverview, Position: ip(1)}, {ID: "dashboard", Position: ip(0)}}},
			want: replace(replace(defaultUser, 0, "overview:dashboard,logs"), 5, "admin:api_keys,settings"), landing: "/dashboard"},
		{name: "hide an item", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: "gpus", Hidden: true}}},
			want: replace(defaultUser, 2, "compute:providers,nodes,storage,networks"), landing: "/dashboard"},
		{name: "hidden group hides its items", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Groups: []GroupOverride{{ID: GroupModels, Hidden: true}}},
			want: drop(defaultUser, 3), landing: "/dashboard"},
		{name: "reorder groups", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Groups: []GroupOverride{{ID: GroupInference, Position: ip(0)}, {ID: GroupOverview, Position: ip(1)}, {ID: GroupObservability, Position: ip(2)}, {ID: GroupCompute, Position: ip(3)}, {ID: GroupModels, Position: ip(4)}, {ID: GroupAdmin, Position: ip(5)}}},
			want: []string{defaultUser[4], defaultUser[0], defaultUser[1], defaultUser[2], defaultUser[3], defaultUser[5]}, landing: "/dashboard"},
		{name: "role narrowed to admins: user does not see it", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: "logs", RolesSet: true, Roles: []Role{RoleAdmin}}}},
			want: replace(defaultUser, 5, "admin:api_keys,settings"), landing: "/dashboard"},
		{name: "role narrowed to admins: admin sees it", catalog: Builtin(), role: RoleAdmin,
			o:    Overrides{Items: []ItemOverride{{ID: "logs", RolesSet: true, Roles: []Role{RoleAdmin}}}},
			want: defaultAdmin, landing: "/dashboard"},
		{name: "an override cannot widen an admin-only entry", catalog: gated, role: RoleUser, access: accessOf(AccessShown),
			o:    Overrides{Items: []ItemOverride{{ID: "audit", RolesSet: true, Roles: []Role{RoleAdmin, RoleUser}}}},
			want: defaultUser, landing: "/dashboard"},
		{name: "feature shown", catalog: gated, role: RoleAdmin, access: accessOf(AccessShown),
			want: withApps(replace(defaultUser, 5, "admin:api_keys,logs,settings,tenants,audit")), landing: "/dashboard"},
		{name: "feature hidden hides it whatever the overrides say", catalog: gated, role: RoleAdmin, access: accessOf(AccessHidden),
			o:    Overrides{Items: []ItemOverride{{ID: "audit", Group: GroupOverview, Position: ip(0)}}},
			want: defaultAdmin, landing: "/dashboard"},
		{name: "feature-gated item moved and renamed", catalog: gated, role: RoleAdmin, access: accessOf(AccessLocked),
			o:    Overrides{Items: []ItemOverride{{ID: "audit", Group: GroupOverview, Position: ip(0), Label: Text{EN: "Audit"}}, {ID: "dashboard", Position: ip(1)}}},
			want: replace(defaultAdmin, 0, "overview:audit,dashboard"), landing: "/dashboard"},
		{name: "settings stays for admins even when stored hidden", catalog: Builtin(), role: RoleAdmin,
			o:    Overrides{Groups: []GroupOverride{{ID: GroupAdmin, Hidden: true}}, Items: []ItemOverride{{ID: SettingsItem, Hidden: true, RolesSet: true, Roles: []Role{}}}},
			want: withApps(replace(defaultUser, 5, "admin:settings")), landing: "/dashboard"},
		{name: "users lose settings when it is hidden", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: SettingsItem, RolesSet: true, Roles: []Role{RoleAdmin}}}},
			want: replace(defaultUser, 5, "admin:api_keys,logs"), landing: "/dashboard"},
		{name: "landing falls back when the dashboard is hidden", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: "dashboard", Hidden: true}}},
			want: drop(defaultUser, 0), landing: "/monitor"},
		{name: "chosen landing", catalog: Builtin(), role: RoleUser,
			o: Overrides{Landing: "deployments"}, want: defaultUser, landing: "/deployments"},
		{name: "chosen landing the viewer does not see", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Landing: "logs", Items: []ItemOverride{{ID: "logs", RolesSet: true, Roles: []Role{RoleAdmin}}}},
			want: replace(defaultUser, 5, "admin:api_keys,settings"), landing: "/dashboard"},
		{name: "custom group and items", catalog: Builtin(), role: RoleUser,
			o: Overrides{
				// The editor gives every group a place once their order changes.
				Groups: []GroupOverride{{ID: "custom.mine", Custom: true, Position: ip(0), Label: Text{EN: "Mine"}},
					{ID: GroupOverview, Position: ip(1)}, {ID: GroupObservability, Position: ip(2)}, {ID: GroupCompute, Position: ip(3)},
					{ID: GroupModels, Position: ip(4)}, {ID: GroupInference, Position: ip(5)}, {ID: GroupAdmin, Position: ip(6)}},
				Items: []ItemOverride{
					{ID: "custom.wiki", Custom: true, Group: "custom.mine", Position: ip(0), Label: Text{EN: "Wiki"}, Icon: "link", Target: Target{Kind: TargetExternal, URL: "https://w.example"}},
					{ID: "custom.secret", Custom: true, Group: "custom.mine", Position: ip(1), Label: Text{EN: "Ops"}, Icon: "link", RolesSet: true, Roles: []Role{RoleAdmin}, Target: Target{Kind: TargetExternal, URL: "https://ops.example"}},
				},
			},
			want: append([]string{"custom.mine:custom.wiki"}, defaultUser...), landing: "/dashboard"},
		{name: "a custom item in a group that no longer exists is left out", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: "custom.lost", Custom: true, Group: "custom.gone", Label: Text{EN: "x"}, Icon: "link", Target: Target{Kind: TargetExternal, URL: "https://x.example"}}}},
			want: defaultUser, landing: "/dashboard"},
		{name: "a move to a group that no longer exists goes back home", catalog: Builtin(), role: RoleUser,
			o:    Overrides{Items: []ItemOverride{{ID: "nodes", Group: "custom.gone", Position: ip(0)}}},
			want: defaultUser, landing: "/dashboard"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := resolve(tc.catalog, tc.o, tc.role, tc.access).ForViewer(roleViewer(tc.role))
			if got := ids(m); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("menu\n got %q\nwant %q", got, tc.want)
			}
			if m.Landing != tc.landing {
				t.Fatalf("landing = %q, want %q", m.Landing, tc.landing)
			}
		})
	}
}

// roleViewer is an account of the default tenant with role: an
// administrator may take every action and is offered the tenants page, a
// user every one but managing settings (and so the menu) and tenants.
func roleViewer(role Role) Viewer {
	return Viewer{Extensions: true, May: func(action string) bool {
		return role == RoleAdmin || (action != SettingsManage && action != "tenants.manage")
	}, Offered: func(offer string) bool { return role == RoleAdmin }}
}

func replace(in []string, i int, s string) []string {
	out := append([]string(nil), in...)
	out[i] = s
	return out
}

func drop(in []string, i int) []string {
	out := append([]string(nil), in[:i]...)
	return append(out, in[i+1:]...)
}

// A locked feature marks the item locked; a renamed item carries its name.
func TestResolveCarriesLockedAndLabels(t *testing.T) {
	c := Builtin().WithContributions([]Contribution{{Contributor: "audit", ID: "log", Group: GroupAdmin, LabelKey: "audit:nav", Icon: "logs", Path: "/audit", Feature: "ee.audit"}})
	o := Overrides{Items: []ItemOverride{{ID: "nodes", Label: Text{ZH: "机器"}}}}
	m := resolve(c, o, RoleAdmin, func(string) Access { return AccessLocked })
	var nodes, audit MenuItem
	for _, g := range m.Groups {
		for _, it := range g.Items {
			switch it.ID {
			case "nodes":
				nodes = it
			case "ext:audit:log":
				audit = it
			}
		}
	}
	if nodes.Label != (Text{ZH: "机器"}) || nodes.LabelKey != "navigation.nodes" || nodes.Locked {
		t.Fatalf("nodes = %+v", nodes)
	}
	if !audit.Locked || audit.Source != SourceContributed || audit.Target.Path != "/audit" {
		t.Fatalf("contributed = %+v", audit)
	}
}

// A contributed entry is in the menu while its extension is installed and
// gone (its overrides dormant, not applied) when it is not.
func TestContributedEntriesComeAndGo(t *testing.T) {
	contribution := []Contribution{{Contributor: "audit", ID: "log", Group: "nowhere", LabelKey: "audit:nav", Icon: "not-an-icon", Path: "/audit", AdminOnly: true}}
	o := Overrides{Items: []ItemOverride{{ID: "ext:audit:log", Group: GroupOverview, Position: ip(1)}, {ID: "dashboard", Position: ip(0)}}}

	installed := Builtin().WithContributions(contribution)
	it, _ := installed.Item("ext:audit:log")
	if it.Group != GroupAdmin || it.Icon != DefaultContributedIcon || !reflect.DeepEqual(it.Roles, []Role{RoleAdmin}) {
		t.Fatalf("catalog entry = %+v", it)
	}
	if got := ids(resolve(installed, o, RoleAdmin, nil)); got[0] != "overview:dashboard,ext:audit:log" {
		t.Fatalf("installed, admin: %q", got)
	}
	if got := ids(resolve(installed, o, RoleUser, nil)); !reflect.DeepEqual(got, defaultUser) {
		t.Fatalf("installed, user: %q", got)
	}
	if got := ids(resolve(Builtin(), o, RoleAdmin, nil)); !reflect.DeepEqual(got, defaultAdmin) {
		t.Fatalf("uninstalled: %q", got)
	}
	if d := o.Dormant(Builtin()); !reflect.DeepEqual(d, []string{"ext:audit:log"}) {
		t.Fatalf("dormant = %q", d)
	}
	if d := o.Dormant(installed); d != nil {
		t.Fatalf("dormant while installed = %q", d)
	}
}

// An entry a later release adds shows up where it ships, even in a group an
// administrator reordered against the older catalog, and the old overrides
// still apply.
func TestNewBuiltinItemAppearsWithOldCustomization(t *testing.T) {
	old := Builtin()
	o := Overrides{Items: []ItemOverride{
		{ID: "networks", Position: ip(0)}, {ID: "providers", Position: ip(1)}, {ID: "nodes", Position: ip(2)}, {ID: "gpus", Position: ip(3)}, {ID: "storage", Position: ip(4)},
		{ID: "logs", Hidden: true},
	}}
	if got := ids(resolve(old, o, RoleUser, nil)); got[2] != "compute:networks,providers,nodes,gpus,storage" {
		t.Fatalf("before: %q", got)
	}
	next := Builtin()
	// "racks" ships between nodes and gpus; "alerts" ships first in observability.
	at := 0
	for i, it := range next.Items {
		if it.ID == "nodes" {
			at = i + 1
		}
	}
	racks := page("racks", GroupCompute, "/racks", "x", "nodes")
	next.Items = append(next.Items[:at], append([]CatalogItem{racks}, next.Items[at:]...)...)
	alerts := page("alerts", GroupObservability, "/alerts", "x", "monitor")
	for i, it := range next.Items {
		if it.ID == "monitor" {
			next.Items = append(next.Items[:i], append([]CatalogItem{alerts}, next.Items[i:]...)...)
			break
		}
	}
	got := ids(resolve(next, o, RoleUser, nil))
	if got[2] != "compute:networks,providers,nodes,racks,gpus,storage" {
		t.Fatalf("new item in a reordered group: %q", got[2])
	}
	if got[1] != "observability:alerts,monitor,scheduling,analytics,task_center" {
		t.Fatalf("new item in a default group: %q", got[1])
	}
	if got[5] != "admin:api_keys,settings" {
		t.Fatalf("old override lost: %q", got[5])
	}
}

// Every built-in group and item has a well-formed id, given once, and every
// built-in item names a group, a known icon and a console page.
func TestEveryBuiltinEntryHasAStableID(t *testing.T) {
	pattern := regexp.MustCompile(`^[a-z][a-z0-9_]{1,31}$`)
	seen := map[string]bool{}
	c := Builtin()
	for _, g := range c.Groups {
		if !pattern.MatchString(g.ID) || seen["g:"+g.ID] {
			t.Fatalf("group id %q", g.ID)
		}
		seen["g:"+g.ID] = true
	}
	for _, it := range c.Items {
		if !pattern.MatchString(it.ID) || seen[it.ID] {
			t.Fatalf("item id %q is malformed or repeated", it.ID)
		}
		seen[it.ID] = true
		if !seen["g:"+it.Group] {
			t.Fatalf("item %s names unknown group %s", it.ID, it.Group)
		}
		if !KnownIcon(it.Icon) || it.LabelKey == "" || it.Source != SourceBuiltin {
			t.Fatalf("item %s = %+v", it.ID, it)
		}
		if it.Target.Kind != TargetInternal || !KnownPath(it.Target.Path, nil) {
			t.Fatalf("item %s opens %+v, no console page", it.ID, it.Target)
		}
	}
	if !seen[SettingsItem] || !seen[DefaultLanding] {
		t.Fatal("the settings and landing entries must be built in")
	}
	// The stable ids are a contract with stored overrides: a change here is
	// a migration, not an edit.
	// New entries only add ids (task_center, app_center, my_apps came
	// with the app platform, ADR 0144, 0149).
	want := []string{"dashboard", "monitor", "scheduling", "analytics", "task_center", "providers", "nodes", "gpus", "storage", "networks",
		"models", "inference_templates", "images", "deployments", "batches", "playground", "evaluations", "app_center", "my_apps",
		"api_keys", "logs", "settings", "tenants"}
	var got []string
	for _, it := range c.Items {
		got = append(got, it.ID)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("built-in ids changed:\n got %q\nwant %q", got, want)
	}
}

func TestRoleOf(t *testing.T) {
	for in, want := range map[string]Role{"admin": RoleAdmin, "user": RoleUser, "member": RoleUser, "": RoleUser} {
		if got := RoleOf(in); got != want {
			t.Fatalf("RoleOf(%q) = %q", in, got)
		}
	}
}

// ForViewer leaves out what the viewer may not use: an entry none of whose
// reads the viewer may take, one whose action the viewer may not take, and
// extensions' entries outside the default tenant; a custom entry opening a
// console page follows the built-in entry of that page's section; emptied
// groups go, and the start page is chosen again over what is left, never an
// extension's entry unless chosen or alone.
func TestForViewerFollowsTheViewersActions(t *testing.T) {
	c := Builtin().WithContributions([]Contribution{{Contributor: "audit", ID: "log", Group: GroupOverview, LabelKey: "audit:nav", Icon: "logs", Path: "/audit"}})
	o := Overrides{Items: []ItemOverride{
		{ID: "custom.keys1", Custom: true, Group: GroupInference, Position: ip(9), Label: Text{EN: "Keys"}, Icon: "link", Target: Target{Kind: TargetInternal, Path: "/apikeys#mine"}},
		{ID: "custom.wiki1", Custom: true, Group: GroupInference, Position: ip(10), Label: Text{EN: "Wiki"}, Icon: "link", Target: Target{Kind: TargetExternal, URL: "https://w.example"}},
	}}
	m := resolve(c, o, RoleAdmin, nil)
	may := func(actions ...string) func(string) bool {
		return func(a string) bool { return slices.Contains(actions, a) }
	}
	everything := func(string) bool { return true }
	if got := m.ForViewer(Viewer{May: everything, Offered: everything, Extensions: true}); !reflect.DeepEqual(got, m) {
		t.Fatalf("a viewer who may do everything gets the menu itself: %q", ids(got))
	}
	tenant := m.ForViewer(Viewer{May: may("models.read", "deployments.read", "platform_tokens.manage", "tenants.manage"), Offered: everything})
	if got := ids(tenant); !reflect.DeepEqual(got, []string{"models:models", "inference:deployments,custom.keys1,custom.wiki1", "admin:api_keys,tenants"}) || tenant.Landing != "/models" {
		t.Fatalf("narrowed = %q landing %s", got, tenant.Landing)
	}
	// The cache's menu is not changed.
	if got := ids(m); got[0] != "overview:dashboard,ext:audit:log" || m.Landing != "/dashboard" {
		t.Fatalf("the resolved menu changed: %q", got)
	}
	// Nothing but an extension's entry: it is the start page.
	alone := m.ForViewer(Viewer{May: may(), Extensions: true})
	if got := ids(alone); !reflect.DeepEqual(got, []string{"overview:ext:audit:log", "inference:custom.wiki1"}) || alone.Landing != "/audit" {
		t.Fatalf("alone = %q landing %s", got, alone.Landing)
	}
	// An extension's entry is not the start page while a core one shows.
	if got := m.ForViewer(Viewer{May: may("logs.read"), Extensions: true}).Landing; got != "/logs" {
		t.Fatalf("landing = %s", got)
	}
	// The administrator's choice holds for whoever may use it.
	chosen := resolve(c, Overrides{Landing: "nodes"}, RoleAdmin, nil)
	if got := chosen.ForViewer(Viewer{May: may("nodes.read", "models.read")}).Landing; got != "/nodes" {
		t.Fatalf("chosen landing = %s", got)
	}
	if got := chosen.ForViewer(Viewer{May: may("models.read")}).Landing; got != "/models" {
		t.Fatalf("chosen landing the viewer may not use = %s", got)
	}
}

// The settings entry stored overrides hide stays for whoever may manage the
// menu and goes for everyone else, whatever the role.
// The tenants entry, and a custom entry opening the tenants page, show only
// to a viewer the server offers the page (the manifest's tenants_available),
// and the offer does not stand in for tenants.manage.
func TestForViewerFollowsTheServersOffers(t *testing.T) {
	o := Overrides{Items: []ItemOverride{
		{ID: "custom.tenants1", Custom: true, Group: GroupInference, Position: ip(9), Label: Text{EN: "Orgs"}, Icon: "link", Target: Target{Kind: TargetInternal, Path: "/tenants"}},
	}}
	m := resolve(Builtin(), o, RoleAdmin, nil)
	everything := func(string) bool { return true }
	none := func(string) bool { return false }
	shows := func(v Viewer) (builtin, custom bool) {
		for _, g := range m.ForViewer(v).Groups {
			for _, it := range g.Items {
				builtin = builtin || it.ID == TenantsItem
				custom = custom || it.ID == "custom.tenants1"
			}
		}
		return builtin, custom
	}
	for _, tc := range []struct {
		name  string
		v     Viewer
		shown bool
	}{
		{"offered with tenants.manage", Viewer{May: everything, Offered: everything}, true},
		{"not offered", Viewer{May: everything, Offered: none}, false},
		{"no offers answered", Viewer{May: everything}, false},
		{"offered without tenants.manage", Viewer{May: func(a string) bool { return a != "tenants.manage" }, Offered: everything}, false},
		{"offered something else", Viewer{May: everything, Offered: func(o string) bool { return o != OfferTenants }}, false},
	} {
		builtin, custom := shows(tc.v)
		if builtin != tc.shown || custom != tc.shown {
			t.Errorf("%s: tenants entry %v, custom entry %v, want %v", tc.name, builtin, custom, tc.shown)
		}
	}
}

func TestTheSettingsEntryStaysForWhoeverManagesTheMenu(t *testing.T) {
	o := Overrides{Groups: []GroupOverride{{ID: GroupAdmin, Hidden: true}}, Items: []ItemOverride{{ID: SettingsItem, Hidden: true}}}
	for _, role := range Roles {
		m := resolve(Builtin(), o, role, nil)
		manager := m.ForViewer(Viewer{May: func(string) bool { return true }})
		if got := ids(manager); got[len(got)-1] != "admin:settings" {
			t.Fatalf("%s, may manage settings: %q", role, got)
		}
		reader := m.ForViewer(Viewer{May: func(a string) bool { return a != SettingsManage }})
		if got := ids(reader); slices.Contains(got, "admin:settings") {
			t.Fatalf("%s, may only read settings: %q", role, got)
		}
	}
}
