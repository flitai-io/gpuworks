package apps

import (
	"errors"
	"slices"
	"strings"
	"sync"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// Deleting an instance or a job run commits the deletion and leaves telling
// the nodes to the leader's loop (Run): the request that deletes does not
// call an agent session (ADR 0126 decision 3), and the loop, which already
// sends what is created and changed, sends what is removed a moment later.
// A node offline then, or one whose session moves to another member with
// the leadership, removes the containers when its full desired state, which
// no longer lists them, arrives.

// removalsRetryKey is the key in Run's failed set of the removals a node
// could not be told; the retry sends them again.
const removalsRetryKey = "removals"

// nodeRemovals are the containers nodes are still to be told to remove,
// by node ID: deleted job runs' (of every rank) and deleted instances'.
// Deleters add to it, the leader's loop takes all of it (sendRemovals).
type nodeRemovals struct {
	mu   sync.Mutex
	runs map[uint][]string
	apps map[uint][]string
	// wake nudges the loop that something was added; buffered, so an add
	// never blocks and an add while no loop runs is sent when one starts.
	wake chan struct{}
}

func newNodeRemovals() nodeRemovals {
	return nodeRemovals{wake: make(chan struct{}, 1)}
}

// addRuns records the containers of deleted runs on every node of their
// ranks.
func (q *nodeRemovals) addRuns(runs []approw.PrunedJobRun) {
	if len(runs) == 0 {
		return
	}
	q.putRuns(runs)
	q.nudge()
}

// putRuns is addRuns without the nudge: what a failed send keeps waits for
// the retry, not for the loop's next turn.
func (q *nodeRemovals) putRuns(runs []approw.PrunedJobRun) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, r := range runs {
		nodeIDs := r.NodeIDs
		if len(nodeIDs) == 0 {
			nodeIDs = []uint{r.NodeID}
		}
		for _, nodeID := range nodeIDs {
			if q.runs == nil {
				q.runs = map[uint][]string{}
			}
			if !slices.Contains(q.runs[nodeID], r.ID) {
				q.runs[nodeID] = append(q.runs[nodeID], r.ID)
			}
		}
	}
}

// addApp records the container of a deleted instance on its node.
func (q *nodeRemovals) addApp(nodeID uint, id string) {
	q.putApps(nodeID, []string{id})
	q.nudge()
}

// putApps is addApp for several instances, without the nudge (putRuns).
func (q *nodeRemovals) putApps(nodeID uint, ids []string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.apps == nil {
		q.apps = map[uint][]string{}
	}
	for _, id := range ids {
		if !slices.Contains(q.apps[nodeID], id) {
			q.apps[nodeID] = append(q.apps[nodeID], id)
		}
	}
}

func (q *nodeRemovals) nudge() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// take returns everything recorded and empties the set.
func (q *nodeRemovals) take() (runs, apps map[uint][]string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	runs, apps = q.runs, q.apps
	q.runs, q.apps = nil, nil
	return runs, apps
}

// sendRemovals tells each node the containers it is to remove: runs' to a
// node online whose agent runs jobs, instances' to a node online. A node
// offline, unknown, or without jobs is not told (its full desired state no
// longer lists them); a send that fails is kept for the retry, and the
// error says which nodes.
func (s *Service) sendRemovals() error {
	runs, apps := s.removals.take()
	var failed []string
	for _, nodeID := range unionKeys(runs, apps) {
		node, err := s.store.AppNodeByID(nodeID)
		if err != nil || !s.nodes.Online(node.UUID) {
			continue
		}
		su := proto.StateUpdate{RemovedApps: apps[nodeID]}
		if len(runs[nodeID]) > 0 && hasCap(s.nodes.NodeCaps(node.UUID), proto.CapAppJobs) {
			su.RemovedAppJobRuns = runs[nodeID]
		}
		if len(su.RemovedApps) == 0 && len(su.RemovedAppJobRuns) == 0 {
			continue
		}
		if err := s.nodes.PushToNode(node.UUID, su); err != nil {
			failed = append(failed, node.Name+": "+err.Error())
			s.removals.putApps(nodeID, su.RemovedApps)
			again := make([]approw.PrunedJobRun, 0, len(su.RemovedAppJobRuns))
			for _, id := range su.RemovedAppJobRuns {
				again = append(again, approw.PrunedJobRun{ID: id, NodeID: nodeID})
			}
			s.removals.putRuns(again)
		}
	}
	if len(failed) > 0 {
		return errors.New("tell nodes to remove containers: " + strings.Join(failed, "; "))
	}
	return nil
}

// unionKeys are the node IDs of either set, in order.
func unionKeys(a, b map[uint][]string) []uint {
	out := make([]uint, 0, len(a)+len(b))
	for k := range a {
		out = append(out, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}
