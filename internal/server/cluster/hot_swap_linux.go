//go:build linux && dqlite

package cluster

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/canonical/go-dqlite/v3/client"

	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

// HotSwapTransportParams describes the authenticated cluster transport that
// replaces a running single-member loopback transport in place.
type HotSwapTransportParams struct {
	Address       string
	ClusterID     string
	CAFingerprint string
	CA            []byte
	Certificate   []byte
	Key           []byte
	Policy        identity.TransportPolicy
	StorageTier   storagetier.Tier
}

// HotSwapSingleMemberTransport replaces a running loopback single-member
// dqlite helper in place with an mTLS cluster-address helper while keeping the
// existing *Database SQL pools (SQL, Read, Scheduling, Readiness) open and
// usable without restarting the server process.
func (d *Database) HotSwapSingleMemberTransport(ctx context.Context, params HotSwapTransportParams) (Member, error) {
	if err := ctx.Err(); err != nil {
		return Member{}, err
	}
	if d == nil || d.closed.Load() {
		return Member{}, errors.New("database is closed")
	}
	hs, ok := d.hotSwap.(*databaseHotSwap)
	if !ok || hs == nil {
		return Member{}, ErrUnavailable
	}
	hs.mu.Lock()
	defer hs.mu.Unlock()
	if d.closed.Load() {
		return Member{}, errors.New("database is closed")
	}
	old := hs.current()
	if old == nil {
		return Member{}, ErrUnavailable
	}
	if d.transportClusterID != "" || old.cfg.ListenTLS != nil || len(old.cfg.Seeds) != 0 {
		return Member{}, errors.New("transport hot-swap requires an unconfigured single-member loopback database")
	}
	if !isLoopbackAddress(old.self.Address) {
		return Member{}, fmt.Errorf("transport hot-swap requires a loopback source address, got %q", old.self.Address)
	}
	if params.Address == "" || params.Address == old.self.Address {
		return Member{}, fmt.Errorf("transport hot-swap requires a target address distinct from %q", old.self.Address)
	}
	if params.Policy.Revision != 1 {
		return Member{}, errors.New("initial transport policy revision must be one")
	}
	descriptor := transportDescriptor{
		ClusterID:     params.ClusterID,
		CAFingerprint: params.CAFingerprint,
		Address:       params.Address,
	}
	trust, err := validateTransport(descriptor, params.CA, params.Certificate, params.Key, params.Policy)
	if err != nil {
		return Member{}, fmt.Errorf("validate target transport: %w", err)
	}
	dir := old.cfg.Dir
	for _, marker := range []string{".transport-required", ".transport", "join"} {
		if _, err := os.Lstat(filepath.Join(dir, marker)); err == nil {
			return Member{}, fmt.Errorf("transport hot-swap refuses existing marker %s", marker)
		} else if !errors.Is(err, os.ErrNotExist) {
			return Member{}, err
		}
	}
	liveMembers, err := d.Members(ctx)
	if err != nil {
		return Member{}, fmt.Errorf("verify single-member Raft membership before transport swap: %w", err)
	}
	if len(liveMembers) != 1 || liveMembers[0].ID != old.self.ID || liveMembers[0].Address != old.self.Address || liveMembers[0].Role != "voter" {
		return Member{}, fmt.Errorf("transport hot-swap requires a single loopback voter, got %+v", liveMembers)
	}
	probeLn, err := net.Listen("tcp", params.Address)
	if err != nil {
		return Member{}, fmt.Errorf("target database address %s is not bindable: %w", params.Address, err)
	}
	_ = probeLn.Close()

	origInfoBytes, err := os.ReadFile(filepath.Join(dir, "info.yaml"))
	if err != nil {
		return Member{}, fmt.Errorf("read current info.yaml: %w", err)
	}
	origClusterBytes, err := os.ReadFile(filepath.Join(dir, "cluster.yaml"))
	if err != nil {
		return Member{}, fmt.Errorf("read current cluster.yaml: %w", err)
	}

	started := time.Now()
	releaseWriter, err := hs.normalConn.acquireWriter(ctx)
	if err != nil {
		return Member{}, fmt.Errorf("drain database writers before transport swap: %w", err)
	}
	writerReleased := false
	releaseWriterOnce := func() {
		if !writerReleased && releaseWriter != nil {
			writerReleased = true
			releaseWriter()
		}
	}
	defer releaseWriterOnce()

	hs.swapGate.Lock()
	gateReleased := false
	releaseGateOnce := func() {
		if !gateReleased {
			gateReleased = true
			hs.swapGate.Unlock()
		}
	}
	defer releaseGateOnce()

	// Invalidate all idle connections across all 4 pools so database/sql
	// opens fresh wires on the swapped helper after swapGate unlocks.
	hs.swapGen.Add(1)
	old.stopPollers()
	old.connTracker.closeAll()
	old.localTracker.closeAll()
	if stopErr := stopDatabaseNode(old.process, old.cfg.stopWait()); stopErr != nil {
		return Member{}, fmt.Errorf("stop loopback database helper: %w", stopErr)
	}

	var reconfigured bool
	var owner *identity.RuntimeTransportPolicy
	rollback := func(cause error) (Member, error) {
		if owner != nil {
			_ = owner.Close()
			owner = nil
		}
		_ = os.RemoveAll(filepath.Join(dir, ".transport"))
		_ = os.Remove(filepath.Join(dir, ".transport-required"))
		_ = os.RemoveAll(dir + ".helper-tls")
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer rbCancel()
		var rbErr error
		if reconfigured {
			rbErr = errors.Join(rbErr, retryHelperLockBusy(rbCtx, func() error {
				return reconfigureSingleVoter(rbCtx, dir, old.self)
			}))
		}
		rbErr = errors.Join(rbErr,
			writeConversionFile(filepath.Join(dir, "info.yaml"), origInfoBytes),
			writeConversionFile(filepath.Join(dir, "cluster.yaml"), origClusterBytes),
		)
		restored, startErr := startDatabaseRuntime(rbCtx, old.cfg)
		if startErr != nil {
			return Member{}, errors.Join(cause, rbErr, fmt.Errorf("rollback restart loopback helper: %w", startErr))
		}
		if err := hs.installRuntime(d, restored, nil, "", "", ""); err != nil {
			_ = restored.process.stop(0)
			return Member{}, errors.Join(cause, rbErr, fmt.Errorf("rollback install loopback runtime: %w", err))
		}
		restored.startPollers()
		restored.process.guard()
		return Member{}, errors.Join(cause, rbErr)
	}

	updated := client.NodeInfo{ID: old.self.ID, Address: params.Address, Role: client.Voter}
	if err := retryHelperLockBusy(ctx, func() error {
		return reconfigureSingleVoter(ctx, dir, updated)
	}); err != nil {
		return rollback(fmt.Errorf("reconfigure single-member Raft address: %w", err))
	}
	reconfigured = true
	if err := writeSingleMemberIdentityFiles(dir, updated.ID, updated.Address); err != nil {
		return rollback(fmt.Errorf("persist single-member identity files: %w", err))
	}
	if err := PrepareDatabaseTransport(dir, params.Address, params.ClusterID, params.CAFingerprint, params.CA, params.Certificate, params.Key, params.Policy); err != nil {
		return rollback(fmt.Errorf("prepare database transport: %w", err))
	}
	bundleDir := filepath.Join(dir, ".transport")
	policyPath := filepath.Join(bundleDir, "policy.json")
	certPath := filepath.Join(bundleDir, "member.pem")
	owner, err = identity.OpenRuntimeTransportPolicy(policyPath)
	if err != nil {
		return rollback(fmt.Errorf("open runtime transport policy: %w", err))
	}
	memberCert, err := identity.NewMemberCertificate(trust, params.Certificate, params.Key, time.Now().UTC(), identity.MemberCertificateOptions{Path: certPath})
	if err != nil {
		return rollback(fmt.Errorf("load member certificate: %w", err))
	}
	listenTLS, dialTLS, err := owner.MemberTLSConfigs(trust, memberCert, time.Now().UTC())
	if err != nil {
		return rollback(fmt.Errorf("build member TLS configs: %w", err))
	}
	nextCfg := old.cfg
	nextCfg.Address = params.Address
	nextCfg.ListenTLS = listenTLS
	nextCfg.DialTLS = dialTLS
	nextCfg.TLSCertPEM = memberCert.PEM()
	nextCfg.TLSKeyPEM = params.Key
	nextCfg.TLSCACertPEM = trust.CACertificatePEM()
	nextCfg.TLSCertPath = certPath
	nextCfg.TransportPolicyPath = policyPath
	nextCfg.disableStalls = false
	if params.StorageTier != "" {
		nextCfg.StorageTier = params.StorageTier
	}

	nextRT, err := startDatabaseRuntime(ctx, nextCfg)
	if err != nil {
		return rollback(fmt.Errorf("start mTLS database helper: %w", err))
	}
	if nextRT.self.ID != old.self.ID || nextRT.self.Address != params.Address {
		_ = nextRT.process.stop(0)
		return rollback(fmt.Errorf("swapped database helper reported identity (%d, %q), want (%d, %q)", nextRT.self.ID, nextRT.self.Address, old.self.ID, params.Address))
	}
	if err := hs.installRuntime(d, nextRT, owner, params.ClusterID, params.CAFingerprint, memberCert.KeyFingerprint()); err != nil {
		_ = nextRT.process.stop(0)
		return rollback(fmt.Errorf("install mTLS database runtime: %w", err))
	}
	nextRT.startPollers()
	nextRT.process.guard()

	releaseGateOnce()
	releaseWriterOnce()

	if err := d.SQL.PingContext(ctx); err != nil {
		return Member{}, fmt.Errorf("verify SQL after transport swap: %w", err)
	}
	swappedMembers, err := d.Members(ctx)
	if err != nil {
		return Member{}, fmt.Errorf("verify live membership after transport swap: %w", err)
	}
	if len(swappedMembers) != 1 || swappedMembers[0].ID != nextRT.self.ID || swappedMembers[0].Address != params.Address {
		return Member{}, fmt.Errorf("unexpected live membership after transport swap: %+v", swappedMembers)
	}
	slog.Info("single-member database transport hot-swapped",
		"member_id", nextRT.self.ID,
		"from", old.self.Address,
		"to", params.Address,
		"swap_ms", time.Since(started).Milliseconds(),
	)
	return swappedMembers[0], nil
}
