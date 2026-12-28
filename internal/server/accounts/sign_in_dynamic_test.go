package accounts

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestDynamicOptInPerModuleAndOnPageAfterRemoval(t *testing.T) {
	r := NewRegistry(nil, "", nil)
	if r.SignInEnabled() || r.DynamicSignInEnabled() || r.Declared() {
		t.Fatal("fresh registry reports sign-in enabled")
	}

	// SyncSources is refused for any module that did not opt in via EnableDynamicSignIn.
	if err := r.SyncSources("sso", []string{"dingtalk_hq"}, nil, nil); err == nil {
		t.Fatal("SyncSources succeeded without EnableDynamicSignIn")
	}

	r.EnableDynamicSignIn("sso")
	if !r.SignInEnabled() || !r.DynamicSignInEnabled() || r.Declared() {
		t.Fatal("EnableDynamicSignIn did not enable sign-in without static sources")
	}
	// Opt-in is strictly per-module: another module is still refused.
	if err := r.SyncSources("other_mod", []string{"beta"}, nil, nil); err == nil {
		t.Fatal("SyncSources succeeded for a module that did not opt in")
	}

	if err := r.Declare("static_mod", "corp"); err != nil {
		t.Fatal(err)
	}
	if err := r.Offer("static_mod", Entry{Source: "corp", Label: "Corp", Start: "/x/static_mod/start"}); err != nil {
		t.Fatal(err)
	}

	entry := Entry{
		Source:       "dingtalk_hq",
		Label:        "DingTalk HQ",
		Start:        "/x/sso/dingtalk_hq/start",
		StartPattern: "/x/sso/{source}/start",
	}
	if err := r.SyncSources("sso", []string{"dingtalk_hq"}, []Entry{entry}, map[string][]string{"dingtalk_hq": {"branch"}}); err != nil {
		t.Fatal(err)
	}
	if !r.OnPage("dingtalk_hq", "branch") || r.OnPage("dingtalk_hq", "default") {
		t.Fatal("tenant page narrowing not applied")
	}

	// Removing dingtalk_hq makes OnPage return false on every tenant page
	// (preventing a concurrent removal from leaking onto another tenant's page).
	if err := r.SyncSources("sso", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if r.OnPage("dingtalk_hq", "branch") || r.OnPage("dingtalk_hq", "default") {
		t.Fatal("OnPage returned true for removed source")
	}
	if !r.Owns("static_mod", "corp") || !r.OnPage("corp", "default") {
		t.Fatal("clearing sso affected static_mod")
	}

	// Re-adding without tenant narrowing starts unrestricted again (no stale narrowing).
	if err := r.SyncSources("sso", []string{"dingtalk_hq"}, []Entry{entry}, nil); err != nil {
		t.Fatal(err)
	}
	if !r.OnPage("dingtalk_hq", "default") || !r.OnPage("dingtalk_hq", "branch") {
		t.Fatal("re-added source did not reset page narrowing")
	}
}

func TestDynamicEntriesAndSyncSourcesValidationAndAtomicity(t *testing.T) {
	r := NewRegistry(&fakeStore{}, "", nil)
	r.EnableDynamicSignIn("sso")
	if err := r.Declare("static_mod", "corp"); err != nil {
		t.Fatal(err)
	}
	if err := r.Offer("static_mod", Entry{Source: "corp", Label: "Corp", Start: "/x/static_mod/start"}); err != nil {
		t.Fatal(err)
	}
	if err := r.SetSignInTenants("static_mod", "corp", "default"); err != nil {
		t.Fatal(err)
	}
	r.SetRouteChecker(func(module, pattern string) bool {
		return module == "sso" && (pattern == "/x/sso/{source}/start" || pattern == "/x/sso/static_start")
	})

	badEntries := []struct {
		name  string
		entry Entry
	}{
		{"dot-segment in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/../other/start", StartPattern: "/x/sso/{source}/start"}},
		{"percent-encoded dot-dot in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/%2e%2e/start", StartPattern: "/x/sso/{source}/start"}},
		{"percent-encoded slash in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/a%2fb/start", StartPattern: "/x/sso/{source}/start"}},
		{"percent-encoded nul in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/%00/start", StartPattern: "/x/sso/{source}/start"}},
		{"multi-segment Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/a/b/start", StartPattern: "/x/sso/{source}/start"}},
		{"empty segment Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso//start", StartPattern: "/x/sso/{source}/start"}},
		{"query in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/dingtalk/start?x=1", StartPattern: "/x/sso/{source}/start"}},
		{"fragment in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/dingtalk/start#top", StartPattern: "/x/sso/{source}/start"}},
		{"wildcard in Start with empty pattern", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/*"}},
		{"placeholder in Start with empty pattern", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/{source}/start"}},
		{"malformed double placeholder pattern", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/ab/start", StartPattern: "/x/sso/{a}{b}/start"}},
		{"regex placeholder pattern", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/abc/start", StartPattern: "/x/sso/{source:[a-z]+}/start"}},
		{"wildcard in StartPattern", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/abc/start", StartPattern: "/x/sso/*/start"}},
		{"control char in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/dingtalk\n/start", StartPattern: "/x/sso/{source}/start"}},
		{"Start outside namespace", Entry{Source: "dingtalk", Label: "DT", Start: "/x/other/dingtalk/start", StartPattern: "/x/sso/{source}/start"}},
		{"Start does not match pattern", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/dingtalk/other", StartPattern: "/x/sso/{source}/start"}},
		{"unexpanded placeholder in Start", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/{source}/start", StartPattern: "/x/sso/{source}/start"}},
		{"unmounted StartPattern", Entry{Source: "dingtalk", Label: "DT", Start: "/x/sso/dingtalk/bad", StartPattern: "/x/sso/{source}/bad"}},
		{"empty label", Entry{Source: "dingtalk", Label: "   ", Start: "/x/sso/dingtalk/start", StartPattern: "/x/sso/{source}/start"}},
		{"too long label", Entry{Source: "dingtalk", Label: strings.Repeat("a", 65), Start: "/x/sso/dingtalk/start", StartPattern: "/x/sso/{source}/start"}},
	}
	for _, tc := range badEntries {
		if err := r.SyncSources("sso", []string{"dingtalk"}, []Entry{tc.entry}, nil); err == nil {
			t.Fatalf("%s: SyncSources succeeded, want error", tc.name)
		}
		if r.Owns("sso", "dingtalk") {
			t.Fatalf("%s: failed SyncSources leaked source ownership", tc.name)
		}
	}

	// Offer also rejects placeholder/wildcard/percent-encoded Start when StartPattern == "".
	if err := r.Declare("sso", "legacy"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"/x/sso/{source}/start", "/x/sso/*", "/x/sso/%2e%2e/start"} {
		if err := r.Offer("sso", Entry{Source: "legacy", Label: "L", Start: bad}); err == nil {
			t.Fatalf("Offer accepted invalid concrete Start %q", bad)
		}
	}

	// Valid SyncSources atomically sets sources, entries, and tenant pages.
	validEntry := Entry{
		Source:       "dingtalk_hq",
		Label:        "DingTalk HQ",
		Start:        "/x/sso/dingtalk_hq/start",
		StartPattern: "/x/sso/{source}/start",
	}
	if err := r.SyncSources("sso", []string{"dingtalk_hq"}, []Entry{validEntry}, map[string][]string{"dingtalk_hq": {"branch"}}); err != nil {
		t.Fatal(err)
	}
	if !r.Owns("sso", "dingtalk_hq") || !r.OnPage("dingtalk_hq", "branch") || r.OnPage("dingtalk_hq", "default") {
		t.Fatal("SyncSources did not apply ownership and tenant pages")
	}
	if !r.Owns("static_mod", "corp") || !r.OnPage("corp", "default") || r.OnPage("corp", "branch") {
		t.Fatal("SyncSources touched another module's state")
	}

	// Refusal reads live label from snapshot.
	cause := errors.New("idp error")
	out, owned := r.Refusal("sso", "dingtalk_hq", cause)
	if !owned || out.Params()["label"] != "DingTalk HQ" {
		t.Fatalf("Refusal = %+v %v, want label DingTalk HQ", out, owned)
	}

	// Updating label via SyncSources immediately updates Entries() and Refusal().
	validEntry.Label = "DingTalk Renamed"
	if err := r.SyncSources("sso", []string{"dingtalk_hq"}, []Entry{validEntry}, map[string][]string{"dingtalk_hq": {"branch"}}); err != nil {
		t.Fatal(err)
	}
	out, owned = r.Refusal("sso", "dingtalk_hq", cause)
	if !owned || out.Params()["label"] != "DingTalk Renamed" {
		t.Fatalf("Refusal after label update = %+v %v", out, owned)
	}

	// Claiming another module's source or narrowing another module's source fails atomically.
	if err := r.SyncSources("sso", []string{"dingtalk_hq", "corp"}, []Entry{validEntry}, nil); code(err) != messages.ErrorIdentitySourceConflict {
		t.Fatalf("claiming another module's source = %v", err)
	}
	if err := r.SyncSources("sso", []string{"dingtalk_hq"}, []Entry{validEntry}, map[string][]string{"corp": {"branch"}}); code(err) != messages.ErrorIdentitySourceConflict {
		t.Fatalf("narrowing another module's source = %v", err)
	}
	if !r.OnPage("corp", "default") || r.OnPage("corp", "branch") {
		t.Fatal("failed SyncSources mutated another module's pages")
	}

	// Duplicate entries in one SyncSources call are refused.
	if err := r.SyncSources("sso", []string{"dingtalk_hq"}, []Entry{validEntry, validEntry}, nil); err == nil {
		t.Fatal("duplicate entries accepted")
	}

	// Clearing sso's sources removes only sso's entries and pages.
	if err := r.SyncSources("sso", nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if r.Owns("sso", "dingtalk_hq") || len(r.Entries()) != 1 || r.Entries()[0].Source != "corp" {
		t.Fatalf("after clearing sso: owns=%v entries=%+v", r.Owns("sso", "dingtalk_hq"), r.Entries())
	}
}

func TestSignInPathAndPatternHelpers(t *testing.T) {
	if !ValidSignInStartPath("sso", "/x/sso/dingtalk_hq/start", false) {
		t.Fatal("valid concrete path rejected")
	}
	if !ValidSignInStartPattern("sso", "/x/sso/{source}/start", false) {
		t.Fatal("valid pattern rejected")
	}
	if !SignInStartMatchesPattern("sso", "/x/sso/dingtalk_hq/start", "/x/sso/{source}/start") {
		t.Fatal("matching concrete path and pattern rejected")
	}
	for _, tc := range []struct {
		name, mod, start, pat string
	}{
		{"empty module", "", "/x//start", ""},
		{"invalid module chars", "../x", "/x/../x/start", ""},
		{"placeholder without pattern", "sso", "/x/sso/{source}/start", ""},
		{"wildcard without pattern", "sso", "/x/sso/*", ""},
		{"percent dotdot", "sso", "/x/sso/%2e%2e/start", "/x/sso/{source}/start"},
		{"percent slash", "sso", "/x/sso/a%2fb/start", "/x/sso/{source}/start"},
		{"percent nul", "sso", "/x/sso/%00/start", "/x/sso/{source}/start"},
		{"multi-segment", "sso", "/x/sso/a/b/start", "/x/sso/{source}/start"},
		{"empty segment", "sso", "/x/sso//start", "/x/sso/{source}/start"},
		{"adjacent placeholders", "sso", "/x/sso/ab/start", "/x/sso/{a}{b}/start"},
		{"regex placeholder", "sso", "/x/sso/abc/start", "/x/sso/{source:[a-z]+}/start"},
	} {
		if SignInStartMatchesPattern(tc.mod, tc.start, tc.pat) {
			t.Fatalf("%s: SignInStartMatchesPattern(%q, %q, %q) = true, want false", tc.name, tc.mod, tc.start, tc.pat)
		}
	}
}

func TestRegistryConcurrentDynamicReadsAndWrites(t *testing.T) {
	r := NewRegistry(nil, "", nil)
	r.EnableDynamicSignIn("sso")
	if err := r.Declare("static_mod", "corp"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if j%2 == 0 {
					_ = r.SyncSources("sso", []string{"dyn_a"}, []Entry{{
						Source:       "dyn_a",
						Label:        "Dyn A",
						Start:        "/x/sso/dyn_a/start",
						StartPattern: "/x/sso/{source}/start",
					}}, map[string][]string{"dyn_a": {"branch"}})
				} else {
					_ = r.SyncSources("sso", nil, nil, nil)
				}
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_ = r.Entries()
				_ = r.Owns("sso", "dyn_a")
				_ = r.Owns("static_mod", "corp")
				// dyn_a is either narrowed to branch or removed: it must NEVER be on default!
				if r.OnPage("dyn_a", "default") {
					t.Errorf("concurrently removed/narrowed dyn_a leaked onto default page")
				}
				_ = r.OnPage("dyn_a", "branch")
				_ = r.Declared()
				_, _ = r.Refusal("sso", "dyn_a", nil)
			}
		}()
	}
	wg.Wait()
}
