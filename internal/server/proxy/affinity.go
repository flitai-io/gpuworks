package proxy

import (
	"bufio"
	"encoding/json"
	"hash/fnv"
	"io"
	"net/http"
	"sort"
	"strings"
)

func affinityKey(r *http.Request) string {
	if key := strings.TrimSpace(r.Header.Get("X-GPUWorks-Affinity-Key")); key != "" {
		r.Header.Del("X-GPUWorks-Affinity-Key")
		return key
	}
	if r.GetBody == nil {
		return ""
	}
	body, err := r.GetBody()
	if err != nil {
		return ""
	}
	defer body.Close()
	return affinityKeyJSON(body)
}

func affinityKeyJSON(source io.Reader) string {
	dec := json.NewDecoder(bufio.NewReader(source))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return ""
	}
	var fallback string
	for dec.More() {
		keyToken, err := dec.Token()
		key, ok := keyToken.(string)
		if err != nil || !ok {
			return ""
		}
		switch key {
		case "messages":
			if value, ok := affinityMessages(dec); ok {
				return value
			}
		case "prompt", "input":
			var raw json.RawMessage
			if dec.Decode(&raw) != nil {
				return ""
			}
			if len(raw) > 4<<10 {
				raw = raw[:4<<10]
			}
			if fallback == "" {
				fallback = string(raw)
			}
		default:
			if skipJSONValue(dec) != nil {
				return ""
			}
		}
	}
	return fallback
}

func affinityMessages(dec *json.Decoder) (string, bool) {
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('[') {
		return "", false
	}
	var out []byte
	for dec.More() {
		var item json.RawMessage
		if err := dec.Decode(&item); err != nil {
			return "", false
		}
		out = append(out, item...)
		var role struct {
			Role string `json:"role"`
		}
		_ = json.Unmarshal(item, &role)
		if strings.EqualFold(role.Role, "user") || len(out) >= 64<<10 {
			if len(out) > 64<<10 {
				out = out[:64<<10]
			}
			return string(out), true
		}
	}
	return string(out), true
}

func skipJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok || (delim != '{' && delim != '[') {
		return nil
	}
	for dec.More() {
		if delim == '{' {
			if _, err := dec.Token(); err != nil {
				return err
			}
		}
		if err := skipJSONValue(dec); err != nil {
			return err
		}
	}
	_, err = dec.Token()
	return err
}

func fnv64(data []byte) uint64 { h := fnv.New64a(); _, _ = h.Write(data); return h.Sum64() }
func mix64(x uint64) uint64 {
	x ^= x >> 30
	x *= 0xbf58476d1ce4e5b9
	x ^= x >> 27
	x *= 0x94d049bb133111eb
	return x ^ (x >> 31)
}

// pickAffinity leases the candidate key ranks first that is not cooling
// down, loaded well above the average, at or over its soft cap (an
// administrator's limit, a slow start ramp) or slow; else the least loaded
// by pick's score of those not cooling down and under their soft cap; else
// the least loaded of all. For adm only among those with a free run slot,
// busy as for pick.
//
// Load is pick's: in-flight cost over capacity (routing_cost.go). A replica
// is loaded well above the average when taking this request would bring it
// past 1.5 times the deployment's load with the request placed, and past
// affinityFloor units of its own: a quiet deployment keeps a key on one
// replica. The average counts every eligible candidate not cooling down, so
// a full one still weighs on it.
func (b *balancer) pickAffinity(candidates []candidate, key string, excluded map[string]bool, online func(string) bool, adm admission) (l *lease, busy bool) {
	if strings.TrimSpace(key) == "" {
		return b.pick(candidates, excluded, online, adm)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.clock()
	type scored struct {
		c     candidate
		score uint64
	}
	capacity := replicaCapacity(candidates)
	items := make([]scored, 0, len(candidates))
	totalLoad, totalCapacity := 0.0, 0.0
	for _, c := range candidates {
		if excluded[c.instanceUUID] || (online != nil && !online(c.nodeUUID)) {
			continue
		}
		s := b.state(c.instanceUUID)
		if !now.Before(s.cooldownUntil) {
			totalLoad += s.cost
			totalCapacity += capacity.of(c)
		}
		if !b.hasRoom(c, adm) {
			busy = true
			continue
		}
		uuidHash := c.uuidHash
		if uuidHash == 0 {
			uuidHash = fnv64([]byte(c.instanceUUID))
		}
		items = append(items, scored{c, mix64(fnv64([]byte(key)) ^ uuidHash)})
	}
	if len(items) == 0 {
		return nil, busy
	}
	sort.Slice(items, func(i, j int) bool { return items[i].score > items[j].score })
	average := 0.0
	if totalCapacity > 0 {
		average = (totalLoad + adm.weight()) / totalCapacity
	}
	busiest := b.busiest(candidates)
	warm := func(item scored) bool {
		s := b.state(item.c.instanceUUID)
		if now.Before(s.cooldownUntil) {
			return false
		}
		cap, _ := b.softCap(item.c, s, capacity, busiest, now)
		return cap == 0 || s.inflight.total < cap
	}
	// overloaded counts requests for the floor and cost for the comparison:
	// a long prompt costs the most a request can, so a cost floor would let
	// one such request in flight push the next turn of its conversation off
	// the replica holding its prefix.
	overloaded := func(item scored) bool {
		s := b.state(item.c.instanceUUID)
		after := s.cost + adm.weight()
		return s.inflight.total >= affinityFloor && after/capacity.of(item.c) > 1.5*average
	}
	for _, item := range items {
		s := b.state(item.c.instanceUUID)
		if warm(item) && !overloaded(item) && keepFraction(item.c, s) == 1 {
			return b.take(item.c, adm), false
		}
	}
	best := -1
	for i, item := range items {
		if warm(item) && (best < 0 || b.score(item.c, capacity, adm) < b.score(items[best].c, capacity, adm)) {
			best = i
		}
	}
	if best < 0 {
		best = 0
		for i, item := range items[1:] {
			if b.score(item.c, capacity, adm) < b.score(items[best].c, capacity, adm) {
				best = i + 1
			}
		}
	}
	return b.take(items[best].c, adm), false
}

func (p *Proxy) affinityKey(modelName string, r *http.Request) string {
	// The explicit header is cheap to inspect and must always be stripped, even
	// when the selected deployment does not use prefix affinity.
	if strings.TrimSpace(r.Header.Get("X-GPUWorks-Affinity-Key")) != "" {
		return affinityKey(r)
	}
	if p.routes == nil || !p.routes.needsAffinity(requestTenant(r.Context()), modelName) {
		return ""
	}
	return affinityKey(r)
}
