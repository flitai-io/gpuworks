package menu

import (
	"errors"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func custom(id, group string, target Target) ItemOverride {
	return ItemOverride{ID: id, Custom: true, Group: group, Position: ip(9), Label: Text{EN: "Entry"}, Icon: "link", Target: target}
}

func TestValidate(t *testing.T) {
	c := Builtin().WithContributions([]Contribution{{Contributor: "audit", ID: "log", Group: GroupAdmin, LabelKey: "a", Path: "/audit", AdminOnly: true}})
	ext := Target{Kind: TargetExternal, URL: "https://wiki.example.com/x?y=1"}
	cases := []struct {
		name  string
		o     Overrides
		code  string
		field string
	}{
		{name: "empty is fine", o: Overrides{}},
		{name: "a full valid save", o: Overrides{
			Landing: "custom.page1",
			Groups:  []GroupOverride{{ID: "custom.mine", Custom: true, Label: Text{ZH: "我的"}}, {ID: GroupModels, Hidden: true, Label: Text{EN: "AI"}}},
			Items: []ItemOverride{
				custom("custom.wiki", "custom.mine", ext),
				custom("custom.page1", GroupOverview, Target{Kind: TargetInternal, Path: "/settings#branding"}),
				custom("custom.page2", GroupOverview, Target{Kind: TargetInternal, Path: "/audit/events"}),
				{ID: "ext:audit:log", Group: "custom.mine", RolesSet: true, Roles: []Role{RoleAdmin}},
				{ID: "nodes", RolesSet: true, Roles: []Role{}},
			},
		}},
		{name: "unknown built-in group", o: Overrides{Groups: []GroupOverride{{ID: "nope"}}}, code: messages.ErrorMenuEntryUnknown},
		{name: "unknown item", o: Overrides{Items: []ItemOverride{{ID: "nope"}}}, code: messages.ErrorMenuEntryUnknown},
		{name: "contributed entry not installed", o: Overrides{Items: []ItemOverride{{ID: "ext:gone:x"}}}, code: messages.ErrorMenuEntryUnknown},
		{name: "duplicate item", o: Overrides{Items: []ItemOverride{{ID: "nodes"}, {ID: "nodes"}}}, code: messages.ErrorMenuEntryInvalid, field: "id"},
		{name: "bad custom id", o: Overrides{Items: []ItemOverride{custom("custom.UPPER", GroupAdmin, ext)}}, code: messages.ErrorMenuEntryInvalid, field: "id"},
		{name: "custom group without a name", o: Overrides{Groups: []GroupOverride{{ID: "custom.mine", Custom: true}}}, code: messages.ErrorMenuEntryInvalid, field: "label"},
		{name: "label too long", o: Overrides{Items: []ItemOverride{{ID: "nodes", Label: Text{ZH: strings.Repeat("节", MaxLabel+1)}}}}, code: messages.ErrorMenuEntryInvalid, field: "label.zh"},
		{name: "label with a newline", o: Overrides{Items: []ItemOverride{{ID: "nodes", Label: Text{EN: "a\nb"}}}}, code: messages.ErrorMenuEntryInvalid, field: "label.en"},
		{name: "position out of range", o: Overrides{Items: []ItemOverride{{ID: "nodes", Position: ip(-1)}}}, code: messages.ErrorMenuEntryInvalid, field: "position"},
		{name: "built-in item with a target", o: Overrides{Items: []ItemOverride{{ID: "nodes", Target: ext}}}, code: messages.ErrorMenuEntryInvalid, field: "target"},
		{name: "move to an unknown group", o: Overrides{Items: []ItemOverride{{ID: "nodes", Group: "custom.gone"}}}, code: messages.ErrorMenuGroupUnknown, field: "group"},
		{name: "javascript url", o: Overrides{Items: []ItemOverride{custom("custom.bad1", GroupAdmin, Target{Kind: TargetExternal, URL: "javascript:alert(1)"})}}, code: messages.ErrorMenuTargetURLInvalid, field: "target.url"},
		{name: "relative url", o: Overrides{Items: []ItemOverride{custom("custom.bad1", GroupAdmin, Target{Kind: TargetExternal, URL: "wiki.example.com"})}}, code: messages.ErrorMenuTargetURLInvalid, field: "target.url"},
		{name: "ftp url", o: Overrides{Items: []ItemOverride{custom("custom.bad1", GroupAdmin, Target{Kind: TargetExternal, URL: "ftp://x.example"})}}, code: messages.ErrorMenuTargetURLInvalid, field: "target.url"},
		{name: "unknown console path", o: Overrides{Items: []ItemOverride{custom("custom.bad1", GroupAdmin, Target{Kind: TargetInternal, Path: "/nowhere"})}}, code: messages.ErrorMenuTargetPathUnknown, field: "target.path"},
		{name: "protocol-relative path", o: Overrides{Items: []ItemOverride{custom("custom.bad1", GroupAdmin, Target{Kind: TargetInternal, Path: "//evil.example/x"})}}, code: messages.ErrorMenuTargetPathUnknown, field: "target.path"},
		{name: "unknown target kind", o: Overrides{Items: []ItemOverride{custom("custom.bad1", GroupAdmin, Target{Kind: "app"})}}, code: messages.ErrorMenuTargetKindUnknown, field: "target.kind"},
		{name: "unknown icon", o: Overrides{Items: []ItemOverride{func() ItemOverride { it := custom("custom.bad1", GroupAdmin, ext); it.Icon = "rocket-ship"; return it }()}}, code: messages.ErrorMenuIconUnknown, field: "icon"},
		{name: "widening an admin-only entry", o: Overrides{Items: []ItemOverride{{ID: "ext:audit:log", RolesSet: true, Roles: []Role{RoleAdmin, RoleUser}}}}, code: messages.ErrorMenuRoleNotAllowed, field: "roles"},
		{name: "unknown role", o: Overrides{Items: []ItemOverride{{ID: "nodes", RolesSet: true, Roles: []Role{"root"}}}}, code: messages.ErrorMenuRoleNotAllowed, field: "roles"},
		{name: "hiding settings", o: Overrides{Items: []ItemOverride{{ID: SettingsItem, Hidden: true}}}, code: messages.ErrorMenuSettingsRequired},
		{name: "settings away from admins", o: Overrides{Items: []ItemOverride{{ID: SettingsItem, RolesSet: true, Roles: []Role{RoleUser}}}}, code: messages.ErrorMenuSettingsRequired},
		{name: "hiding settings' group", o: Overrides{Groups: []GroupOverride{{ID: GroupAdmin, Hidden: true}}}, code: messages.ErrorMenuSettingsRequired},
		{name: "settings moved to a hidden group", o: Overrides{Groups: []GroupOverride{{ID: GroupModels, Hidden: true}}, Items: []ItemOverride{{ID: SettingsItem, Group: GroupModels}}}, code: messages.ErrorMenuSettingsRequired},
		{name: "settings moved out of a hidden group is fine", o: Overrides{Groups: []GroupOverride{{ID: GroupAdmin, Hidden: true}}, Items: []ItemOverride{{ID: SettingsItem, Group: GroupModels}}}},
		{name: "landing on an external item", o: Overrides{Landing: "custom.wiki", Items: []ItemOverride{custom("custom.wiki", GroupAdmin, ext)}}, code: messages.ErrorMenuLandingInvalid, field: "landing"},
		{name: "landing on nothing", o: Overrides{Landing: "nope"}, code: messages.ErrorMenuLandingInvalid, field: "landing"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(c, tc.o)
			if tc.code == "" {
				if err != nil {
					t.Fatalf("refused: %s %v", err.Code(), err.Params())
				}
				return
			}
			var pe *messages.ProductError
			if err == nil || !errors.As(error(err), &pe) || pe.Code() != tc.code {
				t.Fatalf("err = %v, want %s", err, tc.code)
			}
			if tc.field != "" && pe.Params()["field"] != tc.field {
				t.Fatalf("field = %v, want %s", pe.Params()["field"], tc.field)
			}
		})
	}
}

func TestValidateCapsCustomEntries(t *testing.T) {
	var o Overrides
	for i := 0; i <= MaxCustomItems; i++ {
		o.Items = append(o.Items, custom("custom.i"+strings.Repeat("a", 3)+itoa(i), GroupAdmin, Target{Kind: TargetExternal, URL: "https://x.example"}))
	}
	if err := Validate(Builtin(), o); err == nil || err.Code() != messages.ErrorMenuTooManyEntries {
		t.Fatalf("err = %v", err)
	}
}

func itoa(i int) string {
	const digits = "0123456789"
	if i < 10 {
		return string(digits[i])
	}
	return itoa(i/10) + string(digits[i%10])
}

func TestKnownPath(t *testing.T) {
	for p, want := range map[string]bool{
		"/dashboard": true, "/analytics": true, "/analytics/usage": true, "/playground/chat": true, "/playground": true,
		"/nodes?status=offline": true, "/settings#menu": true, "/evaluations/42": true, "/nodes/": true,
		"/monitor/d": false, "/nowhere": false, "dashboard": false, "//x.example/dashboard": false, "https://x/dashboard": false,
		"/analytics/a/b": false, "": false,
	} {
		if got := KnownPath(p, nil); got != want {
			t.Errorf("KnownPath(%q) = %v, want %v", p, got, want)
		}
	}
	if !KnownPath("/audit/x", []string{"/audit"}) || KnownPath("/auditing", []string{"/audit"}) {
		t.Error("extension paths match exactly or as a parent")
	}
}

// The server's list of console pages is the console's route table: every
// <Route path> of ui/src/App.tsx (but the start-page, sign-in and catch-all ones) is
// listed, and nothing else is.
func TestConsolePagesMatchTheConsoleRoutes(t *testing.T) {
	src, err := os.ReadFile("../../../ui/src/App.tsx")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`<Route path="([^"]+)"`).FindAllStringSubmatch(string(src), -1) {
		switch m[1] {
		case "/", "/login", "/t/:slug/login", "*":
			// Where the console opens (FirstPage) and sign-in addresses, not pages.
			continue
		}
		seen[m[1]] = true
	}
	var app, server []string
	for p := range seen {
		app = append(app, p)
	}
	server = append(server, ConsolePages...)
	sort.Strings(app)
	sort.Strings(server)
	if !reflect.DeepEqual(app, server) {
		t.Fatalf("console routes differ\n App.tsx %q\n  server %q", app, server)
	}
}

// The console draws every icon of the set, and offers no other.
func TestConsoleDrawsEveryMenuIcon(t *testing.T) {
	src, err := os.ReadFile("../../../ui/src/app/menu/menuIcons.ts")
	if err != nil {
		t.Fatal(err)
	}
	block := regexp.MustCompile(`(?s)export const MENU_ICONS[^{]*\{(.*?)\n\};`).FindStringSubmatch(string(src))
	if block == nil {
		t.Fatal("menuIcons.ts has no MENU_ICONS")
	}
	var drawn []string
	for _, m := range regexp.MustCompile(`(?m)^\s*([a-z_]+):`).FindAllStringSubmatch(block[1], -1) {
		drawn = append(drawn, m[1])
	}
	want := append([]string(nil), Icons...)
	sort.Strings(drawn)
	sort.Strings(want)
	if !reflect.DeepEqual(drawn, want) {
		t.Fatalf("console icons %q, server icons %q", drawn, want)
	}
}

func TestCacheResolvesOncePerRevisionRoleAndAccess(t *testing.T) {
	c := Builtin().WithContributions([]Contribution{{Contributor: "audit", ID: "log", Group: GroupAdmin, LabelKey: "a", Path: "/audit", Feature: "ee.audit"}})
	cache := NewCache(c)
	loads := 0
	stored := Overrides{Revision: 1, Items: []ItemOverride{{ID: "nodes", Hidden: true}}}
	load := func() (Overrides, error) { loads++; return stored, nil }
	shown := func(string) Access { return AccessShown }
	hidden := func(string) Access { return AccessHidden }

	a, _ := cache.Menu(1, RoleAdmin, shown, load)
	b, _ := cache.Menu(1, RoleAdmin, shown, load)
	if loads != 1 || !reflect.DeepEqual(a, b) {
		t.Fatalf("loads = %d", loads)
	}
	h, _ := cache.Menu(1, RoleAdmin, hidden, load)
	if loads != 1 || reflect.DeepEqual(ids(a), ids(h)) {
		t.Fatal("a feature change must resolve again without reading the store")
	}
	stored = Overrides{Revision: 2}
	n, _ := cache.Menu(2, RoleAdmin, shown, load)
	if loads != 2 || reflect.DeepEqual(ids(a), ids(n)) {
		t.Fatalf("new revision: loads = %d", loads)
	}
	if _, err := cache.Menu(3, RoleAdmin, shown, func() (Overrides, error) { return Overrides{}, errors.New("db down") }); err == nil {
		t.Fatal("a failed load must fail the read")
	}
}
