// Runtime registration, update, and removal of external identity sources and
// sign-in entries without restarting the server (ADR 0085).

package extmodule

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/accounts"
	"gpuworks.ai/gpuworks/internal/server/api"
	"gpuworks.ai/gpuworks/internal/server/app"
	"gpuworks.ai/gpuworks/internal/server/featuregate"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv"
)

type dynamicSSOModule struct {
	name    string
	provide atomic.Uint32
	host    *app.Host
}

func newDynamicSSOModule(name string) *dynamicSSOModule {
	m := &dynamicSSOModule{name: name}
	m.provide.Store(uint32(featuregate.Full))
	return m
}

func (m *dynamicSSOModule) Name() string { return m.name }

func (m *dynamicSSOModule) feature() featuregate.Key {
	return featuregate.Key(m.name + ".sign_in")
}

func (m *dynamicSSOModule) Init(_ context.Context, h *app.Host) error {
	m.host = h
	h.EnableDynamicSignIn()
	h.DeclareFeatures(featuregate.Feature{Key: m.feature()})
	if err := h.ProvideFeatures(dynamicSSOAccess{m}); err != nil {
		return err
	}
	h.MountAPI(dynamicSSORoutes{m})
	return nil
}

type dynamicSSOAccess struct{ m *dynamicSSOModule }

func (a dynamicSSOAccess) Availability(featuregate.Key) featuregate.Availability {
	return featuregate.Availability{Access: featuregate.Access(a.m.provide.Load())}
}

type dynamicSSORoutes struct{ m *dynamicSSOModule }

func (r dynamicSSORoutes) Name() string { return r.m.name }

func (r dynamicSSORoutes) Routes(mt api.Mounter) {
	mt.Handle(api.RouteSpec{
		Method:  http.MethodGet,
		Pattern: "/x/" + r.m.name + "/{source}/start",
		Access:  api.AccessPublic,
		Action:  r.m.name + ".start",
		Feature: r.m.feature(),
		SignIn:  true,
	}, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		source := chi.URLParam(req, "source")
		q := req.URL.Query()
		if q.Get("refuse") != "" {
			r.m.host.RefuseSignIn(w, req, source, errors.New("idp refused"))
			return
		}
		handle := q.Get("handle")
		profile := accounts.Profile{Username: q.Get("username")}
		acc := r.m.host.AccountsFor(req.Context())
		if in := q.Get("in"); in != "" {
			tid, err := strconv.ParseUint(in, 10, 32)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			acc = acc.In(uint(tid))
		}
		r.m.host.FinishSignIn(w, req, source, acc.Outcome(source, q.Get("subject"), profile, handle))
	}))
	mt.Handle(api.RouteSpec{
		Method:  http.MethodGet,
		Pattern: "/x/" + r.m.name + "/{source}/not_sign_in",
		Access:  api.AccessPublic,
		Action:  r.m.name + ".not_sign_in",
		Feature: r.m.feature(),
	}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
}

func TestModuleRegistersAndRemovesSignInSourcesAtRuntime(t *testing.T) {
	dyn := newDynamicSSOModule("dynsso")
	e := testenv.NewOnDiskConfigured(t, func(cfg *app.Config) {
		cfg.Extensions = app.Extensions{Modules: []app.Module{dyn}}
	})
	branchTenant(t, e)
	if err := e.Store().DB().Create(&store.Tenant{ID: 3, Slug: "other", Name: "Other"}).Error; err != nil {
		t.Fatal(err)
	}

	type optionEntry struct {
		Source string `json:"source"`
		Label  string `json:"label"`
		URL    string `json:"url"`
	}
	readEntries := func(query string) []optionEntry {
		t.Helper()
		status, _, body := get(t, http.DefaultClient, e.URL()+"/api/v1/auth/sign-in-options"+query)
		if status != http.StatusOK {
			t.Fatalf("sign-in-options%s = %d %s", query, status, body)
		}
		var out struct {
			Entries []optionEntry `json:"entries"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		return out.Entries
	}

	// 1. Starts with 0 sources -> empty options on every tenant page.
	if got := readEntries(""); len(got) != 0 {
		t.Fatalf("initial default options = %+v, want empty", got)
	}
	if got := readEntries("?tenant=branch"); len(got) != 0 {
		t.Fatalf("initial branch options = %+v, want empty", got)
	}

	// Unmounted or non-SignIn StartPattern is rejected at SyncSignInSources call time.
	if err := dyn.host.SyncSignInSources([]string{"dingtalk_hq"}, []app.SignInEntry{{
		Source:       "dingtalk_hq",
		Label:        "Bad Route",
		Start:        "/x/dynsso/dingtalk_hq/not_sign_in",
		StartPattern: "/x/dynsso/{source}/not_sign_in",
	}}, nil); err == nil {
		t.Fatal("SyncSignInSources accepted non-SignIn route")
	}

	// 2. Add a dynamic source scoped to tenant "branch" at runtime.
	entry := app.SignInEntry{
		Source:       "dingtalk_hq",
		Label:        "DingTalk HQ",
		Start:        "/x/dynsso/dingtalk_hq/start",
		StartPattern: "/x/dynsso/{source}/start",
	}
	if err := dyn.host.SyncSignInSources([]string{"dingtalk_hq"}, []app.SignInEntry{entry}, map[string][]string{"dingtalk_hq": {"branch"}}); err != nil {
		t.Fatalf("SyncSignInSources add = %v", err)
	}

	// Appears ONLY on branch's login page.
	if got := readEntries(""); len(got) != 0 {
		t.Fatalf("default options = %+v, want empty", got)
	}
	if got := readEntries("?tenant=other"); len(got) != 0 {
		t.Fatalf("other tenant options = %+v, want empty", got)
	}
	branchEntries := readEntries("?tenant=branch")
	if len(branchEntries) != 1 || branchEntries[0].Source != "dingtalk_hq" || branchEntries[0].Label != "DingTalk HQ" ||
		branchEntries[0].URL != "/api/v1/auth/sign-in/start?source=dingtalk_hq&tenant=branch" {
		t.Fatalf("branch options = %+v", branchEntries)
	}

	// 3. Complete a full browser sign-in through the parameterized start route into tenant "branch".
	c := browser(t)
	c.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if strings.HasSuffix(req.URL.Path, "/x/dynsso/dingtalk_hq/start") {
			q := req.URL.Query()
			q.Set("subject", "dt:100")
			q.Set("username", "alice_dt")
			q.Set("in", "2")
			req.URL.RawQuery = q.Encode()
		}
		if req.URL.Path == "/" || req.URL.Path == "/login" || strings.HasSuffix(req.URL.Path, "/login") {
			return http.ErrUseLastResponse
		}
		return nil
	}
	status, loc, _ := get(t, c, e.URL()+branchEntries[0].URL)
	if status != http.StatusFound || loc != "/" || sessionTenant(t, e, c) != "branch" {
		t.Fatalf("dynamic sign-in = %d %q, session tenant = %q", status, loc, sessionTenant(t, e, c))
	}

	// 4. Feature-gate locking and hiding immediately withdraw the dynamic source.
	for _, access := range []featuregate.Access{featuregate.Locked, featuregate.Hidden} {
		dyn.provide.Store(uint32(access))
		if got := readEntries("?tenant=branch"); len(got) != 0 {
			t.Fatalf("branch options under feature access %v = %+v, want empty", access, got)
		}
		b := browser(t)
		b.CheckRedirect = func(req *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
		st, l, _ := get(t, b, e.URL()+"/api/v1/auth/sign-in/start?source=dingtalk_hq&tenant=branch")
		if st != http.StatusFound || l != "/t/branch/login" {
			t.Fatalf("start under feature access %v = %d %q", access, st, l)
		}
		if code, params := refusalOf(t, e, b); code != messages.ErrorIdentitySourceUnavailable || params["source"] != "dingtalk_hq" {
			t.Fatalf("refusal under feature access %v = %q %v", access, code, params)
		}
	}
	dyn.provide.Store(uint32(featuregate.Full))

	// 5. Updating label at runtime reflects immediately in options and RefuseSignIn.
	entry.Label = "DingTalk HQ v2"
	if err := dyn.host.SyncSignInSources([]string{"dingtalk_hq"}, []app.SignInEntry{entry}, map[string][]string{"dingtalk_hq": {"branch"}}); err != nil {
		t.Fatalf("SyncSignInSources update = %v", err)
	}
	if got := readEntries("?tenant=branch"); len(got) != 1 || got[0].Label != "DingTalk HQ v2" {
		t.Fatalf("updated branch options = %+v", got)
	}
	rb := browser(t)
	rb.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		if strings.HasSuffix(req.URL.Path, "/x/dynsso/dingtalk_hq/start") {
			q := req.URL.Query()
			q.Set("refuse", "1")
			req.URL.RawQuery = q.Encode()
		}
		if req.URL.Path == "/login" {
			return http.ErrUseLastResponse
		}
		return nil
	}
	if st, l, _ := get(t, rb, e.URL()+"/api/v1/auth/sign-in/start?source=dingtalk_hq&tenant=branch"); st != http.StatusFound || l != "/login" {
		t.Fatalf("refused dynamic sign-in = %d %q", st, l)
	}
	if code, params := refusalOf(t, e, rb); code != messages.ErrorIdentitySignInFailed || params["label"] != "DingTalk HQ v2" {
		t.Fatalf("refused dynamic sign-in refusal = %q %v", code, params)
	}

	// 6. Removing the source immediately withdraws it without restart.
	if err := dyn.host.SyncSignInSources(nil, nil, nil); err != nil {
		t.Fatalf("SyncSignInSources clear = %v", err)
	}
	if got := readEntries("?tenant=branch"); len(got) != 0 {
		t.Fatalf("branch options after removal = %+v, want empty", got)
	}
	var pe *messages.ProductError
	if _, err := dyn.host.Accounts().SignIn("dingtalk_hq", "dt:100", accounts.Profile{Username: "alice_dt"}, strings.Repeat("a", 64)); !errors.As(err, &pe) || pe.Code() != messages.ErrorIdentitySourceConflict {
		t.Fatalf("SignIn on removed source = %v, want IDENTITY_SOURCE_CONFLICT", err)
	}

	// 7. Host.AccessAddress returns the configured platform access address.
	ctx := context.Background()
	if got, err := dyn.host.AccessAddress(ctx); err != nil || got != "" {
		t.Fatalf("initial AccessAddress = %q %v", got, err)
	}
	if err := e.Store().SetAccessAddress(ctx, "https://console.example.com", nil); err != nil {
		t.Fatal(err)
	}
	if got, err := dyn.host.AccessAddress(ctx); err != nil || got != "https://console.example.com" {
		t.Fatalf("configured AccessAddress = %q %v", got, err)
	}
}

func TestDynamicModuleCannotStealStaticModulesSource(t *testing.T) {
	staticMod := newFakeIdentity("staticid", "static_corp")
	dyn := newDynamicSSOModule("dynsso")
	// staticMod already provides features, so mount dyn without a second feature source.
	dynOnly := &dynamicSSOCoexistModule{dynamicSSOModule: dyn}
	e := testenv.NewOnDiskConfigured(t, func(cfg *app.Config) {
		cfg.Extensions = app.Extensions{Modules: []app.Module{staticMod, dynOnly}}
	})

	var pe *messages.ProductError
	err := dyn.host.SyncSignInSources([]string{"static_corp"}, []app.SignInEntry{{
		Source:       "static_corp",
		Label:        "Hijack",
		Start:        "/x/dynsso/static_corp/start",
		StartPattern: "/x/dynsso/{source}/start",
	}}, nil)
	if !errors.As(err, &pe) || pe.Code() != messages.ErrorIdentitySourceConflict {
		t.Fatalf("claiming static module's source = %v, want IDENTITY_SOURCE_CONFLICT", err)
	}

	// Clearing dynamic module leaves static module's sign-in entry intact.
	if err := dyn.host.SyncSignInSources(nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	status, _, body := get(t, http.DefaultClient, e.URL()+"/api/v1/auth/sign-in-options")
	if status != http.StatusOK || !strings.Contains(body, `"source":"static_corp"`) {
		t.Fatalf("options after dynamic clear = %d %s", status, body)
	}
}

type dynamicSSOCoexistModule struct{ *dynamicSSOModule }

func (m *dynamicSSOCoexistModule) Init(_ context.Context, h *app.Host) error {
	m.host = h
	h.EnableDynamicSignIn()
	h.DeclareFeatures(featuregate.Feature{Key: m.feature()})
	h.MountAPI(dynamicSSORoutes{m.dynamicSSOModule})
	return nil
}
