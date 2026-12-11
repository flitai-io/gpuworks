package apps

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// Apps calling apps (docs/how-to/run-apps.md "Calling another app"): an app
// reaches another instance's declared API through the platform, never
// directly. This file answers who an instance is to a call (caller or
// target), what a caller may address, and where a declared page opens; the
// forwarding itself is the web entry's (package appentry).

// AppsPathPrefix is where apps call apps below their node-local endpoint:
// ${GPUWORKS_APPS_URL} is http://127.0.0.1:<gateway port>/apps.
const AppsPathPrefix = "/apps"

// OpenPathPrefix starts the console's address that opens an instance's
// page: /apps/open/<instance name>[/<page key>]?<params>.
const OpenPathPrefix = "/apps/open/"

// CallParty is an instance as a call sees it, as caller or as target: the
// entry facts (node, web port, generation, mode, running), its app, its
// state, and what its resident service declares.
type CallParty struct {
	EntryTarget
	App   string
	State string
	// Calls says the instance may call other apps; Gateway that it may use
	// the model gateway; Platform that it may manage its own job runs
	// through the platform API: each declared and granted. Ungranted are
	// the risky capabilities it declares and was not granted, so a refusal
	// can say a grant is missing rather than a declaration.
	Calls     bool
	Gateway   bool
	Platform  bool
	Ungranted []string
	// APIs are the APIs it offers; empty for none.
	APIs []appspec.API
	// PlatformModels says it may register models through the platform API
	// (declared on the service and granted). RunID is set when the party
	// is a job run's endpoint (RunParty): the run's tokens admit it, and
	// what it may do is what the job declares (Declares*: the job's own
	// declarations, so a refusal can tell a missing declaration from a
	// missing grant).
	PlatformModels bool
	// PlatformWorkspaces says it may manage its own workspaces through
	// the platform API (declared and granted).
	PlatformWorkspaces bool
	// PlatformInference are the members of the built-in inference side
	// (appspec.PlatformDeployments, PlatformBenchmarks, PlatformRead) it
	// declares and was granted (ADR 0151).
	PlatformInference []string
	RunID             string
	DeclaresGateway   bool
	DeclaresCalls     bool
	DeclaresPlatform  []string
}

// BasePath is the path the instance's web interface is served below:
// /app/<name> in entry mode path, / otherwise (${GPUWORKS_BASE_PATH}).
func (c CallParty) BasePath() string { return BasePath(c.Mode, c.Name) }

// API is the declared API covering path, a clean decoded absolute path.
func (c CallParty) API(path string) (appspec.API, bool) {
	svc := appspec.Service{APIs: c.APIs}
	if a, ok := svc.APIFor(path); ok {
		return *a, true
	}
	return appspec.API{}, false
}

// callCache keeps the call lookups by instance name and ID, each valid
// until the app topic moves on, as the entry lookups are.
type callCache struct {
	mu   sync.Mutex
	byID map[string]cachedParty
	byNm map[string]cachedParty
}

type cachedParty struct {
	party      CallParty
	generation uint64
}

func (c *callCache) get(id, name string, generation uint64) (CallParty, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	got, ok := c.byNm[name]
	if id != "" {
		got, ok = c.byID[id]
	}
	if !ok || got.generation != generation {
		return CallParty{}, false
	}
	return got.party, true
}

func (c *callCache) put(id, name string, party CallParty, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byID == nil || len(c.byID)+len(c.byNm) >= entryCacheMax {
		c.byID, c.byNm = map[string]cachedParty{}, map[string]cachedParty{}
	}
	entry := cachedParty{party: party, generation: generation}
	if id != "" {
		c.byID[id] = entry
	} else {
		c.byNm[name] = entry
	}
}

// CallPartyByName resolves the instance named name for a call. Cheap enough
// for every call: answered from memory until any app or instance changes,
// a miss included.
func (s *Service) CallPartyByName(name string) (CallParty, bool) {
	if !ValidInstanceName(name) {
		return CallParty{}, false
	}
	return s.callParty("", name, func() (approw.Instance, error) { return s.store.AppInstanceByName(name) })
}

// CallPartyByID resolves instance id, the caller a gateway stream names, as
// CallPartyByName does.
func (s *Service) CallPartyByID(id string) (CallParty, bool) {
	if !proto.ValidAppID(id) {
		return CallParty{}, false
	}
	return s.callParty(id, "", func() (approw.Instance, error) { return s.store.AppInstanceByID(id) })
}

func (s *Service) callParty(id, name string, read func() (approw.Instance, error)) (CallParty, bool) {
	var generation uint64
	if s.bus != nil {
		generation = s.bus.Generation(approw.Topic)
	}
	if party, ok := s.calls.get(id, name, generation); ok {
		return party, party.ID != ""
	}
	party, err := s.readParty(read)
	if err != nil && !errors.Is(err, approw.ErrNotFound) {
		s.log.Warn("app call lookup failed", "id", id, "name", name, "err", err)
		return CallParty{}, false
	}
	s.calls.put(id, name, party, generation)
	return party, party.ID != ""
}

func (s *Service) readParty(read func() (approw.Instance, error)) (CallParty, error) {
	inst, err := read()
	if err != nil {
		return CallParty{}, err
	}
	app, spec, err := s.ofInstance(inst)
	if err != nil {
		return CallParty{}, err
	}
	node, err := s.store.AppNodeByID(inst.NodeID)
	if err != nil {
		return CallParty{}, err
	}
	party := CallParty{
		EntryTarget: EntryTarget{
			ID: inst.ID, Name: inst.Name, NodeUUID: node.UUID, WebPort: inst.WebPort, Generation: inst.Generation,
			Mode:    EntryMode(app, spec),
			Running: inst.Desired == approw.DesiredRunning && inst.State == proto.AppRunning,
		},
		App: inst.App, State: inst.State,
	}
	party.Ungranted = ungranted(app, spec)
	party.Gateway = allowed(app, spec, appspec.CapGateway)
	if res := spec.Resident(); res != nil {
		// What the resident service declares: a job's declarations are its
		// runs' (RunParty).
		party.Calls = res.Calls && app.Granted(appspec.CapCalls)
		party.Platform = res.PlatformJobs() && app.Granted(appspec.CapPlatformJobs)
		party.PlatformModels = res.PlatformModels() && app.Granted(appspec.CapPlatformModels)
		party.PlatformWorkspaces = res.PlatformWorkspaces() && app.Granted(appspec.CapPlatformWorkspaces)
		party.PlatformInference = inferenceMembers(res, app.Granted)
		party.DeclaresGateway, party.DeclaresCalls = res.Gateway, res.Calls
		party.DeclaresPlatform = append([]string(nil), res.Platform...)
		if res.Web != nil {
			party.APIs = append([]appspec.API(nil), res.APIs...)
		}
	}
	return party, nil
}

// callToken is the token inst calls other apps with: derived from its ID
// and generation, so a new generation (restart, start, new content, key
// reset) has a new token and the old one stops working.
func (s *Service) callToken(inst approw.Instance) string {
	if s.callTokens == nil {
		return ""
	}
	return s.callTokens(inst.ID, inst.Generation)
}

// platformToken is the token inst reaches the platform API with, derived
// as its apps token is under a label of its own.
func (s *Service) platformToken(inst approw.Instance) string {
	if s.platformTokens == nil {
		return ""
	}
	return s.platformTokens(inst.ID, inst.Generation)
}

// directoryMax bounds the instances discovery lists.
const directoryMax = 1000

// directoryMinAge is how long a built directory is served after the apps
// changed before it is built again: discovery reads every instance, so a
// fleet whose instance states churn rebuilds it at most this often.
const directoryMinAge = 2 * time.Second

// directoryCache keeps the directory built for one generation of the app
// topic.
type directoryCache struct {
	mu         sync.Mutex
	built      bool
	generation uint64
	at         time.Time
	entries    []dto.AppDirectoryEntry
}

// Directory is what an app may address: the instances whose app offers an
// API or a page, by name, at most directoryMax, with their state, APIs and
// pages and the console addresses that open them. It is read once per
// change of the apps (no more often than directoryMinAge), not per call.
func (s *Service) Directory(ctx context.Context) ([]dto.AppDirectoryEntry, error) {
	var generation uint64
	if s.bus != nil {
		generation = s.bus.Generation(approw.Topic)
	}
	now := time.Now()
	d := &s.directory
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.built && (d.generation == generation || now.Sub(d.at) < directoryMinAge) {
		return d.entries, nil
	}
	rows, err := s.store.ListAppInstances()
	if err != nil {
		return nil, err
	}
	entries := make([]dto.AppDirectoryEntry, 0, min(len(rows), directoryMax))
	for _, row := range rows {
		if len(entries) == directoryMax {
			break
		}
		_, spec, err := s.ofInstance(row)
		if err != nil {
			continue
		}
		res := spec.Resident()
		if res == nil || res.Web == nil || (len(res.APIs) == 0 && len(res.Web.Pages) == 0) {
			continue
		}
		entry := dto.AppDirectoryEntry{
			Name: row.Name, App: row.App, State: row.State, Running: row.Desired == approw.DesiredRunning && row.State == proto.AppRunning,
			APIs: []dto.AppDirectoryAPI{}, Pages: []dto.AppDirectoryPage{}, OpenURL: OpenPath(row.Name, ""),
		}
		for _, a := range res.APIs {
			entry.APIs = append(entry.APIs, dto.AppDirectoryAPI{Name: a.Name, Path: a.Path, Methods: a.AllowedMethods(),
				Title: text(a.Title), Description: text(a.Description)})
		}
		for _, p := range res.Web.Pages {
			params := make([]string, 0, len(p.Params))
			for _, prm := range p.Params {
				params = append(params, prm.Name)
			}
			entry.Pages = append(entry.Pages, dto.AppDirectoryPage{Key: p.Key, Title: text(p.Title), Params: params, OpenURL: OpenPath(row.Name, p.Key)})
		}
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	d.built, d.generation, d.at, d.entries = true, generation, now, entries
	return entries, nil
}

// OpenPath is the console address that opens instance name's page key (its
// default view when key is ""): /apps/open/<name>[/<key>]. The page's
// parameters go in its query.
func OpenPath(name, key string) string {
	out := OpenPathPrefix + url.PathEscape(name)
	if key != "" {
		out += "/" + url.PathEscape(key)
	}
	return out
}

// Errors of opening a page (messages.ErrorAppPage*, ErrorAppInstanceNameUnknown).
func instanceNameUnknown(name string) error {
	return messages.NewProductError(messages.ErrorAppInstanceNameUnknown, "no app instance is named "+name, map[string]any{"name": name})
}

// OpenPage resolves where the console opens page key of the instance named
// name with params: the page's path and its checked query below the
// instance's entry. key "" opens the instance's default view with no
// parameters. A page the app does not declare is APP_PAGE_NOT_FOUND;
// parameters that do not fit it are APP_PAGE_PARAMS_INVALID with every
// problem.
func (s *Service) OpenPage(ctx context.Context, name, key string, params map[string]string) (dto.AppPageOpen, []dto.AppProblem, error) {
	if !ValidInstanceName(name) {
		return dto.AppPageOpen{}, nil, instanceNameUnknown(name)
	}
	row, err := s.store.AppInstanceByName(name)
	if errors.Is(err, approw.ErrNotFound) {
		return dto.AppPageOpen{}, nil, instanceNameUnknown(name)
	}
	if err != nil {
		return dto.AppPageOpen{}, nil, err
	}
	title, mode, labelSpec := s.appLabel(row.App)
	out := dto.AppPageOpen{Instance: s.instanceDTO(row, title, mode, labelSpec, &names{store: s.store}), Page: key, Title: title, Path: "/"}
	_, spec, err := s.ofInstance(row)
	var web *appspec.Web
	if err == nil && spec.Resident() != nil {
		web = spec.Resident().Web
	}
	if key == "" {
		if len(params) > 0 {
			problems := make([]appspec.Problem, 0, len(params))
			for name := range params {
				problems = append(problems, appspec.Problem{Path: "params." + name, Code: appspec.CodeParamUnknown,
					Params: map[string]string{"param": name}, Message: "the default view takes no parameter " + name})
			}
			sort.Slice(problems, func(i, j int) bool { return problems[i].Path < problems[j].Path })
			return out, problemsDTO(problems), pageParamsInvalid(len(problems))
		}
		if web != nil && len(web.Views) > 0 {
			out.Path = web.Views[0].Path
		}
		return out, nil, nil
	}
	page, ok := web.Page(key)
	if !ok {
		return out, nil, messages.NewProductError(messages.ErrorAppPageNotFound, "instance "+name+" has no page "+key,
			map[string]any{"name": name, "page": key})
	}
	query, problems := page.Query(params)
	if len(problems) > 0 {
		return out, problemsDTO(problems), pageParamsInvalid(len(problems))
	}
	out.Title, out.Path, out.Query = text(page.Title), page.Path, query
	return out, nil, nil
}

func pageParamsInvalid(count int) error {
	return messages.NewProductError(messages.ErrorAppPageParamsInvalid, "the page's parameters have problems", map[string]any{"count": count})
}

// inferenceMembers are the members of the built-in inference side svc
// declares and granted says were granted.
func inferenceMembers(svc *appspec.Service, granted func(string) bool) []string {
	var out []string
	for _, member := range []string{appspec.PlatformDeployments, appspec.PlatformBenchmarks, appspec.PlatformRead} {
		if svc.UsesPlatform(member) && granted(appspec.PlatformCapability(member)) {
			out = append(out, member)
		}
	}
	return out
}
