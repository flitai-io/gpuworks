package computecontainer

import (
	"math"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func privilegedOn(uuids ...string) ccrow.Policy {
	p := ccrow.DefaultPolicy()
	p.Privileged = ccrow.NodeChoice{Open: ccrow.OpenList, Nodes: uuids}
	return p
}

func machine(id uint, free, busy int) Node {
	n := node(id, free, busy)
	n.Privileged = true
	return n
}

func TestAPrivilegedContainerGetsAWholeMachine(t *testing.T) {
	busy, idle, small, bare, mixed := machine(1, 4, 4), machine(2, 8, 0), machine(3, 2, 0), machine(4, 0, 0), machine(5, 8, 0)
	small.Cards[0].Model, small.Cards[1].Model, mixed.Cards[7].Model = "L20", "L20", "L20"
	p := privilegedOn(busy.UUID, idle.UUID, small.UUID, bare.UUID, mixed.UUID)
	for name, tc := range map[string]struct {
		nodes []Node
		want  ccrow.Want
		node  uint
		count int
		left  int // of the quota; 0 for no quota
	}{
		"the idle one first":           {[]Node{busy, idle}, ccrow.Want{Model: "H200"}, 2, 8, 0},
		"the one named":                {[]Node{busy, idle}, ccrow.Want{NodeID: 1}, 1, 8, 0},
		"the model named":              {[]Node{busy, idle, small}, ccrow.Want{Model: "l20"}, 3, 2, 0},
		"a busy one to wait for":       {[]Node{busy}, ccrow.Want{}, 1, 8, 0},
		"one without cards":            {[]Node{bare}, ccrow.Want{}, 4, 0, 0},
		"none with cards of two kinds": {[]Node{mixed}, ccrow.Want{}, 0, 0, 0},
		"one the quota allows first":   {[]Node{idle, small}, ccrow.Want{}, 3, 2, 4},
		"the smallest over the quota":  {[]Node{idle, small}, ccrow.Want{}, 3, 2, 1},
		"the one named over the quota": {[]Node{idle, small}, ccrow.Want{NodeID: 2}, 2, 8, 4},
	} {
		t.Run(name, func(t *testing.T) {
			tc.want.Machine = true
			if tc.left == 0 {
				tc.left = math.MaxInt
			}
			got := wholeMachine(p, tc.nodes, tc.want, Files{}, tc.left)
			if got.NodeID != tc.node || got.Count != tc.count {
				t.Fatalf("asks for %d cards of node %d, want %d of %d", got.Count, got.NodeID, tc.count, tc.node)
			}
			if tc.node == 0 {
				return
			}
			list, _, _ := Candidates(p, tc.nodes, got, Files{}, nil)
			if len(list) != 1 || list[0].NodeID != tc.node || list[0].MemoryBytes != list[0].NodeMemoryBytes || list[0].CPUMillis != 128_000*90/100 {
				t.Errorf("candidates %+v, want all of node %d", list, tc.node)
			}
		})
	}
}

func TestPrivilegedContainersGoOnlyWhereTheyMay(t *testing.T) {
	allowed, other, old := machine(1, 8, 0), machine(2, 8, 0), node(3, 8, 0)
	p := privilegedOn(allowed.UUID, old.UUID)
	p.Open = ccrow.OpenList
	p.Nodes = []string{other.UUID}
	nodes := []Node{allowed, other, old}
	_, refused, _ := Candidates(p, nodes, ccrow.Want{Machine: true, Privileged: true}, Files{}, nil)
	if refused[1] != "" || refused[2] != NodeClosed || refused[3] != NodeAgent {
		t.Errorf("a privileged one is refused by %v", refused)
	}
	_, refused, _ = Candidates(p, nodes, ccrow.Want{}, Files{}, nil)
	if refused[1] != NodeClosed || refused[2] != "" || refused[3] != NodeClosed {
		t.Errorf("an ordinary one is refused by %v", refused)
	}
}

func TestOnlyPlatformAdministratorsUseAPrivilegedContainer(t *testing.T) {
	cc := ccrow.ComputeContainer{TenantID: 1, UserID: 7, State: "running", Desired: "running", Created: true, Privileged: true}
	for name, c := range map[string]Caller{"its owner": {TenantID: 1, UserID: 7}, "the tenant's administrator": {TenantID: 1, UserID: 8, TenantAdmin: true}} {
		if got := Actions(c, cc); !slices.Equal(got, []Action{ActionDelete, ActionStop}) {
			t.Errorf("%s may %v", name, got)
		}
	}
	if got := Actions(Caller{TenantID: 1, UserID: 9, PlatformAdmin: true}, cc); !slices.Contains(got, ActionConnect) {
		t.Errorf("a platform administrator may %v", got)
	}
}

func TestPrivilegedNodesAreNeverAll(t *testing.T) {
	for raw, ok := range map[string]bool{
		`{}`: true, `{"privileged":{"open":"none"}}`: true, `{"privileged":{"open":"label","label":"pool=build"}}`: true,
		`{"privileged":{"open":"list","nodes":["a"]}}`: true, `{"privileged":{"open":"all"}}`: false, `{"privileged":{"open":"label"}}`: false,
	} {
		if p, err := ccrow.DecodePolicy(raw); (err == nil) != ok || p.Privileged.Nodes == nil {
			t.Errorf("%s: %v, nodes %v", raw, err, p.Privileged.Nodes)
		}
	}
}
