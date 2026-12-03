package app

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"

	firstparty "gpuworks.ai/gpuworks/apps"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/appentry"
	"gpuworks.ai/gpuworks/internal/server/appplatform"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/hub"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// builtinApps is the directory of apps shipped with the server, one
// <name>/compose.yaml each (the first-party apps of the top-level apps/
// tree), seeded as builtin at start.
var builtinApps fs.FS = firstparty.Builtin()

// appsRuntime is apps as the app holds them: the service behind the API and
// the hub, the gateway serving the apps' connections to deployed models, and
// the web entry with the addresses of its entry ports.
type appsRuntime struct {
	svc        *apps.Service
	gateway    *apps.Gateway
	entry      *appentry.Service
	entryAddrs []string
}

// newApps assembles apps on the store, the hub and the /v1 handler v1, and
// seeds the builtin apps when this server owns its store (seed). master is
// the server's master secret, the root of the identity secrets and the entry
// cookies' key.
func newApps(cfg Config, master string, st *store.Store, b *bus.Bus, h *hub.Hub, networks *network.Service, v1 http.Handler, seed bool, log *slog.Logger) (appsRuntime, error) {
	entryAddrs, err := serverconfig.AppsAddrs(cfg.AppsListen)
	if err != nil {
		return appsRuntime{}, err
	}
	entryPorts, _ := serverconfig.AppsPorts(cfg.AppsListen)
	identity, callKeys, platformKeys := appentry.NewIdentityKeys(master), appentry.NewCallKeys(master), appplatform.NewKeys(master)
	svc := apps.New(apps.Options{
		Store: st, Nodes: h, Bus: b, Log: log, EntryPorts: entryPorts, IdentitySecret: identity.Secret, CallToken: callKeys.Token,
		PlatformToken: platformKeys.Token,
		RunTokens: func(runID string) apps.RunTokens {
			return apps.RunTokens{Gateway: platformKeys.RunGatewayKey(runID), Apps: callKeys.RunToken(runID), Platform: platformKeys.RunToken(runID)}
		},
		RDMADockerArgs: deploy.RDMADockerArgs(),
		Ranks:          jobRankPlanner{st: st, networks: networks},
		PlanPull: func(nodeID uint, image string, copies []string) ([]proto.ImagePullCandidate, error) {
			node, err := st.NodeByID(nodeID)
			if err != nil {
				return nil, err
			}
			return planning.PullCandidatesFor(st, networks.Resolve, node, image, copies)
		},
	})
	gateway := apps.NewGateway(svc, func(presented string) (uint, bool) {
		identity, ok := st.ResolveAPIKey(presented)
		return identity.KeyID, ok
	}, v1, log)
	svc.SetModels(appModelRegistrar{st: st, call: h.CallNode})
	h.SetApps(svc.NodeAppStates, gateway.ServeConn)
	h.SetAppJobRuns(svc.NodeJobRuns)
	if builtinApps != nil {
		if err := seedBuiltinApps(svc, builtinApps, seed); err != nil {
			log.Warn("seed builtin apps", "err", err)
		}
	}
	entry, err := appentry.New(appentry.Options{
		Instances: svc, Tunneler: h, Sessions: storeSessions{st: st},
		Ports: entryPorts, Key: entryCookieKey(master), Identity: identity,
		CookieTTL: cfg.SessionMaxLifetime, SessionCookie: cfg.sessionCookie(),
		Calls: svc, CallKeys: callKeys,
		Log: log.With("component", "app-entry"),
	})
	if err != nil {
		return appsRuntime{}, err
	}
	gateway.SetCalls(entry.ServeCall)
	gateway.SetPlatform(appplatform.New(appplatform.Options{
		Parties: svc, Jobs: svc, Models: svc, Logs: h, Keys: platformKeys, Identity: identity.Secret,
		Log: log.With("component", "app-platform"),
	}).Serve)
	return appsRuntime{svc: svc, gateway: gateway, entry: entry, entryAddrs: entryAddrs}, nil
}

// seedBuiltinApps installs the built-in apps when this server owns its
// store (seed); any other server only learns which ones it ships.
func seedBuiltinApps(svc *apps.Service, fsys fs.FS, seed bool) error {
	if seed {
		return svc.SeedBuiltin(context.Background(), fsys)
	}
	return svc.ShipBuiltin(fsys)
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
