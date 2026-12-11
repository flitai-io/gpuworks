package app

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/appplatform"
	"gpuworks.ai/gpuworks/internal/server/apprepo"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
	"gpuworks.ai/gpuworks/internal/server/appsnapshot"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/hub"
	"gpuworks.ai/gpuworks/internal/server/leaderterm"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/outbound"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/version"
)

// builtinApps is the app index embedded in the server (apps.lock pins it),
// whose apps are preinstalled as built-in apps at start.
var builtinApps fs.FS = appsnapshot.FS()

// appsRuntime is apps as the app holds them: the service behind the API and
// the hub, the gateway serving the apps' connections to deployed models, and
// the web entry with the addresses of its entry ports.
type appsRuntime struct {
	svc        *apps.Service
	gateway    *apps.Gateway
	entry      *appentry.Service
	entryAddrs []string
	// platform serves the platform API; the API's handlers give it the
	// built-in inference side once they exist (apiRouter).
	platform *appplatform.Handler
	// v1 is the /v1 data plane the gateway hands the apps' model calls to,
	// and the API serves as ProxyV1.
	v1 http.Handler
}

// newApps assembles apps on the store, the hub and the /v1 handler v1, and
// seeds the builtin apps when this server owns its store (seed). master is
// the server's master secret, the root of the identity secrets and the entry
// cookies' key. Added app repositories are read through the outbound
// client the catalogs use (its proxy and private-host settings), and
// their verified indexes are kept below the data directory.
func (a *App) newApps(cfg Config, master string, st *store.Store, b *bus.Bus, h *hub.Hub, networks *network.Service, v1 http.Handler, seed bool,
	readPrivateHosts func() []string, gpuSamples func(nodeUUID string, index int) approw.GPUSample, log *slog.Logger) (appsRuntime, error) {
	entryAddrs, err := serverconfig.AppsAddrs(cfg.AppsListen)
	if err != nil {
		return appsRuntime{}, err
	}
	entryPorts, _ := serverconfig.AppsPorts(cfg.AppsListen)
	identity, callKeys, platformKeys := appentry.NewIdentityKeys(master), appentry.NewCallKeys(master), appplatform.NewKeys(master)
	indexes, err := apprepo.NewCache(filepath.Join(cfg.DataDir, "app-indexes"), accelerator.KnownVendors())
	if err != nil {
		return appsRuntime{}, err
	}
	repoClient := &http.Client{Transport: outbound.TransportWithPrivateHosts(func() (proto.NetworkConfig, error) { return planning.ControlPlaneNetwork(st) }, readPrivateHosts)}
	// The service runs its reconciler in the leader's terms (appWorkers), so
	// it is built on the term's view of the store, as the batch executor is:
	// between terms, and on a member that does not lead, the view acts as
	// the store does (ADR 0109 decision 2).
	term := a.termStore
	svc := apps.New(apps.Options{
		Store: term, Nodes: h, Bus: b, Log: log, EntryPorts: entryPorts, IdentitySecret: identity.Secret, CallToken: callKeys.Token,
		PlatformToken: platformKeys.Token, Platform: version.Version, Indexes: indexes, HTTP: repoClient, Images: term,
		RunTokens: func(runID string) apps.RunTokens {
			return apps.RunTokens{Gateway: platformKeys.RunGatewayKey(runID), Apps: callKeys.RunToken(runID), Platform: platformKeys.RunToken(runID)}
		},
		RDMADockerArgs: deploy.RDMADockerArgs(), GPUSamples: gpuSamples,
		Ranks: jobRankPlanner{st: term, networks: networks},
		PlanPull: func(nodeID uint, image string, copies []string) ([]proto.ImagePullCandidate, error) {
			node, err := term.NodeByID(nodeID)
			if err != nil {
				return nil, err
			}
			return planning.PullCandidatesFor(term, networks.Resolve, node, image, copies)
		},
	})
	gateway := apps.NewGateway(svc, func(presented string) (uint, bool) {
		identity, err := st.ResolveAPIKey(presented)
		return identity.KeyID, err == nil
	}, v1, log)
	svc.SetModels(appModelRegistrar{st: term, call: h.CallNode})
	h.SetApps(svc.NodeAppStates, gateway.ServeConn)
	h.SetAppJobRuns(svc.NodeJobRuns)
	h.SetAppWorkspaces(svc.NodeWorkspaces)
	if builtinApps != nil {
		if err := seedBuiltinApps(svc, builtinApps, seed); err != nil {
			log.Warn("seed builtin apps", "err", err)
		}
	}
	entry, err := appentry.New(appentry.Options{
		Instances: svc, Tunneler: h, Sessions: storeSessions{st: st},
		Ports: entryPorts, Key: entryCookieKey(master), Identity: identity,
		CookieTTL: cfg.SessionMaxLifetime, SessionCookie: cfg.sessionCookie(),
		Calls: svc, CallKeys: callKeys, Workspaces: svc, Accounts: storeSessions{st: st},
		Log: log.With("component", "app-entry"),
	})
	if err != nil {
		return appsRuntime{}, err
	}
	gateway.SetCalls(entry.ServeCall)
	platform := appplatform.New(appplatform.Options{
		Parties: svc, Jobs: svc, Models: svc, Logs: h, Keys: platformKeys, Identity: identity.Secret, Workspaces: svc, Entry: entry,
		Log: log.With("component", "app-platform"),
	})
	gateway.SetPlatform(platform.Serve)
	return appsRuntime{svc: svc, gateway: gateway, entry: entry, entryAddrs: entryAddrs, platform: platform, v1: v1}, nil
}

// seedBuiltinApps reads the embedded index and preinstalls its apps when
// this server owns its store (seed); any other server only lists it.
func seedBuiltinApps(svc *apps.Service, fsys fs.FS, seed bool) error {
	if err := svc.SetEmbedded(fsys); err != nil {
		return err
	}
	if seed {
		return svc.SeedBuiltin(context.Background())
	}
	return nil
}

// appWorkers are the apps' loops in the business worker plan: sending app
// instances, job runs and workspaces to their nodes and claiming cards for
// waiting runs is the leader's, as the controller's reconciling is; the
// gateway that serves the apps' connections to models and the entry ports
// serve the connections and requests that reach this member.
func (a *App) appWorkers() []leaderterm.Worker {
	var out []leaderterm.Worker
	if a.apps.svc != nil {
		out = append(out, leaderterm.Leader("apps",
			leaderterm.Resumes("the desired state of every app instance, job run and workspace from the store: each term sends what the nodes are missing as it begins, sweeps the runs on nodes gone too long counted from the term's start, and claims cards for the waiting runs again"),
			a.apps.svc.Run))
	}
	if a.apps.gateway != nil {
		out = append(out, leaderterm.Every("app_gateway", "serves the connections the apps on the nodes whose agent sessions this member holds make to models and other apps", a.apps.gateway.Run))
	}
	if len(a.apps.entryAddrs) > 0 {
		out = append(out, leaderterm.Every("app_entry", "serves the app entry ports (apps_listen) of this member: the requests that reach it", a.serveAppEntry))
	}
	return out
}

// SetAppPorts sets the node ports new app instances are given. It is for
// hermetic harnesses, whose sibling processes must not share a range.
func (a *App) SetAppPorts(start, end int) {
	a.apps.svc.SetPorts(proto.PortRange{Start: start, End: end})
}
