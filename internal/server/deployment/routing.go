package deployment

// The use cases of the gateway routing rules and the replica routing
// controls: reading and saving the platform's rules, a deployment's own, and
// an administrator's control of one replica, and previewing what a rule
// would do with the gateway's current measurements. The rules themselves are
// routingrules'; the gateway applies them; the API decodes requests, calls
// these and maps their errors to codes.

import (
	"context"
	"errors"
	"math"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/routingrules"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// RoutingStore is what the routing use cases read and write (*store.Store
// satisfies it).
type RoutingStore interface {
	GatewayRoutingRules() (string, error)
	SetGatewayRoutingRules(ctx context.Context, raw string) error
	SetDeploymentRoutingRules(id uint, o routingrules.Override) error
	SetInstanceRouteControl(uuid string, paused bool, limit int, code string, params map[string]any) (*store.Instance, error)
	InstancesForDeployment(deploymentID uint) ([]store.Instance, error)
	RoutingDeployments() ([]store.Deployment, error)
	DeploymentsWithRoutingRulesAcrossTenants() ([]store.Deployment, error)
}

// RoutingGateway is the serving gateway's word on a deployment's replicas.
type RoutingGateway interface {
	RoutingReplicas(deploymentID uint) ([]routingrules.ReplicaView, bool)
}

// ErrRoutingNotApplicable refuses rules or a control for a deployment they do not
// apply to (Applicable).
var ErrRoutingNotApplicable = errors.New("routing rules do not apply to the deployment")

// ErrRoutingLastReplica refuses a pause that would leave no replica of the
// deployment taking requests, unless forced.
var ErrRoutingLastReplica = errors.New("pausing the replica leaves none taking requests")

// Routing holds the routing use cases.
type Routing struct {
	store   RoutingStore
	gateway RoutingGateway
}

// NewRouting returns the routing use cases over st and gw; gw may be nil
// (no gateway runs here), and then nothing is measured.
func NewRouting(st RoutingStore, gw RoutingGateway) *Routing {
	return &Routing{store: st, gateway: gw}
}

// RoutingApplicable reports whether the routing rules and controls apply
// to dep (routingrules.Applicable).
func RoutingApplicable(dep *store.Deployment) bool {
	pd, _ := planning.PDOf(dep.Placement)
	return routingrules.Applicable(dep.Replicas, dep.NNodes, pd != nil)
}

// Platform is the platform's routing rules; a stored value that does not
// read is an error.
func (s *Routing) Platform() (routingrules.Rules, error) {
	raw, err := s.store.GatewayRoutingRules()
	if err != nil {
		return routingrules.Default(), err
	}
	return routingrules.DecodeRules(raw)
}

// SetPlatform validates and saves the platform's routing rules; a value out
// of bounds is a *routingrules.FieldError.
func (s *Routing) SetPlatform(ctx context.Context, r routingrules.Rules) (routingrules.Rules, error) {
	raw, err := routingrules.EncodeRules(r)
	if err != nil {
		return r, err
	}
	if err := s.store.SetGatewayRoutingRules(ctx, raw); err != nil {
		return r, err
	}
	return r.Normalized(), nil
}

// RoutingRules is a deployment's routing rules: whether they apply, what
// it sets itself and what is in force.
type RoutingRules struct {
	Applicable bool
	Override   routingrules.Override
	Effective  routingrules.Effective
}

// Deployment is dep's routing rules under the platform's.
func (s *Routing) Deployment(dep *store.Deployment) (RoutingRules, error) {
	platform, err := s.Platform()
	if err != nil {
		return RoutingRules{}, err
	}
	override := dep.RoutingOverride()
	return RoutingRules{Applicable: RoutingApplicable(dep), Override: override, Effective: routingrules.Resolve(platform, override)}, nil
}

// SetDeployment validates and saves the rules dep sets itself; a rule left
// nil follows the platform's.
func (s *Routing) SetDeployment(dep *store.Deployment, o routingrules.Override) (RoutingRules, error) {
	if !RoutingApplicable(dep) {
		return RoutingRules{}, ErrRoutingNotApplicable
	}
	if err := o.Validate(); err != nil {
		return RoutingRules{}, err
	}
	if err := s.store.SetDeploymentRoutingRules(dep.ID, o); err != nil {
		return RoutingRules{}, err
	}
	next := *dep
	next.SetRoutingOverride(o)
	return s.Deployment(&next)
}

// SetControl saves an administrator's routing control of inst, a replica of
// dep, and records who set it. A pause that would leave no replica of dep
// taking requests is ErrRoutingLastReplica unless force; a limit beyond the
// replica's run slots is a *routingrules.FieldError.
func (s *Routing) SetControl(dep *store.Deployment, inst *store.Instance, c routingrules.Control, force bool, user string) (*store.Instance, error) {
	if !RoutingApplicable(dep) || inst.DeploymentID != dep.ID {
		return nil, ErrRoutingNotApplicable
	}
	if err := c.Validate(s.runSlots(dep.ID, inst.UUID)); err != nil {
		return nil, err
	}
	if c.Mode == routingrules.ModePause && !force {
		left, err := s.takingRequests(dep.ID, inst.UUID)
		if err != nil {
			return nil, err
		}
		if left == 0 {
			return nil, ErrRoutingLastReplica
		}
	}
	paused, limit := c.Stored()
	params := map[string]any{"mode": string(c.Mode), "user": user}
	if c.Mode == routingrules.ModeLimit {
		params["limit"] = limit
	}
	return s.store.SetInstanceRouteControl(inst.UUID, paused, limit, routingrules.EventControlChanged, params)
}

// runSlots is the replica's run slots as the gateway knows them, 0 when it
// does not.
func (s *Routing) runSlots(deploymentID uint, instanceUUID string) int {
	if s.gateway == nil {
		return 0
	}
	views, _ := s.gateway.RoutingReplicas(deploymentID)
	for _, v := range views {
		if v.InstanceUUID == instanceUUID {
			return v.RunSlots
		}
	}
	return 0
}

// takingRequests counts the replicas of a deployment, other than except,
// that run and are not paused.
func (s *Routing) takingRequests(deploymentID uint, except string) (int, error) {
	insts, err := s.store.InstancesForDeployment(deploymentID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, in := range insts {
		if in.UUID != except && in.State == proto.InstRunning && !in.Headless && !in.RoutePaused {
			n++
		}
	}
	return n, nil
}

// RoutingOverride is a deployment that sets routing rules of its own.
type RoutingOverride struct {
	DeploymentID uint
	Name         string
	Override     routingrules.Override
}

// Overrides is every deployment that sets routing rules of its own.
func (s *Routing) Overrides() ([]RoutingOverride, error) {
	deps, err := s.store.DeploymentsWithRoutingRulesAcrossTenants()
	if err != nil {
		return nil, err
	}
	out := make([]RoutingOverride, 0, len(deps))
	for _, d := range deps {
		if o := d.RoutingOverride(); !o.IsZero() {
			out = append(out, RoutingOverride{DeploymentID: d.ID, Name: d.Name, Override: o})
		}
	}
	return out, nil
}

// RoutingJudgement is what a slow replica rule would do with one replica as the
// gateway measures it now.
type RoutingJudgement struct {
	DeploymentID uint
	Deployment   string
	InstanceUUID string
	TTFTMs       float64
	MedianMs     float64
	Ratio        float64
	Compared     bool
	Slow         bool
	KeepPercent  int
}

// judge applies rule to a deployment's replicas as the gateway measures
// them.
func judge(dep *store.Deployment, views []routingrules.ReplicaView, rule routingrules.SlowReplica) []RoutingJudgement {
	samples := make([]routingrules.TTFTSample, len(views))
	for i, v := range views {
		samples[i] = routingrules.TTFTSample{MeanMs: v.TTFTMs, N: v.TTFTSamples}
	}
	_, keep := rule.Resolved()
	out := make([]RoutingJudgement, len(views))
	for i, cmp := range routingrules.Compare(samples) {
		j := RoutingJudgement{DeploymentID: dep.ID, Deployment: dep.Name, InstanceUUID: views[i].InstanceUUID, TTFTMs: views[i].TTFTMs, Compared: cmp.Compared,
			MedianMs: math.Round(cmp.Median), Ratio: math.Round(cmp.Ratio*10) / 10}
		j.Slow = cmp.Compared && rule.Enabled && rule.IsSlow(samples[i].MeanMs, cmp.Median)
		if j.Slow {
			j.KeepPercent = keep
		}
		out[i] = j
	}
	return out
}

// PreviewDeployment is what dep's slow replica rule would be under o (the
// platform's when o leaves it unset) with its replicas as measured now.
func (s *Routing) PreviewDeployment(dep *store.Deployment, o routingrules.Override) ([]RoutingJudgement, error) {
	if !RoutingApplicable(dep) {
		return nil, ErrRoutingNotApplicable
	}
	if err := o.Validate(); err != nil {
		return nil, err
	}
	platform, err := s.Platform()
	if err != nil {
		return nil, err
	}
	if s.gateway == nil {
		return nil, nil
	}
	views, _ := s.gateway.RoutingReplicas(dep.ID)
	return judge(dep, views, routingrules.Resolve(platform, o).SlowReplica), nil
}

// RoutingImpact is what platform rules would do across the platform now: how many
// deployments their slow replica rule applies to (those that do not set
// their own), and the replicas it would find slow.
type RoutingImpact struct {
	Deployments int
	Slow        []RoutingJudgement
}

// PreviewPlatform is the RoutingImpact of the platform rules r.
func (s *Routing) PreviewPlatform(r routingrules.Rules) (RoutingImpact, error) {
	if err := r.Validate(); err != nil {
		return RoutingImpact{}, err
	}
	deps, err := s.store.RoutingDeployments()
	if err != nil {
		return RoutingImpact{}, err
	}
	var out RoutingImpact
	for i := range deps {
		dep := &deps[i]
		if !RoutingApplicable(dep) {
			continue
		}
		o := dep.RoutingOverride()
		if o.SlowReplica != nil {
			continue
		}
		out.Deployments++
		if s.gateway == nil {
			continue
		}
		views, _ := s.gateway.RoutingReplicas(dep.ID)
		for _, j := range judge(dep, views, routingrules.Resolve(r, o).SlowReplica) {
			if j.Slow {
				out.Slow = append(out.Slow, j)
			}
		}
	}
	return out, nil
}
