//go:build linux && dqlite

package cluster

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/canonical/go-dqlite/v3/client"
	"github.com/canonical/go-dqlite/v3/driver"

	"gpuworks.ai/gpuworks/internal/server/cluster/identity"
	"gpuworks.ai/gpuworks/internal/server/cluster/storagetier"
)

type databaseRuntime struct {
	cfg          DatabaseConfig
	process      *helperProcess
	self         client.NodeInfo
	tier         storagetier.Tier
	dial         func(context.Context, string) (net.Conn, error)
	localDial    func(context.Context, string) (net.Conn, error)
	members      directoryMembers
	normalDriver *driver.Driver
	localDriver  *driver.Driver
	leaderLog    client.LogFunc
	stopQuery    context.CancelFunc
	queried      chan struct{}
	catchUpDone  chan struct{}
	connTracker  *leaderConnTracker
	localTracker *leaderConnTracker
}

func (r *databaseRuntime) startPollers() {
	queryCtx, stopQuery := context.WithCancel(context.Background())
	r.stopQuery = stopQuery
	r.queried = make(chan struct{})
	r.catchUpDone = make(chan struct{})
	go func() {
		defer close(r.queried)
		queryNodeLeader(queryCtx, r.self, r.localDial, r.process.leadership)
	}()
	go func() {
		defer close(r.catchUpDone)
		queryNodeCatchUp(queryCtx, r.self, r.members, r.localDial, r.dial, r.process.leadership)
	}()
}

func (r *databaseRuntime) stopPollers() {
	if r == nil || r.stopQuery == nil {
		return
	}
	r.stopQuery()
	<-r.queried
	<-r.catchUpDone
}

type databaseHotSwap struct {
	mu            sync.Mutex
	swapDone      chan struct{}
	swapBarrier   *swapBarrier
	swapGen       *atomic.Uint64
	rt            atomic.Pointer[databaseRuntime]
	normalConn    *transactionSQLConnector
	readConn      *transactionSQLConnector
	readinessConn *transactionSQLConnector
	localConn     *transactionSQLConnector
	clusterStop   *StopDeadline
	localStop     *StopDeadline
	policyOwner   *identity.RuntimeTransportPolicy
}

func (h *databaseHotSwap) current() *databaseRuntime { return h.rt.Load() }

func (h *databaseHotSwap) installRuntime(d *Database, next *databaseRuntime, owner *identity.RuntimeTransportPolicy, clusterID, caFingerprint, keyFingerprint string) error {
	openNormal := func() (sqldriver.Connector, error) {
		return next.normalDriver.OpenConnector(next.cfg.Name)
	}
	normalConnector, err := openNormal()
	if err != nil {
		return err
	}
	readConnector, err := openNormal()
	if err != nil {
		return err
	}
	readinessConnector, err := openNormal()
	if err != nil {
		return err
	}
	openLocal := func() (sqldriver.Connector, error) {
		return next.localDriver.OpenConnector(next.cfg.Name)
	}
	localConnector, err := openLocal()
	if err != nil {
		return err
	}
	h.normalConn.replaceConnector(normalConnector, openNormal, next.process.leadership)
	h.readConn.replaceConnector(readConnector, openNormal, next.process.leadership)
	h.readinessConn.replaceConnector(readinessConnector, openNormal, next.process.leadership)
	h.localConn.replaceConnector(localConnector, openLocal, nil)
	h.policyOwner = owner
	h.rt.Store(next)
	d.hotLeadership.Store(next.process.leadership)
	d.metaMu.Lock()
	d.Address = next.self.Address
	d.transportPolicy = owner
	d.transportClusterID = clusterID
	d.transportCAFingerprint = caFingerprint
	d.transportKeyFingerprint = keyFingerprint
	d.metaMu.Unlock()
	if next.process.cmd != nil && next.process.cmd.Process != nil {
		databaseHelperPIDs.Store(d, next.process.cmd.Process.Pid)
	}
	return nil
}

func startDatabaseRuntime(ctx context.Context, cfg DatabaseConfig) (_ *databaseRuntime, err error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The child records its identity in this directory and does not create it.
	if err := os.MkdirAll(cfg.Dir, 0700); err != nil {
		return nil, err
	}
	args := []string{"--dir", cfg.Dir, "--address", cfg.Address}
	if cfg.ListenTLS != nil {
		if cfg.TransportPolicyPath == "" {
			return nil, errors.New("database transport over TLS requires a transport policy file")
		}
		tlsDir, err := writeHelperTLS(cfg)
		if err != nil {
			return nil, err
		}
		socket, err := databaseUnixSocket(cfg.Dir)
		if err != nil {
			return nil, fmt.Errorf("database transport directory: %w", err)
		}
		// Independent clusters share a bootstrap ID; the native endpoint must be
		// scoped to storage.
		args = append(args,
			"--cert", filepath.Join(tlsDir, "cert.pem"),
			"--key", filepath.Join(tlsDir, "key.pem"),
			"--ca", filepath.Join(tlsDir, "ca.pem"),
			"--policy", cfg.TransportPolicyPath,
			"--unix", socket)
	}
	if len(cfg.Seeds) != 0 {
		args = append(args, "--seeds", strings.Join(cfg.Seeds, ","))
	}
	tier := cfg.storageTier()
	args = append(args, storageTierArguments(tier)...)
	process, info, err := startHelperUntilReadyAs(ctx, args, cfg.RunAs, cfg.stallWindow())
	if err != nil {
		return nil, fmt.Errorf("start dqlite: %w", helperJoinRefusal(err))
	}
	defer func() {
		if err != nil {
			_ = process.stop(0)
		}
	}()
	if info.Address != cfg.Address {
		return nil, fmt.Errorf("stored database address %q differs from configured address %q", info.Address, cfg.Address)
	}
	shortest, longest := tier.ElectionTimer()
	slog.Info("database node started", "storage_tier", string(tier), "network_latency_ms", tier.NetworkLatency().Milliseconds(), "election_timer_min_ms", shortest.Milliseconds(), "election_timer_max_ms", longest.Milliseconds())
	self := client.NodeInfo{ID: info.ID, Address: info.Address, Role: client.Voter}
	process.leadership.setSelf(info.ID, info.Address)
	// The child accepts its private socket only from itself, so every
	// connection from this process uses the member address.
	dial := func(ctx context.Context, address string) (net.Conn, error) {
		return dialMember(ctx, cfg.DialTLS, address)
	}
	connTracker := newLeaderConnTracker(process.leadership)
	sqlDial := connTracker.dialFunc(dial)
	localDial := func(ctx context.Context, address string) (net.Conn, error) {
		// The driver also dials addresses learned during leader discovery, so
		// restricting only the initial seed list would not fence scheduling.
		if address != info.Address {
			return nil, fmt.Errorf("scheduling database rejects remote address %q", address)
		}
		return dial(ctx, address)
	}
	localTracker := newLeaderConnTracker(nil)
	localSQLDial := localTracker.dialFunc(func(ctx context.Context, address string) (net.Conn, error) {
		return dialQuorumSQLSocket(ctx, address, localDial)
	})
	// Ordinary requests follow the leader on any recorded member.
	members := directoryMembers{dir: cfg.Dir, self: self, seeds: append([]string(nil), cfg.Seeds...), leadership: process.leadership}
	normalLog := newRateLimitedDriverLogFunc("normal", info.ID, info.Address, nil, dqliteDriverLogInterval, nil)
	localLog := newRateLimitedDriverLogFunc("local", info.ID, info.Address, nil, dqliteDriverLogInterval, nil)
	leaderLog := newRateLimitedDriverLogFunc("leader", info.ID, info.Address, nil, dqliteDriverLogInterval, nil)
	normalDriver, err := driver.New(members, driver.WithDialFunc(sqlDial), driver.WithLogFunc(normalLog))
	if err != nil {
		return nil, err
	}
	localSeeds := client.NewInmemNodeStore()
	if err := localSeeds.Set(ctx, []client.NodeInfo{self}); err != nil {
		return nil, err
	}
	localDriver, err := driver.New(localSeeds, driver.WithDialFunc(localSQLDial), driver.WithLogFunc(localLog))
	if err != nil {
		return nil, err
	}
	return &databaseRuntime{
		cfg:          cfg,
		process:      process,
		self:         self,
		tier:         tier,
		dial:         dial,
		localDial:    localDial,
		members:      members,
		normalDriver: normalDriver,
		localDriver:  localDriver,
		leaderLog:    leaderLog,
		connTracker:  connTracker,
		localTracker: localTracker,
	}, nil
}
