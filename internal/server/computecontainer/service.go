package computecontainer

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"slices"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Config wires a Service; every field but Log and Now is required.
type Config struct {
	Store Store
	// InTenant is a tenant's part of Store.
	InTenant  func(tenantID uint) TenantStore
	Nodes     Nodes
	Transfers Transfers
	Metrics   Metrics
	Entry     Entry // nil while the site has none
	// ServerPorts are the server's own TCP ports. Compute containers may reach them
	// on any node: the server may run on it, and elsewhere nothing answers.
	ServerPorts func() []int
	// HostAccess reports whether the site's security settings let containers
	// reach the host now (ADR 0129); nil is never.
	HostAccess func() bool
	// HostKey is the SSH host key of a container (ccentry.ContainerHostKey).
	HostKey func(container string) (string, error)
	// NodeAddresses are all addresses of nodes, by node ID.
	NodeAddresses func(ids []uint) (map[uint][]string, error)
	Log           *slog.Logger
	Now           func() time.Time
}

// InTenant is a store's own InTenant as Config wants it, whatever types the
// store gives a tenant's ID and part.
func InTenant[ID ~uint, T TenantStore](of func(ID) T) func(tenantID uint) TenantStore {
	return func(tenantID uint) TenantStore { return of(ID(tenantID)) }
}

// WritesIn is InTenant for Caller.Writes.
func WritesIn[ID ~uint, T TenantWrites](of func(ID) T) func(tenantID uint) TenantWrites {
	return func(tenantID uint) TenantWrites { return of(ID(tenantID)) }
}

// Service answers for compute containers. What it keeps in memory can be lost
// at any time: the last looks at the fleet and the nodes' last measurements.
type Service struct {
	Config
	fleet    *recent[[]Node]
	usage    *recent[map[string]map[int]float64] // of the cards, by node UUID and card number
	live     *liveReports
	moves    *moves
	sets     *setModules
	machines *setAddresses
}

// New makes a Service.
func New(c Config) *Service {
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.Entry == nil {
		c.Entry = noEntry{}
	}
	if c.HostAccess == nil {
		c.HostAccess = func() bool { return false }
	}
	if c.NodeAddresses == nil {
		c.NodeAddresses = func([]uint) (map[uint][]string, error) { return map[uint][]string{}, nil }
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	usage := func(ctx context.Context) (map[string]map[int]float64, error) {
		return c.Metrics.GPUPercent(ctx, c.Now().Add(-usageWindow))
	}
	return &Service{Config: c, fleet: &recent[[]Node]{look: c.nodes, now: c.Now, lasts: fleetFor},
		usage: &recent[map[string]map[int]float64]{look: usage, now: c.Now, lasts: usageFor}, live: newLiveReports(), moves: newMoves(), sets: &setModules{}, machines: &setAddresses{}}
}

// WithStore is s over another handle of the same store, sharing what s keeps
// in memory: Run writes through the leader term's.
func (s *Service) WithStore(st Store, inTenant func(uint) TenantStore) *Service {
	out := *s
	out.Store, out.InTenant = st, inTenant
	return &out
}

// Find is compute container id when c may see it: its own, or one it administers.
// Another's reads as missing, so that an ID tells nothing.
func (s *Service) Find(c Caller, id string) (ccrow.ComputeContainer, error) {
	var cc ccrow.ComputeContainer
	var err error
	if c.PlatformAdmin {
		cc, err = s.Store.GetComputeContainerAcrossTenants(id)
	} else {
		cc, err = s.InTenant(c.TenantID).ComputeContainer(id)
	}
	if err != nil {
		return cc, refusal(cc, err)
	}
	if !c.Reaches(cc) {
		return ccrow.ComputeContainer{}, notFound("compute_container")
	}
	return cc, nil
}

// Allow is Find for a caller about to do a to it.
func (s *Service) Allow(c Caller, id string, a Action) (ccrow.ComputeContainer, error) {
	cc, err := s.Find(c, id)
	if err != nil {
		return cc, err
	}
	if slices.Contains(s.actions(c, cc), a) {
		return cc, nil
	}
	return cc, stateConflict(cc)
}

// Row is a compute container as the service hands it on; Show renders it.
type Row = ccrow.ComputeContainer

// VolumeRow is a data volume likewise; ShowVolumes renders it.
type VolumeRow = ccrow.Volume

// ListQuery asks for a page of compute containers.
type ListQuery struct {
	// Mine narrows an administrator's list to the caller's own.
	Mine   bool
	States []string // any of them; none for all
	Search string   // contained in the name, the ID or the image
	Offset int
	Limit  int
}

// List is a page of the compute containers c may see, newest first, and how
// many there are. A set's are left to its module, unless this build has none
// of that name.
func (s *Service) List(c Caller, q ListQuery) ([]dto.ComputeContainer, int64, error) {
	f := ccrow.Filter{States: q.States, Search: q.Search, Offset: q.Offset, Limit: q.Limit, NotOf: s.sets.names}
	if q.Mine || !c.administers(c.TenantID) {
		f.UserID = c.UserID
	}
	list := s.Store.ListComputeContainersAcrossTenants
	if !c.PlatformAdmin || q.Mine {
		list = s.InTenant(c.TenantID).ComputeContainers
	}
	rows, total, err := list(f)
	if err != nil {
		return nil, 0, err
	}
	out, err := s.Show(c, rows...)
	return out, total, err
}

// quota is an account's own quota, or the site's.
func (s *Service) quota(tenantID, userID uint, p ccrow.Policy) (ccrow.Quota, error) {
	q, own, err := s.InTenant(tenantID).ComputeContainerQuota(userID)
	site := p.Quota()
	if err != nil || !own {
		return site, err
	}
	q.MaxVolumes, q.MaxSavedImages = site.MaxVolumes, site.MaxSavedImages
	return q, nil
}

// cardsLeft is how many more cards an account may take.
func (s *Service) cardsLeft(tenantID, userID uint, p ccrow.Policy) (int, error) {
	q, err := s.quota(tenantID, userID, p)
	if err != nil || q.MaxCards == 0 {
		return math.MaxInt, err
	}
	used, _, err := s.InTenant(tenantID).ComputeContainerUsage(userID)
	return q.MaxCards - used, err
}

// warn logs a background failure; the pass that met it is repeated.
func (s *Service) warn(ctx context.Context, what string, err error, args ...any) {
	if err != nil && !errors.Is(err, context.Canceled) {
		s.Log.WarnContext(ctx, what, append(args, "err", err)...)
	}
}
