package apps

import (
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

func text(t appspec.Text) dto.AppText { return dto.AppText{EN: t.EN, ZH: t.ZH} }

func problemsDTO(problems []appspec.Problem) []dto.AppProblem {
	out := make([]dto.AppProblem, 0, len(problems))
	for _, p := range problems {
		params := p.Params
		if params == nil {
			params = map[string]string{}
		}
		out = append(out, dto.AppProblem{Path: p.Path, Line: p.Line, Column: p.Column, Code: p.Code, Params: params, Message: p.Message})
	}
	return out
}

// catalogDTO is an installed app as the catalog lists it; every list is []
// (never null) on the wire.
func catalogDTO(app approw.App, spec *appspec.Spec, instances int) dto.AppCatalogEntry {
	out := dto.AppCatalogEntry{
		Name: app.Name, Title: text(spec.Title), Description: text(spec.Description),
		Source: app.Source, Capabilities: capabilitiesDTO(spec, app.Granted),
		Trusted: allowed(app, spec, appspec.CapConsoleOrigin), EntryMode: EntryMode(app, spec),
		Views: []dto.AppWebView{}, Jobs: []dto.AppJob{}, APIs: apisDTO(nil), Pages: pagesDTO(nil), Instances: instances,
		Version: app.Version, Origin: app.Origin, Repository: app.Repository,
		CreatedAt: app.CreatedAt, UpdatedAt: app.UpdatedAt,
	}
	if res := spec.Resident(); res != nil {
		out.Resident, out.Gateway, out.Sandbox, out.Calls = true, res.Gateway, res.Sandbox, res.Calls
		out.APIs = apisDTO(res.APIs)
		if res.Web != nil {
			for _, v := range res.Web.Views {
				out.Views = append(out.Views, dto.AppWebView{Key: v.Key, Path: v.Path, Label: text(v.Label)})
			}
			out.Pages = pagesDTO(res.Web.Pages)
		}
	}
	if spec.Data != nil {
		out.Data = &dto.AppCatalogData{Prefer: spec.Data.Prefer, AllowLocal: allowsLocal(spec)}
	}
	for _, job := range spec.Jobs() {
		out.Jobs = append(out.Jobs, jobDTO(job))
	}
	return out
}

func jobDTO(svc *appspec.Service) dto.AppJob {
	j := svc.Job
	out := dto.AppJob{Name: svc.Name, Title: text(j.Title), Description: text(j.Description), GPUs: j.GPUs.Min,
		GPUVendors: append([]string{}, j.GPUs.Vendors...), GPUMinMemoryGiB: j.GPUs.MinMemoryGiB, Privileged: svc.Privileged,
		Params: paramsDTO(j.Params), CancelGraceSeconds: j.CancelGraceSeconds, RDMA: j.RDMA, Gateway: svc.Gateway, Calls: svc.Calls,
		Platform: append([]string{}, svc.Platform...)}
	if out.CancelGraceSeconds <= 0 {
		out.CancelGraceSeconds = proto.DefaultAppJobCancelGrace
	}
	return out
}

// paramsDTO are declared parameters (a job's, a page's) on the wire.
func paramsDTO(params []appspec.Param) []dto.AppJobParam {
	out := []dto.AppJobParam{}
	for _, p := range params {
		options := append([]string{}, p.Options...)
		out = append(out, dto.AppJobParam{
			Name: p.Name, Type: string(p.Type), Default: p.Default, Required: p.Required,
			Title: text(p.Title), Description: text(p.Description), Min: p.Min, Max: p.Max, Options: options,
		})
	}
	return out
}

// apisDTO are the APIs an app offers, each with every method it takes.
func apisDTO(apis []appspec.API) []dto.AppAPI {
	out := []dto.AppAPI{}
	for _, a := range apis {
		out = append(out, dto.AppAPI{Name: a.Name, Path: a.Path, Methods: a.AllowedMethods(), Title: text(a.Title), Description: text(a.Description)})
	}
	return out
}

// pagesDTO are the pages an app's interface opens with parameters.
func pagesDTO(pages []appspec.Page) []dto.AppPage {
	out := []dto.AppPage{}
	for _, p := range pages {
		out = append(out, dto.AppPage{Key: p.Key, Path: p.Path, Title: text(p.Title), Description: text(p.Description), Params: paramsDTO(p.Params)})
	}
	return out
}

// allowsLocal reports whether a local storage may hold the app's data: the
// app prefers local, or allows it.
func allowsLocal(spec *appspec.Spec) bool {
	return spec.Data != nil && (spec.Data.Prefer == appspec.DataPreferLocal || spec.Data.AllowLocal)
}

// names reads each node and storage a listing names once.
type names struct {
	store    Store
	nodes    map[uint]approw.Node
	storages map[uint]approw.Storage
	// instances are the instances runs name (job_result.go); a zero row
	// is one that is gone.
	instances map[string]approw.Instance
	// users are the accounts runs were created for, by ID (job_dto.go).
	users map[uint]string
}

func (n *names) node(id uint) approw.Node {
	if got, ok := n.nodes[id]; ok {
		return got
	}
	if n.nodes == nil {
		n.nodes = map[uint]approw.Node{}
	}
	node, _ := n.store.AppNodeByID(id)
	n.nodes[id] = node
	return node
}

func (n *names) storage(id uint) approw.Storage {
	if id == 0 {
		return approw.Storage{}
	}
	if got, ok := n.storages[id]; ok {
		return got
	}
	if n.storages == nil {
		n.storages = map[uint]approw.Storage{}
	}
	storage, _ := n.store.AppStorage(id)
	n.storages[id] = storage
	return storage
}

// instanceDTO is an instance on the wire. mode is its app's entry mode and
// title its app's title (the name when the app does not parse); spec is its
// app's (nil when it does not parse).
func (s *Service) instanceDTO(row approw.Instance, title dto.AppText, mode string, spec *appspec.Spec, n *names) dto.AppInstance {
	node, storage := n.node(row.NodeID), n.storage(row.StorageID)
	out := dto.AppInstance{
		ID: row.ID, Name: row.Name, App: row.App, Title: title,
		NodeUUID: node.UUID, NodeName: node.Name,
		StorageID: row.StorageID, StorageName: storage.Name, StorageType: storage.Type,
		Desired: row.Desired, State: row.State, Code: row.Code, Message: row.Message,
		Generation: row.Generation, EntryMode: mode, EntryPath: EntryPathOf(mode, row.Name),
		WebPort: row.WebPort, GatewayPort: row.GatewayPort,
		Sandbox: dto.AppSandbox{
			Available: row.Sandbox.Available, Reason: row.Sandbox.Reason,
			Containers: row.Sandbox.Containers, MemoryBytes: row.Sandbox.MemoryBytes,
		},
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	// A port outside the pool (the pool changed or is off) opens nothing.
	if mode == EntryPort && s.inPool(row.EntryPort) {
		out.EntryPort = row.EntryPort
	}
	if row.State == proto.AppPulling && s.nodes != nil {
		if progress, ok := s.nodes.AppProgress(row.ID); ok {
			out.Progress = progress
		}
	}
	if row.State == proto.AppStarting {
		out.Step = row.Step
	}
	out.Probe = probeDTO(row, spec)
	return out
}

// Hints of what a health probe saw (dto.AppProbe.Hint).
const (
	probeHintIdentity = "identity"
	probeHintBasePath = "base_path"
	probeHintListen   = "listen"
	probeHintSlow     = "slow"
)

// probeDTO is the instance's health probe while its node waits for it to
// answer, and with an APP_UNHEALTHY failure; nil otherwise. What the probe
// saw is read here into a hint, so the console only words it.
func probeDTO(row approw.Instance, spec *appspec.Spec) *dto.AppProbe {
	waiting := row.State == proto.AppStarting && row.Step == proto.AppStepAwaitingHealth
	if !waiting && row.Code != proto.ErrorAppUnhealthy {
		return nil
	}
	out := &dto.AppProbe{Port: row.WebPort, Status: row.Probe.Status, Error: row.Probe.Error}
	if spec != nil {
		if res := spec.Resident(); res != nil && res.Web != nil && res.Web.HealthPath != "" {
			out.Path = "/" + strings.TrimPrefix(res.Web.HealthPath, "/")
		}
	}
	switch {
	case out.Status == http.StatusUnauthorized || out.Status == http.StatusForbidden:
		out.Hint = probeHintIdentity
	case out.Status == http.StatusNotFound:
		out.Hint = probeHintBasePath
	case out.Error == proto.AppProbeRefused:
		out.Hint = probeHintListen
	case out.Error == proto.AppProbeTimeout:
		out.Hint = probeHintSlow
	}
	return out
}
