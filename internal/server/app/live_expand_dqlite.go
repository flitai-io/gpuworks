//go:build linux && dqlite

package app

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"time"

	"gpuworks.ai/gpuworks/internal/server/cluster"
	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
	"gpuworks.ai/gpuworks/internal/server/liveexpand"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func (a *App) liveExpandHooks(runCtx context.Context, r *memberRuntime, failed chan<- error) liveexpand.Hooks {
	if a == nil || r == nil || a.joinedClosed {
		return nil
	}
	var adoptedBundle *enrollmentBundle
	return liveexpand.NewOrchestrator(
		liveexpand.AdoptDeps{
			HTTPAddr: a.cfg.Addr,
			Capabilities: func(context.Context) liveexpand.Capabilities {
				st := a.store.SingleMemberDatabaseState()
				return liveexpand.Capabilities{OnlineExpand: st.Present && !a.joinedClosed, HasClusterIdentity: st.HasClusterIdentity, Promoted: st.Promoted, MemberID: st.ID, DatabaseAddress: st.Address}
			},
			ValidateTier: func(raw string) error { _, err := storagetier.Parse(raw); return err },
			Snapshot:     a.store.SnapshotSingleMemberImage,
			Adopt: func(ctx context.Context, req liveexpand.AdoptRequest, dbHost string) (liveexpand.AdoptResult, error) {
				tier, _ := storagetier.Parse(req.StorageTier)
				info, bundle, err := initializeEnrollmentOnStore(ctx, a.cfg, a.store, req.Listen, req.PublicURL, tier)
				if err != nil {
					return liveexpand.AdoptResult{}, fmt.Errorf("initialize cluster enrollment: %w", err)
				}
				if err := bundle.leaf().VerifyHostname(dbHost); err != nil {
					return liveexpand.AdoptResult{}, fmt.Errorf("database address must match member certificate: %w", err)
				}
				keyFP, err := bundle.trust.VerifyMember(bundle.leaf(), time.Now().UTC())
				if err != nil {
					return liveexpand.AdoptResult{}, err
				}
				certPEM, keyPEM, err := liveexpand.ReadFilePair(filepath.Join(a.cfg.DataDir, enrollmentDirectory), "server.pem", "server.key")
				if err != nil {
					return liveexpand.AdoptResult{}, err
				}
				expected := store.ClusterIdentity{ClusterID: info.ClusterID, CAFingerprint: info.CAFingerprint, Protocol: info.Protocol}
				policy := identity.TransportPolicy{ClusterID: info.ClusterID, CAFingerprint: info.CAFingerprint, Revision: 1, AllowedKeys: []string{keyFP}}
				member, err := a.store.HotSwapSingleMemberTransport(ctx, cluster.HotSwapTransportParams{
					Address: req.DatabaseAddress, ClusterID: info.ClusterID, CAFingerprint: info.CAFingerprint,
					CA: bundle.ca, Certificate: certPEM, Key: keyPEM, Policy: policy, StorageTier: tier,
				}, expected)
				if err != nil {
					return liveexpand.AdoptResult{}, fmt.Errorf("hot-swap database transport: %w", err)
				}
				adoptedBundle = bundle
				return liveexpand.AdoptResult{ClusterID: info.ClusterID, CAFingerprint: info.CAFingerprint, MemberID: member.ID, Address: member.Address}, nil
			},
			Activate: func() error { return a.activateLiveMemberRuntime(runCtx, r, adoptedBundle, failed) },
		},
		liveexpand.PromoteDeps{
			Promote: func(ctx context.Context) (int, error) {
				members, err := a.store.PromoteSingleMemberToCluster(ctx, MigrationSets(a.cfg.Extensions))
				return len(members), err
			},
			BindConsole: func(ctx context.Context, addr string) (string, error) {
				return a.bindLiveConsoleListener(ctx, addr, failed)
			},
		},
	)
}

func (a *App) activateLiveMemberRuntime(runCtx context.Context, r *memberRuntime, bundle *enrollmentBundle, failed chan<- error) error {
	r.bundle, r.clusterGeneration = bundle, newMemberGenerationWatch(bundle, a.log)
	enr, err := prepareEnrollmentServerWithClosure(bundle, a.store, r.signer, a.log, r.catalog, nil, a.singleMemberObservation(r), r.managementClosure, r.clusterClock, a.proxyTrust)
	if err != nil {
		return err
	}
	a.enrollment = enr
	if enr != nil && enr.materialReceiver != nil {
		r.takeMaterialReceiver(a, enr.materialReceiver)
	}
	if err := a.installSingleMemberTrustClosure(); err != nil {
		return err
	}
	if r.forward != nil {
		r.forward.setLiveReadiness(newMemberReadiness(a.store, a.log))
		if a.hub != nil {
			a.hub.SetReconnectGrace(memberReconnectGrace(r.forward, a.store.DatabaseLocalLeadership))
		}
	}
	stopLoops, err := r.startMemberLoops(runCtx, a, failed)
	if err != nil {
		return err
	}
	r.liveMu.Lock()
	r.liveStop = stopLoops
	r.liveMu.Unlock()
	return nil
}

func (a *App) bindLiveConsoleListener(ctx context.Context, addr string, failed chan<- error) (string, error) {
	a.lnMu.Lock()
	for _, existing := range a.lns {
		if liveexpand.ListenerCovers(existing.Addr().String(), addr) {
			a.lnMu.Unlock()
			return "", nil
		}
	}
	srv := a.http
	a.lnMu.Unlock()
	entries, err := a.cfg.proxyEntries()
	if err != nil {
		return "", err
	}
	wrap := func(raw net.Listener) net.Listener {
		return newTrackingListener(proxyListener(raw, entries, newProxyRefusalLog(a.log)), serverconfig.Functions)
	}
	attach := func(ln net.Listener) bool {
		a.lnMu.Lock()
		defer a.lnMu.Unlock()
		if a.lns == nil {
			return false
		}
		a.lns = append(a.lns, ln.(*trackingListener))
		return true
	}
	isTLS := func(ln net.Listener) bool { return publicTLSListener(ln.(*trackingListener)) }
	return liveexpand.ServeLiveListener(ctx, addr, srv, wrap, attach, isTLS, failed, a.log)
}
