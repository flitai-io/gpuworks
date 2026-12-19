package obsfan

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"gpuworks.ai/gpuworks/internal/server/memberdata"
	"gpuworks.ai/gpuworks/internal/server/obsreplica"
)

// restoredSyntheticBit marks a synthetic member ID allocated when a restored
// pre-restore replica's archived origin ID happens to equal a live member ID
// (e.g., backup taken on member 2 whose restored seed ID is 1, or a member
// that rejoined from an empty data directory and received the same Raft ID).
const restoredSyntheticBit uint64 = 1 << 62

const restoredMemberPrefix = "restored-member-"

const (
	defaultPeerInventoryTTL = 10 * time.Second
	peerInventoryAskTimeout = 2 * time.Second
)

// replicaHolder names the single best holder (local when Peer == nil, or a
// surviving peer when Peer != nil) of one shadow replica origin.
type replicaHolder struct {
	OriginID    uint64
	Peer        *memberdata.Member // nil means local r.Replicas
	WatermarkMS int64
	Restored    bool
}

func betterHolder(a, b replicaHolder) bool {
	if a.WatermarkMS != b.WatermarkMS {
		return a.WatermarkMS > b.WatermarkMS
	}
	// Prefer local on equal watermark.
	if (a.Peer == nil) != (b.Peer == nil) {
		return a.Peer == nil
	}
	if a.Peer != nil && b.Peer != nil {
		return a.Peer.ID < b.Peer.ID
	}
	return false
}

type replicaPlan struct {
	reader    *Reader
	storeName string

	mu          sync.RWMutex
	members     []memberdata.Member
	direct      map[uint64]replicaHolder // synthetic or departed Member.ID -> chosen holder
	liveHolders map[uint64]replicaHolder // live Member.ID -> highest-watermark non-restored holder
	fallbacks   map[uint64]replicaHolder // live Member.ID that failed round 1 -> locked fallback holder
}

func (p *replicaPlan) directHolder(memberID uint64) (replicaHolder, bool) {
	if p == nil {
		return replicaHolder{}, false
	}
	p.mu.RLock()
	h, ok := p.direct[memberID]
	p.mu.RUnlock()
	return h, ok
}

func (p *replicaPlan) activeFallback(memberID uint64) (replicaHolder, bool) {
	if p == nil {
		return replicaHolder{}, false
	}
	p.mu.RLock()
	h, ok := p.fallbacks[memberID]
	p.mu.RUnlock()
	return h, ok
}

// resolveFallback picks the single surviving holder (local or remote peer)
// with the highest watermark for an offline live memberID (excluding .restored
// prior-generation archives) and locks it for subsequent pagination rounds.
func (p *replicaPlan) resolveFallback(ctx context.Context, memberID uint64) (replicaHolder, bool) {
	if p == nil || p.reader == nil || p.reader.Replicas == nil || memberID == 0 {
		return replicaHolder{}, false
	}
	p.mu.RLock()
	if h, ok := p.fallbacks[memberID]; ok {
		p.mu.RUnlock()
		return h, true
	}
	if h, ok := p.liveHolders[memberID]; ok {
		p.mu.RUnlock()
		p.mu.Lock()
		p.fallbacks[memberID] = h
		p.mu.Unlock()
		return h, true
	}
	members := slices.Clone(p.members)
	p.mu.RUnlock()

	// Refresh peer inventory once on live-peer failure in case a buddy caught
	// up after the last cache window.
	p.reader.invalidatePeerInventory()
	peerInv := p.reader.peerInventory(ctx, members, true)
	best, ok := pickBestLiveHolder(p.reader.Replicas, peerInv, members, p.storeName, memberID)
	if !ok {
		return replicaHolder{}, false
	}
	p.mu.Lock()
	p.liveHolders[memberID] = best
	p.fallbacks[memberID] = best
	p.mu.Unlock()
	return best, true
}

func (r *Reader) inventoryTTL() time.Duration {
	if r.invTTLOverride > 0 {
		return r.invTTLOverride
	}
	return defaultPeerInventoryTTL
}

func (r *Reader) invalidatePeerInventory() {
	r.invMu.Lock()
	r.invFetchedAt = time.Time{}
	r.invMu.Unlock()
}

func membersCacheKey(members []memberdata.Member) string {
	ids := make([]uint64, 0, len(members))
	for _, m := range members {
		if m.ID != 0 {
			ids = append(ids, m.ID)
		}
	}
	slices.Sort(ids)
	var b strings.Builder
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatUint(id, 10))
	}
	return b.String()
}

func (r *Reader) peerInventory(ctx context.Context, members []memberdata.Member, force bool) map[uint64][]obsreplica.OriginInventory {
	if r == nil || r.Ask == nil || len(members) == 0 {
		return nil
	}
	key := membersCacheKey(members)
	now := time.Now().UTC()

	r.invMu.Lock()
	if !force && r.invPeers != nil && r.invMembersKey == key && now.Sub(r.invFetchedAt) < r.inventoryTTL() {
		cached := r.invPeers
		r.invMu.Unlock()
		return cached
	}
	r.invMu.Unlock()

	var peers []memberdata.Member
	for _, m := range members {
		if !m.Self && m.ID != 0 {
			peers = append(peers, m)
		}
	}
	if len(peers) == 0 {
		return nil
	}

	results := make([][]obsreplica.OriginInventory, len(peers))
	var wg sync.WaitGroup
	for i, peer := range peers {
		wg.Add(1)
		go func(idx int, p memberdata.Member) {
			defer wg.Done()
			qCtx, cancel := context.WithTimeout(ctx, peerInventoryAskTimeout)
			defer cancel()
			raw, err := r.Ask(qCtx, p, ReplicaInventoryModule, nil)
			if err != nil || len(raw) == 0 {
				return
			}
			var inv []obsreplica.OriginInventory
			if err := json.Unmarshal(raw, &inv); err == nil {
				results[idx] = inv
			}
		}(i, peer)
	}
	wg.Wait()

	fresh := make(map[uint64][]obsreplica.OriginInventory, len(peers))
	for i, peer := range peers {
		if len(results[i]) > 0 {
			fresh[peer.ID] = results[i]
		}
	}

	r.invMu.Lock()
	r.invPeers = fresh
	r.invMembersKey = key
	r.invFetchedAt = now
	r.invMu.Unlock()
	return fresh
}

func pickBestLiveHolder(local *obsreplica.Pool, peerInv map[uint64][]obsreplica.OriginInventory, members []memberdata.Member, storeName string, originID uint64) (replicaHolder, bool) {
	var best replicaHolder
	found := false
	consider := func(cand replicaHolder) {
		if !found || betterHolder(cand, best) {
			best = cand
			found = true
		}
	}
	if local != nil {
		for _, item := range local.Inventory() {
			if item.OriginID == originID && item.Store == storeName && !item.Restored {
				consider(replicaHolder{OriginID: originID, WatermarkMS: item.WatermarkMS})
			}
		}
	}
	peerByID := make(map[uint64]memberdata.Member, len(members))
	for _, m := range members {
		if !m.Self && m.ID != 0 {
			peerByID[m.ID] = m
		}
	}
	for pid, items := range peerInv {
		if pid == originID {
			continue
		}
		peer, ok := peerByID[pid]
		if !ok {
			continue
		}
		for _, item := range items {
			if item.OriginID == originID && item.Store == storeName && !item.Restored {
				pCopy := peer
				consider(replicaHolder{OriginID: originID, Peer: &pCopy, WatermarkMS: item.WatermarkMS})
			}
		}
	}
	return best, found
}

func pickBestAnyHolder(peerInv map[uint64][]obsreplica.OriginInventory, members []memberdata.Member, storeName string, originID uint64, restored bool) (replicaHolder, bool) {
	peerByID := make(map[uint64]memberdata.Member, len(members))
	for _, m := range members {
		if !m.Self && m.ID != 0 {
			peerByID[m.ID] = m
		}
	}
	var best replicaHolder
	found := false
	for pid, items := range peerInv {
		peer, ok := peerByID[pid]
		if !ok {
			continue
		}
		for _, item := range items {
			if item.OriginID == originID && item.Store == storeName && item.Restored == restored {
				pCopy := peer
				cand := replicaHolder{OriginID: originID, Peer: &pCopy, WatermarkMS: item.WatermarkMS, Restored: restored}
				if !found || betterHolder(cand, best) {
					best = cand
					found = true
				}
			}
		}
	}
	return best, found
}

// membersWithReplicas returns a MemberList that includes live cluster members
// plus any local or peer-held obs-replicas/<originID>/ databases for origins
// not currently in the live membership (or restored pre-restore archives whose
// archived ID collides with a live member ID). Live members that have a
// non-restored replica are NOT duplicated: their live primary is asked first
// and the highest-watermark shadow replica (local or on a surviving peer) is
// queried only if the live member fails to answer (ADR 0155 decision 2).
func (r *Reader) membersWithReplicas(storeName string) (memberdata.MemberList, *replicaPlan) {
	if r.Replicas == nil {
		return r.Members, nil
	}
	plan := &replicaPlan{
		reader:      r,
		storeName:   storeName,
		direct:      map[uint64]replicaHolder{},
		liveHolders: map[uint64]replicaHolder{},
		fallbacks:   map[uint64]replicaHolder{},
	}
	list := func(ctx context.Context) ([]memberdata.Member, error) {
		var base []memberdata.Member
		if r.Members != nil {
			var err error
			base, err = r.Members(ctx)
			if err != nil {
				return nil, err
			}
		}
		localInv := r.Replicas.Inventory()
		peerInv := r.peerInventory(ctx, base, false)

		peerByID := make(map[uint64]memberdata.Member, len(base))
		liveIDs := make(map[uint64]bool, len(base))
		hasSelf := false
		for _, m := range base {
			if m.ID != 0 {
				liveIDs[m.ID] = true
				if !m.Self {
					peerByID[m.ID] = m
				}
			}
			if m.Self {
				hasSelf = true
			}
		}

		// Collect best holder per (originID, restored).
		type originKey struct {
			originID uint64
			restored bool
		}
		bestByKey := map[originKey]replicaHolder{}
		consider := func(item obsreplica.OriginInventory, peer *memberdata.Member) {
			if item.Store != storeName || item.OriginID == 0 {
				return
			}
			key := originKey{originID: item.OriginID, restored: item.Restored}
			cand := replicaHolder{
				OriginID:    item.OriginID,
				Peer:        peer,
				WatermarkMS: item.WatermarkMS,
				Restored:    item.Restored,
			}
			if cur, exists := bestByKey[key]; !exists || betterHolder(cand, cur) {
				bestByKey[key] = cand
			}
		}
		for _, item := range localInv {
			consider(item, nil)
		}
		for pid, items := range peerInv {
			peer, ok := peerByID[pid]
			if !ok {
				continue
			}
			for _, item := range items {
				pCopy := peer
				consider(item, &pCopy)
			}
		}

		if len(bestByKey) == 0 {
			plan.mu.Lock()
			plan.members = slices.Clone(base)
			plan.mu.Unlock()
			return base, nil
		}

		out := make([]memberdata.Member, 0, len(base)+len(bestByKey)+1)
		out = append(out, base...)
		if !hasSelf {
			out = append([]memberdata.Member{{Self: true}}, out...)
		}

		// Deterministic ordering by originID, then non-restored before restored.
		keys := make([]originKey, 0, len(bestByKey))
		for k := range bestByKey {
			keys = append(keys, k)
		}
		slices.SortFunc(keys, func(a, b originKey) int {
			if a.originID != b.originID {
				if a.originID < b.originID {
					return -1
				}
				return 1
			}
			if a.restored != b.restored {
				if !a.restored {
					return -1
				}
				return 1
			}
			return 0
		})

		addedDeparted := map[uint64]bool{}
		plan.mu.Lock()
		plan.members = slices.Clone(base)
		for _, k := range keys {
			holder := bestByKey[k]
			if !liveIDs[k.originID] {
				// Departed member: query once using the single highest-watermark holder.
				if addedDeparted[k.originID] {
					continue
				}
				addedDeparted[k.originID] = true
				out = append(out, memberdata.Member{
					ID:   k.originID,
					Name: memberdata.MemberName(k.originID, ""),
				})
				plan.direct[k.originID] = holder
				continue
			}
			if k.restored {
				synthID := restoredSyntheticBit | k.originID
				out = append(out, memberdata.Member{
					ID:   synthID,
					Name: fmt.Sprintf("%s%d", restoredMemberPrefix, k.originID),
				})
				plan.direct[synthID] = holder
				continue
			}
			// Live member's non-restored shadow replica: keep as fallback only!
			plan.liveHolders[k.originID] = holder
		}
		plan.mu.Unlock()
		return out, nil
	}
	return list, plan
}

// parseReplicaMemberName parses a synthetic replica member name ("member-<id>"
// or "restored-member-<id>") back into its positive origin ID.
func parseReplicaMemberName(name string) (uint64, bool) {
	var raw string
	switch {
	case strings.HasPrefix(name, restoredMemberPrefix):
		raw = strings.TrimPrefix(name, restoredMemberPrefix)
	case strings.HasPrefix(name, "member-"):
		raw = strings.TrimPrefix(name, "member-")
	default:
		return 0, false
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 || strconv.FormatUint(id, 10) != raw {
		return 0, false
	}
	return id, true
}
