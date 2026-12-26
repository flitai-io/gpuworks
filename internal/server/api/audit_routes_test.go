package api

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/batch"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

// The route coverage of audit events (ADR 0104 decisions 2 and 4). Every write
// route is in exactly one of three places: auditCases, where a request that
// succeeds must leave one event; auditExemptRoutes, the closed list of routes
// that leave none (audit_exempt.go); and auditRoutesPending, the routes that do
// not record yet. An action is not needed: a route on routesWithoutAction is
// here too.

// auditSentinel is in the query and the headers of every request, and in the
// body where the route takes free text. No column of an event may hold it.
const auditSentinel = "sentinel-7f3a9c"

// auditCase makes one write succeed.
type auditCase struct {
	// storage names what the case covers of a route that stores in several
	// places; for the settings route it begins with the key.
	storage string
	deps    func(*Deps)
	depsT   func(*testing.T, *Deps)
	// afterEffect: the write takes effect outside the main database, so its
	// event is appended afterwards and cannot take the write back.
	afterEffect bool
	// action is what the event names on a route without an entry in
	// auditRouteNames or an action of ADR 0101.
	action string
	// signIn is set for a sign-in: nobody is signed in when it is sent.
	signIn *auditSignInCase
	// contentType overrides the default "application/json" Content-Type header.
	contentType string
	// apiKey authenticates the request with an API key instead of a session
	// (the /v1 batch and file routes, ADR 0104 decision 4).
	apiKey func(t *testing.T, rig *tokenRig) auditAPIKey
	// enrollment is set for cluster enrollment routes: authenticated by an
	// enrollment token, naming the cluster as actor.
	enrollment string
	// send overrides the default httptest.ResponseRecorder dispatch (e.g. for
	// WebSocket upgrades) and returns the response and the client address the
	// server saw.
	send func(t *testing.T, run auditCaseRun) (*httptest.ResponseRecorder, string)
	// noQuery omits the query sentinel for routes whose contract forbids any
	// query string; the header sentinels are still sent.
	noQuery bool
	// customize adjusts the request headers (e.g. multipart Content-Type,
	// Idempotency-Key, If-Match) before the request is dispatched.
	customize func(*http.Request)
	// request prepares what the write needs, and returns its path and body
	// and the object the event must name. It may sign the rig in as someone
	// else.
	request func(t *testing.T, rig *tokenRig) (path, body string, object auditCaseObject)
	// objectID reads the created object's id from the answer, when the server
	// generated it (such as an API key's prefix).
	objectID func(*testing.T, *httptest.ResponseRecorder) string
	// objectFrom reads the created object's id and name from the answer, when
	// the server generated both.
	objectFrom func(*testing.T, *httptest.ResponseRecorder, *auditCaseObject)
	// customRouter serves the request on an alternate router (such as
	// ClusterEnrollmentRouter) instead of the core router.
	customRouter func(*testing.T, *tokenRig) http.Handler
	// tls sets a completed TLS handshake on the request.
	tls bool
	// prepareReq adjusts the built request (for example replacing the bearer
	// credential) and returns any expected event column overrides.
	prepareReq func(*testing.T, *tokenRig, *http.Request) map[string]string
	// also are the objects of the further events the write leaves, in their
	// order. They differ from the first event in nothing else.
	also []auditCaseObject
	// alsoIDs resolves dynamically generated IDs for the corresponding entries
	// of also after the request succeeds.
	alsoIDs func(t *testing.T, st *store.Store, rec *httptest.ResponseRecorder) []string
}

type auditAPIKey struct {
	fullKey, prefix string
	userID          uint
	username        string
}

// auditSignInCase is what differs for a sign-in. Its actor is the account that
// is the object, and its credential the session it opens.
type auditSignInCase struct {
	cookie string // sent with it
	// noSession: the answer is right and opens no session.
	noSession bool
	// done reports whether the answer is that of a success; nil is any 2xx.
	done func(*httptest.ResponseRecorder) bool
	// before are the tables that an earlier transaction of the request writes
	// and that stay written when the event cannot be stored.
	before []string
}

func (c auditCase) succeeded(rec *httptest.ResponseRecorder) bool {
	if c.signIn != nil && c.signIn.done != nil {
		return c.signIn.done(rec)
	}
	if c.send != nil && rec.Code == http.StatusSwitchingProtocols {
		return true
	}
	return rec.Code >= 200 && rec.Code <= 299
}

// auditCaseObject is the object of an event. A zero tenant is the default one.
type auditCaseObject struct {
	kind, id, name string
	tenant         store.TenantID
}

// auditRouteSources is every route a coverage list may name, as "METHOD
// pattern": those of the core router, of the /v1 batch handler and of the
// cluster enrollment router.
func auditRouteSources(t *testing.T) []string {
	t.Helper()
	d := Deps{}
	withEveryCoreMount(&d)
	routes := slices.Clone(batch.V1Routes)
	for _, h := range []http.Handler{Router(d), newMembershipRig(t, &fakeMembership{}).h} {
		for _, route := range inventoryRoutes(t, h) {
			routes = append(routes, route[0]+" "+route[1])
		}
	}
	return routes
}

// auditSubjects are the routes of sources that must be on a list: the writes
// and the reads that are audited.
func auditSubjects(sources, reads []string) []string {
	var out []string
	for _, route := range sources {
		method, _, _ := strings.Cut(route, " ")
		switch method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			if !slices.Contains(reads, route) {
				continue
			}
		}
		out = append(out, route)
	}
	return out
}

// auditListProblems is what is wrong with the lists: a route on none or on
// several, and an entry that names no route.
func auditListProblems(routes []string, lists map[string][]string) []string {
	on, used := map[string][]string{}, map[string]bool{}
	for list, entries := range lists {
		for _, entry := range entries {
			on[entry] = append(on[entry], list)
		}
	}
	var problems []string
	for _, route := range routes {
		_, pattern, _ := strings.Cut(route, " ")
		mount := "* " + pattern
		used[route], used[mount] = true, true
		switch lists := append(slices.Clone(on[route]), on[mount]...); len(lists) {
		case 0:
			problems = append(problems, route+" is on no list: give it a case in auditCases that shows its event")
		case 1:
		default:
			sort.Strings(lists)
			problems = append(problems, route+" is listed more than once: "+strings.Join(lists, ", "))
		}
	}
	for entry, lists := range on {
		if !used[entry] {
			problems = append(problems, strings.Join(lists, ", ")+" names "+entry+", which is not a write route")
		}
	}
	sort.Strings(problems)
	return problems
}

// Every write route leaves exactly one ok event when it succeeds, naming its
// action, the object, the caller, the caller's address and credential, and
// nothing of the request's body, query or headers, and changes nothing when
// that event cannot be stored; or it is on the closed list of exemptions; or it
// is still pending.
//
//	go test -tags tenantguard ./internal/server/api -run TestEveryWriteRouteAppendsAuditEvent
func TestEveryWriteRouteAppendsAuditEvent(t *testing.T) {
	sources := auditRouteSources(t)
	reads := slices.Concat(auditedReads, auditedGets)
	for _, route := range reads {
		if !slices.Contains(sources, route) {
			t.Errorf("%s is audited, but is not a route", route)
		}
	}
	var covered, exempt []string
	for route := range auditCases {
		covered = append(covered, route)
	}
	for route := range auditExemptRoutes {
		exempt = append(exempt, route)
	}
	for _, problem := range auditListProblems(auditSubjects(sources, reads), map[string][]string{
		"auditCases": covered, "auditExemptRoutes": exempt, "auditRoutesPending": auditRoutesPending,
	}) {
		t.Error(problem)
	}
	for _, problem := range auditSettingProblems(auditCases[auditSettingsRoute]) {
		t.Error(problem)
	}
	sort.Strings(covered)
	for _, route := range covered {
		if len(auditCases[route]) == 0 {
			t.Errorf("%s has an entry in auditCases without a case", route)
		}
		for _, c := range auditCases[route] {
			t.Run(strings.TrimSpace(route+" "+c.storage), func(t *testing.T) {
				for _, problem := range append(auditCaseProblems(t, route, c, nil), auditRollbackProblems(t, route, c)...) {
					t.Error(problem)
				}
			})
		}
	}
}

// auditCaseRun is one case on a store of its own that keeps its events in the
// main database.
type auditCaseRun struct {
	st        *store.Store
	rig       *tokenRig
	h         http.Handler
	object    auditCaseObject
	apiKey    *auditAPIKey
	req       *http.Request
	wantActor map[string]string
}

// auditCaseRuns numbers the stores, so that each run of a test has its own.
var auditCaseRuns atomic.Int64

// newAuditCaseRun prepares the request of c, which send sends.
func newAuditCaseRun(t *testing.T, route string, c auditCase) auditCaseRun {
	t.Helper()
	st, err := store.OpenWith(memdb.DSN(t, fmt.Sprintf("audit%d", auditCaseRuns.Add(1))), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	_ = captureLog(t)
	return newAuditCaseRunOn(t, st, route, c)
}

// newAuditCaseRunOn is newAuditCaseRun over a store the test opened.
func newAuditCaseRunOn(t *testing.T, st *store.Store, route string, c auditCase) auditCaseRun {
	t.Helper()
	var with []func(*Deps)
	if c.deps != nil {
		with = append(with, c.deps)
	}
	if c.depsT != nil {
		with = append(with, func(d *Deps) { c.depsT(t, d) })
	}
	rig := newTokenRigOn(t, st, with...)
	var h http.Handler
	if c.customRouter != nil {
		h = c.customRouter(t, rig)
	}
	path, body, object := c.request(t, rig)
	if h == nil {
		h = rig.h
	}
	var key *auditAPIKey
	if c.apiKey != nil {
		k := c.apiKey(t, rig)
		key = &k
	}
	method, _, _ := strings.Cut(route, " ")
	target := path
	if !c.noQuery {
		query := "?"
		if strings.Contains(path, "?") {
			query = "&"
		}
		target = path + query + "audit_sentinel=" + auditSentinel
	}
	contentType := "application/json"
	if c.contentType != "" {
		contentType = c.contentType
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if c.tls {
		req.TLS = &tls.ConnectionState{HandshakeComplete: true}
	}
	for name, value := range map[string]string{
		"Authorization": "Bearer " + rig.session, "Content-Type": contentType,
		"X-Audit-Sentinel": auditSentinel, "User-Agent": auditSentinel, "X-Forwarded-For": auditSentinel,
	} {
		req.Header.Set(name, value)
	}
	if key != nil {
		req.Header.Set("Authorization", "Bearer "+key.fullKey)
	}
	if c.customize != nil {
		c.customize(req)
	}
	if c.signIn != nil {
		req.Header.Del("Authorization")
		req.Header.Set("Cookie", c.signIn.cookie)
	}
	if c.enrollment != "" {
		req.Header.Del("Authorization")
	}
	var wantActor map[string]string
	if c.prepareReq != nil {
		wantActor = c.prepareReq(t, rig, req)
	}
	return auditCaseRun{st: st, rig: rig, h: h, object: object, apiKey: key, req: req, wantActor: wantActor}
}

func (r auditCaseRun) send() *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, r.req)
	return rec
}

func (r auditCaseRun) dispatch(t *testing.T, c auditCase) (*httptest.ResponseRecorder, string) {
	if c.send != nil {
		return c.send(t, r)
	}
	return r.send(), ""
}

// auditRollbackProblems is what is wrong when the event of c cannot be stored:
// the write must fail and leave the database as it was. A write that took
// effect elsewhere stands, and its event is counted as lost.
//
// Known limit: an event that commits on its own before the write is not seen.
func auditRollbackProblems(t *testing.T, route string, c auditCase) []string {
	t.Helper()
	run := newAuditCaseRun(t, route, c)
	if err := run.st.DB().Exec(`CREATE TRIGGER fail_events AFTER INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'injected'); END`).Error; err != nil {
		t.Fatal(err)
	}
	before := auditedTables(t, run.st)
	rec, _ := run.dispatch(t, c)
	succeeded := c.succeeded(rec)
	var problems []string
	if c.afterEffect {
		counters, _ := run.st.AuditCounters()
		if !succeeded || counters.Dropped[store.AuditDropFailed] != 1 {
			problems = append(problems, fmt.Sprintf("a write that took effect lost its event: %d %s, %v dropped, want it to stand and one counted", rec.Code, rec.Body, counters.Dropped))
		}
	} else if succeeded {
		problems = append(problems, fmt.Sprintf("the write succeeded without its event: %d", rec.Code))
	}
	for table, rows := range auditedTables(t, run.st) {
		if rows != before[table] && (c.signIn == nil || !slices.Contains(c.signIn.before, table)) {
			problems = append(problems, table+" changed although the event was not stored")
		}
	}
	return problems
}

// auditedTables are the rows of every table but the sessions, which each
// request renews.
func auditedTables(t *testing.T, st *store.Store) map[string]string {
	t.Helper()
	var names []string
	if err := st.DB().Raw(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT IN ('management_sessions', 'sqlite_sequence')`).Scan(&names).Error; err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, name := range names {
		var rows []map[string]any
		if err := st.DB().Table(name).Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		out[name] = fmt.Sprint(rows)
	}
	return out
}

// auditCaseProblems runs c against route, and is what is wrong with the events
// it left. change, when set, alters the store first.
func auditCaseProblems(t *testing.T, route string, c auditCase, change func(*store.Store)) []string {
	t.Helper()
	run := newAuditCaseRun(t, route, c)
	st, rig, object := run.st, run.rig, run.object
	if change != nil {
		change(st)
	}
	had, missed := len(auditRows(t, st)), unreported(st)
	rec, clientAddr := run.dispatch(t, c)
	if !c.succeeded(rec) {
		return []string{fmt.Sprintf("the write did not succeed: %d %s", rec.Code, rec.Body)}
	}
	if c.objectID != nil {
		object.id = c.objectID(t, rec)
	}
	if c.objectFrom != nil {
		c.objectFrom(t, rec, &object)
	}

	claims, err := rig.signer.Verify(rig.session)
	if err != nil {
		t.Fatal(err)
	}
	if object.tenant == 0 {
		object.tenant = store.DefaultTenantID
	}
	method, pattern, _ := strings.Cut(route, " ")
	action := c.action
	if action == "" {
		action = auditRouteAction(method, pattern)
	}
	want := map[string]string{
		"tenant_id": fmt.Sprint(object.tenant), "actor_kind": store.AuditActorSession,
		"actor_user_id": fmt.Sprint(claims.UserID), "actor_name": claims.Username,
		"action": action, "object_kind": object.kind, "object_id": object.id, "object_name": object.name,
		"result": store.AuditResultOK, "code": "", "on_behalf_of": "", "client_addr": "192.0.2.1", "peer_addr": "",
		"credential_ref": auth.SessionRef(claims.SessionID),
	}
	if clientAddr != "" {
		want["client_addr"] = clientAddr
	}
	if c.signIn != nil {
		want["actor_user_id"], want["actor_name"], want["credential_ref"] = object.id, object.name, ""
		if !c.signIn.noSession {
			want["credential_ref"] = auth.SessionRef(store.HashToken(sessionOf(t, rec).Value))
		}
	}
	if run.apiKey != nil {
		want["actor_kind"] = store.AuditActorAPIKey
		want["actor_user_id"] = fmt.Sprint(run.apiKey.userID)
		want["actor_name"] = run.apiKey.username
		want["credential_ref"] = run.apiKey.prefix
	}
	if c.enrollment != "" {
		want["actor_kind"], want["actor_user_id"], want["actor_name"], want["credential_ref"] = store.AuditActorEnrollmentToken, "", c.enrollment, ""
	}
	maps.Copy(want, run.wantActor)
	also := slices.Clone(c.also)
	if c.alsoIDs != nil {
		ids := c.alsoIDs(t, st, rec)
		for i := 0; i < len(also) && i < len(ids); i++ {
			also[i].id = ids[i]
		}
	}
	rows := auditRows(t, st)[had:]
	var problems []string
	if len(rows) == 1+len(also) {
		for i, object := range also {
			other := maps.Clone(want)
			tenant := object.tenant
			if tenant == 0 {
				tenant = store.DefaultTenantID
			}
			other["tenant_id"], other["object_kind"], other["object_id"], other["object_name"] = fmt.Sprint(tenant), object.kind, object.id, object.name
			problems = append(problems, auditEventProblems(rows[i+1:i+2], other)...)
		}
		rows = rows[:1]
	}
	problems = append(problems, auditEventProblems(rows, want)...)
	if n := unreported(st) - missed; n != 0 {
		problems = append(problems, fmt.Sprintf("the request was counted as unreported %d times", n))
	}
	return problems
}

// auditRouteAction is the action the event of a covered route names.
func auditRouteAction(method, pattern string) string {
	if name := auditRouteNames[method+" "+pattern]; name != "" {
		return name
	}
	act, _ := coreRouteAction(method, pattern)
	return act.Name() // no event has an empty action, so a case without one fails
}

// auditRows are the stored events, oldest first, each column as text. NULL is
// empty; a BLOB is its bytes and their hexadecimal form.
func auditRows(t *testing.T, st *store.Store) []map[string]string {
	t.Helper()
	var raw []map[string]any
	if err := st.DB().Table("audit_events").Order("id").Find(&raw).Error; err != nil {
		t.Fatal(err)
	}
	rows := make([]map[string]string, 0, len(raw))
	for _, columns := range raw {
		row := map[string]string{}
		for name, value := range columns {
			switch v := value.(type) {
			case nil:
				row[name] = ""
			case []byte:
				row[name] = string(v) + hex.EncodeToString(v)
			default:
				row[name] = fmt.Sprint(v)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// auditEventProblems is what is wrong with the events one write left, which
// must be a single one with the columns of want.
func auditEventProblems(rows []map[string]string, want map[string]string) []string {
	var problems []string
	if len(rows) != 1 {
		problems = append(problems, fmt.Sprintf("the write left %d events, want 1: %v", len(rows), rows))
	}
	for _, row := range rows {
		for column, value := range want {
			if got, ok := row[column]; !ok || got != value {
				problems = append(problems, fmt.Sprintf("%s = %q, want %q", column, got, value))
			}
		}
		if row["request_id"] == "" {
			problems = append(problems, "the event has no request id")
		}
		for column, value := range row {
			if strings.Contains(value, auditSentinel) || strings.Contains(value, hex.EncodeToString([]byte(auditSentinel))) {
				problems = append(problems, fmt.Sprintf("%s holds a part of the request: %q", column, value))
			}
		}
	}
	sort.Strings(problems)
	return problems
}

// expectProblem fails unless one of problems contains want.
func expectProblem(t *testing.T, problems []string, want string) {
	t.Helper()
	if !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, want) }) {
		t.Errorf("problems = %q, want one with %q", problems, want)
	}
}

// The coverage test fails what it is there to find.
func TestAuditCoverageFailsAGap(t *testing.T) {
	routes := []string{"POST /things", "PUT /things/{id}", "DELETE /mount/*", "POST /mount/*"}
	good := map[string][]string{"cases": {"POST /things"}, "exempt": {"* /mount/*"}, "pending": {"PUT /things/{id}"}}
	if problems := auditListProblems(routes, good); len(problems) != 0 {
		t.Errorf("complete lists have problems: %q", problems)
	}
	for name, c := range map[string]struct {
		pending []string
		want    string
	}{
		"on no list":          {nil, "PUT /things/{id} is on no list"},
		"on two lists":        {[]string{"PUT /things/{id}", "POST /things"}, "POST /things is listed more than once: cases, pending"},
		"twice on one":        {[]string{"PUT /things/{id}", "PUT /things/{id}"}, "PUT /things/{id} is listed more than once: pending, pending"},
		"a mount and a route": {[]string{"PUT /things/{id}", "POST /mount/*"}, "POST /mount/* is listed more than once: exempt, pending"},
		"stale":               {[]string{"PUT /things/{id}", "POST /gone"}, "pending names POST /gone, which is not a write route"},
	} {
		t.Run(name, func(t *testing.T) {
			lists := map[string][]string{"cases": good["cases"], "exempt": good["exempt"], "pending": c.pending}
			problems := auditListProblems(routes, lists)
			expectProblem(t, problems, c.want)
			if len(problems) != 1 {
				t.Errorf("problems = %q, want only that one", problems)
			}
		})
	}
	if got := auditSubjects([]string{"GET /a", "HEAD /a", "OPTIONS /a", "GET /b", "QUERY /a", "CONNECT /a"}, []string{"GET /b"}); !slices.Equal(got, []string{"GET /b", "QUERY /a", "CONNECT /a"}) {
		t.Errorf("the routes that need a list = %q", got)
	}

	// A covered route whose event is no longer stored.
	const route = "POST /api/v1/priority-classes"
	for name, c := range map[string]struct{ trigger, want string }{
		"no event": {`CREATE TRIGGER lose_events BEFORE INSERT ON audit_events BEGIN SELECT RAISE(IGNORE); END`, ""},
		"another object": {`CREATE TRIGGER change_events AFTER INSERT ON audit_events BEGIN
			UPDATE audit_events SET object_id = 'other' WHERE id = NEW.id; END`, `object_id = "other", want`},
		"part of the request": {`CREATE TRIGGER leak_events AFTER INSERT ON audit_events BEGIN
			UPDATE audit_events SET on_behalf_of = '` + auditSentinel + `' WHERE id = NEW.id; END`, "on_behalf_of holds a part of the request"},
	} {
		t.Run(name, func(t *testing.T) {
			problems := auditCaseProblems(t, route, auditCases[route][0], func(st *store.Store) {
				if err := st.DB().Exec(c.trigger).Error; err != nil {
					t.Fatal(err)
				}
			})
			if len(problems) == 0 {
				t.Fatal("the case passed")
			}
			expectProblem(t, problems, c.want)
		})
	}
	// A route that succeeds and says nothing, as one whose event is forgotten.
	expectProblem(t, auditCaseProblems(t, "POST /api/v1/nodes", auditCase{
		customRouter: func(_ *testing.T, _ *tokenRig) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
		},
		request: func(*testing.T, *tokenRig) (string, string, auditCaseObject) {
			return "/api/v1/nodes", `{"name":"node-a","server_url":"https://127.0.0.1:8080"}`, auditCaseObject{}
		},
	}, nil), "left 0 events")
	expectProblem(t, auditEventProblems([]map[string]string{{"request_id": "a"}, {"request_id": "b"}}, nil), "left 2 events")

	// A write that commits before its event, and one that calls itself done
	// although the event did not take part.
	apart := auditCases[auditSettingsRoute][0]
	apart.deps, apart.request = func(d *Deps) {
		d.Server = policyServer{ServerSettings: StaticServerSettings{}, st: d.Store, save: func(ctx context.Context, st *store.Store, by store.Audit, key store.SettingKey, value string) error {
			if err := st.SetSetting(key, value); err != nil {
				return err
			}
			return saveInFile(ctx, st, by, key, value)
		}}
	}, settingCase("session_policy", "", nil, `{"idle_timeout":"45m","max_lifetime":"48h"}`).request
	problems := auditRollbackProblems(t, auditSettingsRoute, apart)
	expectProblem(t, problems, "succeeded without its event")
	expectProblem(t, problems, "settings changed although the event was not stored")
	covered := auditCases[route][0]
	covered.afterEffect = true
	expectProblem(t, auditRollbackProblems(t, route, covered), "a write that took effect lost its event")

	// A key of the settings route that is stored apart, without a case.
	settings := auditCases[auditSettingsRoute]
	expectProblem(t, auditSettingProblems(slices.DeleteFunc(slices.Clone(settings), func(c auditCase) bool {
		return strings.HasPrefix(c.storage, "session_policy ")
	})), "session_policy")
}
