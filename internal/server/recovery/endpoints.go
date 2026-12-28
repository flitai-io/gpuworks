package recovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/provider"
	"gpuworks.ai/gpuworks/internal/server/recovery/recmodel"
)

// syncTTL is how long one provider listing serves every node of that
// provider in a recovery round, so a round with many offline nodes on one
// account lists it once.
const syncTTL = 30 * time.Second

// syncFlightTimeout bounds a single detached provider listing flight so it can
// never run unbounded if callers linger without a deadline.
const syncFlightTimeout = 2 * time.Minute

type cachedSync struct {
	at        time.Time
	instances []provider.Instance
	err       error
}

type syncFlightKey struct {
	providerID uint
	operator   bool
}

type syncFlight struct {
	done      chan struct{}
	cancel    context.CancelFunc
	waiters   int
	instances []provider.Instance
	err       error
}

// syncCache memoizes ProviderSyncer.Sync per provider for syncTTL and
// coalesces concurrent misses per (provider, operator) off-lock.
type syncCache struct {
	mu       sync.Mutex
	entries  map[uint]cachedSync
	inflight map[syncFlightKey]*syncFlight
}

func (r *Recoverer) syncProvider(ctx context.Context, providerID uint) ([]provider.Instance, error) {
	return r.syncProviderOn(ctx, r.providers, providerID, false)
}

func (r *Recoverer) syncProviderOn(ctx context.Context, providers ProviderSyncer, providerID uint, bypassErrCache bool) ([]provider.Instance, error) {
	key := syncFlightKey{providerID: providerID, operator: bypassErrCache}
	r.syncs.mu.Lock()
	if entry, ok := r.syncs.entries[providerID]; ok && r.now().Sub(entry.at) < syncTTL && (!bypassErrCache || entry.err == nil) {
		r.syncs.mu.Unlock()
		return entry.instances, entry.err
	}
	if err := ctx.Err(); err != nil {
		r.syncs.mu.Unlock()
		return nil, err
	}
	flight := r.syncs.inflight[key]
	if flight == nil {
		if r.syncs.inflight == nil {
			r.syncs.inflight = map[syncFlightKey]*syncFlight{}
		}
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), syncFlightTimeout)
		flight = &syncFlight{
			done:    make(chan struct{}),
			cancel:  cancel,
			waiters: 1,
		}
		r.syncs.inflight[key] = flight
		tracked := !key.operator
		if tracked {
			r.wg.Add(1)
		}
		r.syncs.mu.Unlock()
		go r.runProviderSync(flightCtx, flight, providers, key, tracked)
	} else {
		flight.waiters++
		r.syncs.mu.Unlock()
	}

	select {
	case <-flight.done:
		return flight.instances, flight.err
	case <-ctx.Done():
		r.syncs.mu.Lock()
		flight.waiters--
		if flight.waiters == 0 {
			if r.syncs.inflight[key] == flight {
				delete(r.syncs.inflight, key)
			}
			flight.cancel()
		}
		r.syncs.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (r *Recoverer) runProviderSync(flightCtx context.Context, flight *syncFlight, providers ProviderSyncer, key syncFlightKey, tracked bool) {
	if tracked {
		defer r.wg.Done()
	}
	var (
		instances []provider.Instance
		err       error
		completed bool
	)
	defer func() {
		if !completed {
			err = errors.New("recovery: provider sync panicked")
		}
		stale := r.store != nil && r.store.IsStaleSchedulingGeneration(err)
		r.syncs.mu.Lock()
		if r.syncs.inflight[key] == flight {
			delete(r.syncs.inflight, key)
		}
		if completed && !errors.Is(err, context.Canceled) && !stale && flightCtx.Err() == nil {
			now := r.now()
			existing, hasExisting := r.syncs.entries[key.providerID]
			if !hasExisting || err == nil || existing.err != nil || now.Sub(existing.at) >= syncTTL {
				if r.syncs.entries == nil {
					r.syncs.entries = map[uint]cachedSync{}
				}
				r.syncs.entries[key.providerID] = cachedSync{at: now, instances: instances, err: err}
			}
		}
		flight.instances, flight.err = instances, err
		close(flight.done)
		r.syncs.mu.Unlock()
		flight.cancel()
	}()
	instances, err = providers.Sync(flightCtx, key.providerID)
	completed = true
}

// refreshProviderEndpointsOn rereads, for a node on a provider instance, what a
// migration or a configuration change of that instance may have renumbered
// (RunPod renumbers every mapping of a pod whose configuration is edited; a
// plain restart keeps them): the SSH endpoint recovery
// logs in through and, for an agent the server dials, the address its
// listen port is mapped to. It reports whether that address changed: the
// server then dials it again before recovery logs in to the host.
func (r *Recoverer) refreshProviderEndpointsOn(ctx context.Context, st Store, providers ProviderSyncer, node *recmodel.Node, bypassErrCache bool) (bool, error) {
	if providers == nil {
		return false, nil
	}
	linked, err := st.ProviderInstanceForNode(node.ID)
	if errors.Is(err, recmodel.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if node.HasSSHCredential {
		if err := r.refreshSSHEndpointOn(ctx, st, providers, node, linked, bypassErrCache); err != nil {
			r.log.Warn("refresh provider SSH endpoint failed", "node", node.UUID, "err", err)
		}
	}
	if node.ConnectMode != "server_dial" {
		return false, nil
	}
	address, err := providers.ServerDialAddress(ctx, linked.ProviderID, linked.ExternalID, node.ServerDialListen)
	if errors.Is(err, provider.ErrUnsupported) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read the agent's mapped address: %w", err)
	}
	if strings.TrimSpace(address) == "" || address == node.ServerDialAddress {
		return false, nil
	}
	if err := st.SetNodeServerDialAddress(node.UUID, address); err != nil {
		return false, err
	}
	r.log.Info("provider moved a server_dial agent; dialing its new address", "node", node.UUID, "from", node.ServerDialAddress, "to", address)
	node.ServerDialAddress = address
	if r.hub != nil {
		r.hub.ResetServerDialBackoff(node.UUID)
	}
	return true, nil
}

// refreshSSHEndpointOn points the node's SSH credential at the instance's
// current endpoint when the stored one is no longer among the instance's
// SSH endpoints (a renumbered port); the user and secrets stay.
func (r *Recoverer) refreshSSHEndpointOn(ctx context.Context, st Store, providers ProviderSyncer, node *recmodel.Node, linked *recmodel.ProviderInstance, bypassErrCache bool) error {
	instances, err := r.syncProviderOn(ctx, providers, linked.ProviderID, bypassErrCache)
	if err != nil {
		return err
	}
	var inst *provider.Instance
	for i := range instances {
		if instances[i].ExternalID == linked.ExternalID {
			inst = &instances[i]
			break
		}
	}
	if inst == nil {
		return nil
	}
	// The listing may omit the connection data (a RunPod pod's list carries
	// no direct SSH endpoint at all), so what the provider says about this
	// instance itself decides where it is reached.
	if detail, err := providers.InstanceDetail(ctx, linked.ProviderID, linked.ExternalID); err == nil {
		if _, err := provider.SSHInstallCandidates(detail, "auto"); err == nil {
			inst = &detail
		}
	} else if !errors.Is(err, provider.ErrUnsupported) {
		r.log.Warn("read provider instance detail failed", "node", node.UUID, "err", err)
	}
	credential, secrets, err := st.GetNodeSSHCredential(node.UUID)
	if err != nil {
		return err
	}
	for _, connection := range inst.SSHConnections {
		if provider.IsSSHConnection(connection) && connection.Host == credential.Host && connection.Port == credential.Port {
			return nil
		}
	}
	candidates, err := provider.SSHInstallCandidates(*inst, "auto")
	if err != nil {
		return nil //nolint:nilerr // Optional refresh retains the existing credential endpoint when no candidates are available.
	}
	for _, connection := range candidates {
		if !provider.IsSSHConnection(connection) || strings.TrimSpace(connection.Host) == "" || connection.Port == 0 {
			continue
		}
		if err := st.SetNodeSSHCredential(node.UUID, connection.Host, connection.Port, credential.User, secrets); err != nil {
			return err
		}
		r.log.Info("provider renumbered a node's SSH endpoint", "node", node.UUID, "from", fmt.Sprintf("%s:%d", credential.Host, credential.Port), "to", fmt.Sprintf("%s:%d", connection.Host, connection.Port))
		return nil
	}
	return nil
}
