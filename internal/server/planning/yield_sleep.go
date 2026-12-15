package planning

import (
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/yieldpolicy"
)

// YieldRequest orders named instances of one occupant to sleep.
type YieldRequest struct {
	Deployment *store.Deployment
	Order      SleepOrder
}

type yieldSleepOrders interface {
	sleepPlanningReads
	eventWrites
	OrderYieldSleeps(orders []store.YieldSleep) (int, error)
}

// YieldForWake resolves the occupants of a yielding wake before it writes
// any sleep. Both the choices and their write must succeed for every
// occupant. The caller holds the lifecycle order lock.
func YieldForWake(st yieldSleepOrders, targets []YieldTarget, pref string, sightings WakeSightings, host HostMemory) ([]SleepOrdered, int, *SleepRefusal, error) {
	requests := make([]YieldRequest, 0, len(targets))
	for _, target := range targets {
		dep := target.Deployment
		requests = append(requests, YieldRequest{Deployment: dep, Order: SleepOrder{
			Pref: pref, Mode: proto.SleepModeWait, Held: !OperatorSleepWakesOnRequest(dep),
			Instances: instanceUUIDs(target.Members), Whole: true, Sightings: sightings,
		}})
	}
	return OrderYieldGroup(st, requests, host)
}

// OrderYieldGroup resolves and writes all the named holder sleeps together.
func OrderYieldGroup(st yieldSleepOrders, requests []YieldRequest, host HostMemory) ([]SleepOrdered, int, *SleepRefusal, error) {
	if len(requests) == 0 {
		return nil, 0, nil, nil
	}
	plans := make([]preparedSleep, len(requests))
	candidates := make([]YieldCandidate, len(requests))
	for i, request := range requests {
		plan, refusal, err := prepareSleepRecipients(st, request.Deployment, request.Order)
		if refusal != nil || err != nil {
			return nil, i, refusal, err
		}
		plans[i] = plan
		candidates[i] = YieldCandidate{Deployment: request.Deployment, Members: plan.named, Pref: plan.order.Pref}
	}
	levels, index, refusal := ResolveYieldLevels(st, candidates, host)
	if refusal != nil {
		return nil, index, refusal, nil
	}
	writes := make([]store.YieldSleep, len(plans))
	for i, plan := range plans {
		plans[i].result.Level = levels[i]
		writes[i] = store.YieldSleep{
			DeploymentID: requests[i].Deployment.ID, Instances: plan.order.Instances, Level: levels[i],
			Mode: plan.order.Mode, Held: plan.order.Held,
		}
	}
	index, err := st.OrderYieldSleeps(writes)
	if err != nil {
		if refusal := sleepImageRefusal(err); refusal != nil {
			return nil, index, refusal, nil
		}
		return nil, index, nil, err
	}
	results := make([]SleepOrdered, len(plans))
	for i, plan := range plans {
		plan.recordSupersededWakes(st, requests[i].Deployment)
		results[i] = plan.result
	}
	return results, 0, nil, nil
}

// YieldCandidate is one occupant and its sleep preference in a yield group.
type YieldCandidate struct {
	Deployment *store.Deployment
	Members    []store.Instance
	Pref       string
}

// ResolveYieldLevels uses one host memory budget across a group, both before
// draining and before writing the sleep orders. Occupants that can only use
// L1 get first claim on that memory. Results retain the input order.
func ResolveYieldLevels(st sleepLimitReads, candidates []YieldCandidate, host HostMemory) ([]int, int, *SleepRefusal) {
	sample := SnapshotHostMemory(host)
	reserved := map[string]int64{}
	if sample != nil {
		host = func(node string) (int64, int64, bool) {
			available, total, ok := sample(node)
			return available - reserved[node], total, ok
		}
	}
	var mandatory, flexible []int
	for i, candidate := range candidates {
		switch candidate.Pref {
		case yieldpolicy.LevelL1:
			mandatory = append(mandatory, i)
		case yieldpolicy.LevelL2:
			flexible = append(flexible, i)
		default:
			if _, refusal := resolveL2Sleep(candidate.Deployment, candidate.Members); refusal != nil {
				mandatory = append(mandatory, i)
			} else {
				flexible = append(flexible, i)
			}
		}
	}
	levels := make([]int, len(candidates))
	for _, i := range append(mandatory, flexible...) {
		candidate := candidates[i]
		level, refusal := ResolveSleepLevel(st, candidate.Deployment, candidate.Members, candidate.Pref, host)
		if refusal != nil {
			return nil, i, refusal
		}
		levels[i] = level
		if host != nil && level == proto.SleepLevelL1 {
			need, order := l1HostMemoryNeeds(st, candidate.Deployment, candidate.Members)
			for _, id := range order {
				if node, err := st.NodeByID(id); err == nil {
					reserved[node.UUID] += need[id]
				}
			}
		}
	}
	return levels, 0, nil
}
