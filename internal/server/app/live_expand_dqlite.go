//go:build linux && dqlite

package app

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"time"

	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
	"gpuworks.ai/gpuworks/internal/server/clustergeneration"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func (r *memberRuntime) activeBundle() *enrollmentBundle {
	if r == nil {
		return nil
	}
	return loadOrFallback(&r.liveBundle, r.bundle)
}
func (r *memberRuntime) activeClusterGeneration() *clustergeneration.Watch {
	if r == nil {
		return nil
	}
	return loadOrFallback(&r.liveGen, r.clusterGeneration)
}

func (a *App) liveExpandHooks(runCtx context.Context, r *memberRuntime, failed chan<- error) liveexpand.Hooks {
	if a == nil || r == nil || a.joinedClosed {
		return nil
	}
	var adoptedBundle *enrollmentBundle
	var adoptedTier storagetier.Tier
	auditFn := func(ctx context.Context, action, obj string, err error) {
		if err == nil {
			a.store.AppendClusterMemberAudit(ctx, "admin-session.sock", obj, action)
		}
	}
	return liveexpand.NewOrchestrator(liveexpand.AdoptDeps{
		HTTPAddr: a.cfg.Addr,
		Capabilities: func(context.Context) liveexpand.Capabilities {
			st := a.store.SingleMemberDatabaseState()
			return liveexpand.Capabilities{OnlineExpand: st.Present && !a.joinedClosed, HasClusterIdentity: st.HasClusterIdentity, RuntimeActive: a.activeEnrollment() != nil, Promoted: st.Promoted, MemberID: st.ID, DatabaseAddress: st.Address}
		},
		ValidateTier: func(raw string) error { _, err := storagetier.Parse(raw); return err },
		Snapshot:     a.store.SnapshotSingleMemberImage,
		Adopt: func(ctx context.Context, req liveexpand.AdoptRequest, dbHost string) (liveexpand.AdoptResult, error) {
			tier, _ := storagetier.Parse(req.StorageTier)
			info, bundle, err := initializeEnrollmentOnStore(ctx, a.cfg, a.store, req.Listen, req.PublicURL, tier)
			if err != nil {
				return liveexpand.AdoptResult{}, fmt.Errorf("initialize cluster enrollment: %w", err)
			}
			expected := store.ClusterIdentity{ClusterID: info.ClusterID, CAFingerprint: info.CAFingerprint, Protocol: info.Protocol}
			member, err := a.store.AdoptSingleMemberTransport(ctx, filepath.Join(a.cfg.DataDir, enrollmentDirectory), req.DatabaseAddress, dbHost, req.PublicURL, expected, bundle.ca, bundle.leaf(), bundle.trust, tier)
			if err != nil {
				return liveexpand.AdoptResult{}, fmt.Errorf("hot-swap database transport: %w", err)
			}
			adoptedBundle, adoptedTier = bundle, tier
			return liveexpand.AdoptResult{ClusterID: info.ClusterID, CAFingerprint: info.CAFingerprint, MemberID: member.ID, Address: member.Address}, nil
		},
		Activate: func() error { return a.activateLiveMemberRuntime(runCtx, r, adoptedBundle, adoptedTier, failed) },
		Audit:    auditFn,
	}, liveexpand.PromoteDeps{
		Promote: func(ctx context.Context) (int, error) { return a.promoteLiveMemberRuntime(ctx, runCtx, r) },
		BindConsole: func(ctx context.Context, addr string) (string, error) {
			return a.bindLiveConsoleListener(ctx, addr, failed)
		},
		Audit: auditFn,
	})
}

func (a *App) activateLiveMemberRuntime(runCtx context.Context, r *memberRuntime, bundle *enrollmentBundle, tier storagetier.Tier, failed chan<- error) (retErr error) {
	if tier != "" {
		cluster.UseStorageTier(tier)
	}
	a.store.SetSingleMemberUpgradePostMigrate(
		func(ctx context.Context, st *store.Store) error {
			_, err := normalizeLaunchConfigsOnLeader(ctx, st, store.MaintenanceUpgrading)
			return err
		},
		func(_ context.Context, st *store.Store) error { return requireNormalizedLaunchConfigs(st) },
	)
	r.liveBundle.Store(bundle)
	r.liveGen.Store(newMemberGenerationWatch(bundle, a.log))
	defer func() {
		if retErr == nil {
			return
		}
		if prev := a.liveEnrollment.Swap(nil); prev != nil {
			a.materials.ReleaseService(prev.materialReceiver)
		}
		r.liveBundle.Store(nil)
		r.liveGen.Store(nil)
		if r.forward != nil {
			r.forward.liveReadiness.Store(nil)
			r.forward.liveEntryProof.Store(nil)
		}
	}()
	enr, err := prepareEnrollmentServerWithClosure(bundle, a.store, r.signer, a.log, r.catalog, nil, a.singleMemberObservation(r), r.managementClosure, r.clusterClock, a.proxyTrust)
	if err != nil {
		return err
	}
	a.liveEnrollment.Store(enr)
	if enr != nil && enr.materialReceiver != nil {
		r.takeMaterialReceiver(a, enr.materialReceiver)
	}
	if a.singleMemberTrust.Load() == nil {
		if err := a.installSingleMemberTrustClosure(); err != nil {
			return err
		}
	}
	if r.forward != nil {
		mr := newMemberReadiness(a.store, a.log)
		mr.reads.readOnce(runCtx)
		mr.begin()
		r.forward.liveReadiness.Store(mr)
	}
	stopLoops, err := r.startMemberLoops(runCtx, a, failed)
	if err != nil {
		return err
	}
	r.liveStops.Add(stopLoops)
	if a.hub != nil {
		a.hub.SetClusterMember()
		if r.forward != nil {
			a.hub.SetReconnectGrace(memberReconnectGrace(r.forward, a.store.DatabaseLocalLeadership))
		}
	}
	if r.forward != nil {
		if ep := r.ensureEntryProofResponder(r.gate, a.proxyTrust); ep != nil {
			r.forward.liveEntryProof.Store(ep)
		}
	}
	if a.ctrl != nil {
		a.ctrl.Orders().RequireTerm()
	}
	_ = a.store.RefreshConfirmedClusterMembership(runCtx)
	a.refreshAccessAddressChecker(a.store, a.ha)
	return nil
}

func (a *App) promoteLiveMemberRuntime(ctx, runCtx context.Context, r *memberRuntime) (int, error) {
	members, err := a.store.PromoteSingleMemberToCluster(ctx, MigrationSets(a.cfg.Extensions))
	if err != nil {
		return 0, err
	}
	if route, ok := a.store.ClusterSessionRoute(); ok && r.forward != nil {
		for _, peer := range route.Peers {
			if peer.ID != 0 && peer.ID != route.ID && peer.Address != "" {
				r.forward.SetMemberRoute(peer.ID, peer.Address)
			}
		}
	}
	r.liveStops.AddOnce("confirmed_membership", func() func() {
		return liveexpand.StartPeriodicLoop(runCtx, 5*time.Second, func(ctx context.Context) { _ = a.store.RefreshConfirmedClusterMembership(ctx) })
	})
	if rep := a.buildObsReplicator(); rep != nil {
		r.liveStops.AddOnce("obs_replication", func() func() { return rep.Start(runCtx) })
	}
	return len(members), nil
}

func (a *App) bindLiveConsoleListener(ctx context.Context, addr string, failed chan<- error) (string, error) {
	a.lnMu.Lock()
	closing, covered, srv := a.lnsClosing, liveexpand.AnyListenerCovers(a.lns, addr), a.http
	a.lnMu.Unlock()
	if closing {
		return "", fmt.Errorf("server is stopping")
	} else if covered {
		return "", nil
	}
	entries, err := a.cfg.proxyEntries()
	if err != nil {
		return "", err
	}
	fns := serverconfig.Functions
	if !a.cfg.Listen.Empty() {
		fns = []string{serverconfig.FunctionConsole}
	}
	return liveexpand.ServeLiveListener(ctx, addr, srv,
		func(raw net.Listener) net.Listener {
			return newTrackingListener(proxyListener(raw, entries, newProxyRefusalLog(a.log)), fns)
		},
		func(ln net.Listener) (func(), bool) {
			a.lnMu.Lock()
			defer a.lnMu.Unlock()
			if a.lns == nil || a.lnsClosing {
				return nil, false
			}
			a.lns = append(a.lns, ln.(*trackingListener))
			a.liveLnsWG.Add(1)
			return a.liveLnsWG.Done, true
		},
		func(ln net.Listener) bool { return publicTLSListener(ln.(*trackingListener)) }, failed, a.log)
}
