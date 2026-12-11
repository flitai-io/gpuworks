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
}

// newApps assembles apps on the store, the hub and the /v1 handler v1, and
// seeds the builtin apps when this server owns its store (seed). master is
// the server's master secret, the root of the identity secrets and the entry
// cookies' key. Added app repositories are read through the outbound
// client the catalogs use (its proxy and private-host settings), and
// their verified indexes are kept below the data directory.
func newApps(cfg Config, master string, st *store.Store, b *bus.Bus, h *hub.Hub, networks *network.Service, v1 http.Handler, seed bool,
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
	svc := apps.New(apps.Options{
		Store: st, Nodes: h, Bus: b, Log: log, EntryPorts: entryPorts, IdentitySecret: identity.Secret, CallToken: callKeys.Token,
		PlatformToken: platformKeys.Token, Platform: version.Version, Indexes: indexes, HTTP: repoClient, Images: st,
		RunTokens: func(runID string) apps.RunTokens {
			return apps.RunTokens{Gateway: platformKeys.RunGatewayKey(runID), Apps: callKeys.RunToken(runID), Platform: platformKeys.RunToken(runID)}
		},
		RDMADockerArgs: deploy.RDMADockerArgs(), GPUSamples: gpuSamples,
		Ranks: jobRankPlanner{st: st, networks: networks},
		PlanPull: func(nodeID uint, image string, copies []string) ([]proto.ImagePullCandidate, error) {
			node, err := st.NodeByID(nodeID)
			if err != nil {
				return nil, err
			}
			return planning.PullCandidatesFor(st, networks.Resolve, node, image, copies)
		},
	})
	gateway := apps.NewGateway(svc, func(presented string) (uint, bool) {
		identity, err := st.ResolveAPIKey(presented)
		return identity.KeyID, err == nil
	}, v1, log)
	svc.SetModels(appModelRegistrar{st: st, call: h.CallNode})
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
	return appsRuntime{svc: svc, gateway: gateway, entry: entry, entryAddrs: entryAddrs, platform: platform}, nil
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

// reconcile runs the controller and, beside it, apps sending instances to
// their nodes; apps stop when the controller does.
func (a *App) reconcile(ctx context.Context) {
	if a.apps.svc == nil {
		a.ctrl.Run(ctx)
		return
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.apps.svc.Run(ctx)
	}()
	a.ctrl.Run(ctx)
	cancel()
	<-done
}

// SetAppPorts sets the node ports new app instances are given. It is for
// hermetic harnesses, whose sibling processes must not share a range.
func (a *App) SetAppPorts(start, end int) {
	a.apps.svc.SetPorts(proto.PortRange{Start: start, End: end})
}
