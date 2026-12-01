package app

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/hub"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// builtinApps is the directory of apps shipped with the server, one
// <name>/compose.yaml each, seeded as builtin at start. None ships yet.
var builtinApps fs.FS

// appsRuntime is apps as the app holds them: the service behind the API and
// the hub, and the gateway serving the apps' connections to deployed models.
type appsRuntime struct {
	svc     *apps.Service
	gateway *apps.Gateway
}

// newApps assembles apps on the store, the hub and the /v1 handler v1, and
// seeds the builtin apps when this server owns its store (seed).
func newApps(st *store.Store, b *bus.Bus, h *hub.Hub, networks *network.Service, v1 http.Handler, seed bool, log *slog.Logger) appsRuntime {
	svc := apps.New(apps.Options{
		Store: st, Nodes: h, Bus: b, Log: log,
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
	h.SetApps(svc.NodeAppStates, gateway.ServeConn)
	h.SetAppJobRuns(svc.NodeJobRuns)
	if seed && builtinApps != nil {
		if err := svc.SeedBuiltin(context.Background(), builtinApps); err != nil {
			log.Warn("seed builtin apps", "err", err)
		}
	}
	return appsRuntime{svc: svc, gateway: gateway}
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
