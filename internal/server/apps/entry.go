package apps

import (
	"errors"
	"sync"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// EntryTarget is what a web entry needs to reach an instance's interface:
// its node, its web port there, its generation (whatever the entry bound to
// an older one ends with it), its app's entry mode, and whether it is meant
// to run and was last seen running.
type EntryTarget struct {
	ID         string
	Name       string
	NodeUUID   string
	WebPort    int
	Generation int64
	Mode       string
	Running    bool
	// Workspace is set when the entry port serves an http port of a
	// workspace (ADR 0121): ID is then the workspace's ID (the entry
	// cookie's), Name the owning instance's name, Owner the owning
	// instance's ID (whose identity secret signs the identity header),
	// PortName the port's name and WebPort its host port on the node.
	Workspace bool
	Owner     string
	PortName  string
}

// IdentityOwner is the instance whose identity secret signs the identity
// header of a request through this entry.
func (t EntryTarget) IdentityOwner() string {
	if t.Workspace {
		return t.Owner
	}
	return t.ID
}

// entryCacheMax bounds the entries kept; past it the cache starts over.
const entryCacheMax = 4096

// entryCache keeps the entry lookups, each valid until the app topic moves
// on (a change to any instance or app), so a lookup on every request of an
// entry costs an atomic read once warm.
type entryCache struct {
	mu     sync.Mutex
	byName map[string]cachedEntry
	byPort map[int]cachedEntry
}

type cachedEntry struct {
	target     EntryTarget
	generation uint64
}

func (c *entryCache) get(name string, port int, generation uint64) (EntryTarget, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	got, ok := c.byName[name]
	if port > 0 {
		got, ok = c.byPort[port]
	}
	if !ok || got.generation != generation {
		return EntryTarget{}, false
	}
	return got.target, true
}

func (c *entryCache) put(name string, port int, target EntryTarget, generation uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byName == nil || len(c.byName)+len(c.byPort) >= entryCacheMax {
		c.byName, c.byPort = map[string]cachedEntry{}, map[int]cachedEntry{}
	}
	entry := cachedEntry{target: target, generation: generation}
	if port > 0 {
		c.byPort[port] = entry
	} else {
		c.byName[name] = entry
	}
}

// Forget drops every cached lookup.
func (c *entryCache) Forget() {
	c.mu.Lock()
	c.byName, c.byPort = nil, nil
	c.mu.Unlock()
}

// EntryByName resolves an instance by name for its web entry. It is cheap
// enough to call on every request: the answer is cached until any app or
// instance changes.
func (s *Service) EntryByName(name string) (EntryTarget, bool) {
	return s.entry(name, 0, func() (EntryTarget, error) {
		return s.readEntry(func() (approw.Instance, error) { return s.store.AppInstanceByName(name) })
	})
}

// EntryByPort resolves the instance an entry port is assigned to, as
// EntryByName does.
func (s *Service) EntryByPort(port int) (EntryTarget, bool) {
	if port <= 0 {
		return EntryTarget{}, false
	}
	return s.entry("", port, func() (EntryTarget, error) {
		target, err := s.readEntry(func() (approw.Instance, error) { return s.store.AppInstanceByEntryPort(port) })
		if errors.Is(err, approw.ErrNotFound) {
			// Not an instance's: perhaps a workspace port's (ADR 0121).
			return s.workspaceEntry(port)
		}
		return target, err
	})
}

func (s *Service) entry(name string, port int, read func() (EntryTarget, error)) (EntryTarget, bool) {
	var generation uint64
	if s.bus != nil {
		generation = s.bus.Generation(approw.Topic)
	}
	if target, ok := s.entries.get(name, port, generation); ok {
		return target, target.ID != ""
	}
	target, err := read()
	if err != nil && !errors.Is(err, approw.ErrNotFound) {
		// A failed read is not cached: the next request reads again.
		s.log.Warn("app entry lookup failed", "name", name, "port", port, "err", err)
		return EntryTarget{}, false
	}
	// A miss is cached too, so an unknown name costs no read per request.
	s.entries.put(name, port, target, generation)
	return target, target.ID != ""
}

func (s *Service) readEntry(read func() (approw.Instance, error)) (EntryTarget, error) {
	inst, err := read()
	if err != nil {
		return EntryTarget{}, err
	}
	app, spec, err := s.ofInstance(inst)
	if err != nil {
		return EntryTarget{}, err
	}
	node, err := s.store.AppNodeByID(inst.NodeID)
	if err != nil {
		return EntryTarget{}, err
	}
	return EntryTarget{
		ID: inst.ID, Name: inst.Name, NodeUUID: node.UUID, WebPort: inst.WebPort, Generation: inst.Generation,
		Mode:    EntryMode(app, spec),
		Running: inst.Desired == approw.DesiredRunning && inst.State == proto.AppRunning,
	}, nil
}
