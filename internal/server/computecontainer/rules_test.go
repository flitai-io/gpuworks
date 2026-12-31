package computecontainer

import (
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func node(id uint, free, busy int) Node {
	n := Node{Capable: true, Node: ccrow.Node{ID: id, UUID: string(rune('a' + id)), Online: true, Schedulable: true, CPUMillis: 128_000, MemoryBytes: 1024 << 30}}
	for i := range free + busy {
		n.Cards = append(n.Cards, ccrow.NodeCard{Index: i, Vendor: "nvidia", Model: "H200", MemoryBytes: 80 << 30, Free: i < free})
	}
	return n
}

func open() ccrow.Policy {
	p := ccrow.DefaultPolicy()
	p.Open = ccrow.OpenAll
	return p
}

func order(cs []ccrow.Candidate) []uint {
	var out []uint
	for _, c := range cs {
		out = append(out, c.NodeID)
	}
	return out
}

func equal(a []uint, b ...uint) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestCandidatesPreferTheImageThenTheTightestFit(t *testing.T) {
	nodes := []Node{node(1, 8, 0), node(2, 2, 6), node(3, 1, 7), node(4, 8, 0), node(5, 0, 8)}
	want := ccrow.Want{Vendor: "nvidia", Model: "h200", Count: 2}
	got, refused, free := Candidates(open(), nodes, want, Files{}, map[uint]bool{4: true})
	if !equal(order(got), 4, 2, 1, 3, 5) || len(refused) != 0 || !free {
		t.Fatalf("order %v refused %v", order(got), refused)
	}
}

func TestCandidatesSayWhyANodeIsLeftOut(t *testing.T) {
	offline, old, cordoned, unknown, slurm := node(2, 8, 0), node(3, 8, 0), node(4, 8, 0), node(7, 8, 0), node(8, 8, 0)
	offline.Online, old.Capable, cordoned.Schedulable, unknown.MemoryBytes, slurm.Batch = false, false, false, 0, true
	nodes := []Node{node(1, 8, 0), offline, old, cordoned, node(5, 1, 0), node(6, 8, 0), unknown, slurm}
	_, refused, _ := Candidates(open(), nodes, ccrow.Want{Model: "H200", Count: 2}, Files{There: func(id uint) bool { return id != 6 }}, nil)
	want := map[uint]string{2: NodeOffline, 3: NodeAgent, 4: NodeCordoned, 5: NodeCards, 6: NodeStorage, 7: NodeUnmeasured, 8: NodeBatch}
	if len(refused) != len(want) {
		t.Fatalf("refused %v", refused)
	}
	for id, why := range want {
		if refused[id] != why {
			t.Errorf("node %d: %q, want %q", id, refused[id], why)
		}
	}
	if _, refused, _ = Candidates(ccrow.DefaultPolicy(), nodes[:1], ccrow.Want{}, Files{}, nil); refused[1] != NodeClosed {
		t.Errorf("a site that opened nothing offers node 1: %v", refused)
	}
	if _, refused, _ = Candidates(open(), nodes[:1], ccrow.Want{Count: 1, NodeID: 1, Indexes: []int{9}}, Files{}, nil); refused[1] != NodeCardsNamed {
		t.Errorf("card 9 does not exist: %v", refused)
	}
}

func TestTheSizeGoesByTheCards(t *testing.T) {
	const gib = int64(1) << 30
	big, small := node(1, 8, 0), node(2, 4, 0)
	small.CPUMillis, small.MemoryBytes = 16_000, 200*gib // 14.4 cores and 180 GiB for compute containers
	for _, c := range []struct {
		name string
		node Node
		want ccrow.Want
		cpu  int64
		mem  int64
		why  string
	}{
		{"8 cores and the card's memory", big, ccrow.Want{Count: 1}, 8000, 80 * gib, ""},
		{"by the number of cards", big, ccrow.Want{Count: 4}, 32_000, 320 * gib, ""},
		{"the same on a smaller node", small, ccrow.Want{Count: 1}, 8000, 80 * gib, ""},
		{"no more CPU than the node has", small, ccrow.Want{Count: 2}, 14_400, 160 * gib, ""},
		{"more memory than the node has", small, ccrow.Want{Count: 3}, 0, 0, NodeMemory},
		{"less when asked for less", small, ccrow.Want{Count: 3, Size: ccrow.Size{MemoryBytes: 100 * gib}}, 14_400, 100 * gib, ""},
		{"twice the site's size", big, ccrow.Want{Count: 1, Size: ccrow.Size{CPUMillis: 16_000, MemoryBytes: 160 * gib}}, 16_000, 160 * gib, ""},
		{"more than twice", big, ccrow.Want{Count: 1, Size: ccrow.Size{MemoryBytes: 161 * gib}}, 0, 0, NodeSizeLimit},
		{"without cards", big, ccrow.Want{}, 2000, 8 * gib, ""},
		{"a node not measured", Node{}, ccrow.Want{}, 0, 0, NodeUnmeasured},
	} {
		got, why := size(open(), c.node, c.want)
		if why != c.why || got.CPUMillis != c.cpu || got.MemoryBytes/gib != c.mem/gib {
			t.Errorf("%s: %+v %q", c.name, got, why)
		}
	}
	if got := defaultSize(open(), 2, 16*gib); got.MemoryBytes != 64*gib {
		t.Errorf("a small card brings %d GiB, want the least of 32 each", got.MemoryBytes/gib)
	}
}

func TestWhatANodeRefuses(t *testing.T) {
	p := open()
	p.DenyNetworks, p.AllowNetworks = []string{"203.0.113.0/24"}, []string{"10.1.0.0/16"}
	for mode, want := range map[string][]string{
		ccrow.NetworkOpen:      {"203.0.113.0/24"},
		ccrow.NetworkInternet:  {"10.0.0.0/8", "100.64.0.0/10", "172.16.0.0/12", "192.168.0.0/16", "203.0.113.0/24"},
		ccrow.NetworkAllowlist: {"0.0.0.0/0"},
	} {
		p.NetworkMode = mode
		if n := network(p, nil, nil); !slices.Equal(n.Deny, want) || !slices.Equal(n.Allow, p.AllowNetworks) {
			t.Errorf("%s: %+v", mode, n)
		}
	}
}

func TestTheUsersEnvironmentWins(t *testing.T) {
	p := open()
	p.Env = map[string]string{"HF_ENDPOINT": "https://mirror.example.test", "TZ": "UTC"}
	got := containerEnv(p, ccrow.ComputeContainer{Env: []ccrow.Env{{Name: "TZ", Value: "Asia/Shanghai"}}})
	if len(got) != 2 || got["TZ"] != "Asia/Shanghai" || got["HF_ENDPOINT"] != p.Env["HF_ENDPOINT"] || p.Env["TZ"] != "UTC" {
		t.Fatalf("env = %v", got)
	}
}

func TestOpens(t *testing.T) {
	labels := map[string]string{"pool": "dev", "ssd": ""}
	for _, c := range []struct {
		p    ccrow.Policy
		want bool
	}{
		{ccrow.Policy{Open: ccrow.OpenNone}, false},
		{ccrow.Policy{Open: ccrow.OpenLabel, Label: "pool=dev"}, true},
		{ccrow.Policy{Open: ccrow.OpenLabel, Label: "pool=prod"}, false},
		{ccrow.Policy{Open: ccrow.OpenLabel, Label: "ssd"}, true},
		{ccrow.Policy{Open: ccrow.OpenLabel, Label: "none"}, false},
		{ccrow.Policy{Open: ccrow.OpenList, Nodes: []string{"n1"}}, true},
		{ccrow.Policy{Open: ccrow.OpenList, Nodes: []string{"n2"}}, false},
	} {
		if got := c.p.Opens("n1", labels); got != c.want {
			t.Errorf("%+v: %v", c.p, got)
		}
	}
}

func TestPolicyDecoding(t *testing.T) {
	p, err := ccrow.DecodePolicy(`{"open":"all","idle_hours":0}`)
	if err != nil || p.MaxCards != 4 || p.IdleHours != 0 || !p.PublicPorts {
		t.Fatalf("%+v %v", p, err)
	}
	for _, raw := range []string{`null`, `[]`, `{"open":"some"}`, `{"open":"label","label":"a b"}`, `{"max_gpus":-1}`,
		`{"idle_hours":1,"idle_notice_minutes":60}`, `{"deny_networks":["10.0.0.1"]}`, `{"container_network":""}`, `{"container_network":"fd00::/16"}`, `{"container_network":"10.0.0.0/30"}`, `{"cpu_only_memory_bytes":1}`,
		`{"network_mode":"closed"}`, `{"allow_networks":["10.0.0.1"]}`, `{"max_size_percent":50}`, `{"min_memory_bytes_per_gpu":0}`} {
		if p, err := ccrow.DecodePolicy(raw); err == nil || p.Open != ccrow.OpenNone {
			t.Errorf("%s: accepted, or not the defaults: %+v", raw, p)
		}
	}
}

func TestIdle(t *testing.T) {
	p, now := open(), time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	low, high := 3.0, 250.0
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	quiet := Usage{GPUPercent: []float64{0, 1}, Cards: 2, CPUPercent: &low}
	for _, c := range []struct {
		name  string
		since *time.Time
		keep  *time.Time
		u     Usage
		want  IdleStep
	}{
		{"starts to idle", nil, nil, quiet, IdleStep{Set: true, Since: &now}},
		{"one busy card is use", ago(time.Hour), nil, Usage{GPUPercent: []float64{0, 40}, Cards: 2, CPUPercent: &low}, IdleStep{Set: true}},
		{"a busy CPU is use", ago(time.Hour), nil, Usage{GPUPercent: []float64{0, 0}, Cards: 2, CPUPercent: &high}, IdleStep{Set: true}},
		{"a missing card is not idle", ago(9 * time.Hour), nil, Usage{GPUPercent: []float64{0}, Cards: 2, CPUPercent: &low}, IdleStep{}},
		{"a missing CPU is not idle", ago(9 * time.Hour), nil, Usage{GPUPercent: []float64{0, 0}, Cards: 2}, IdleStep{}},
		{"too early", ago(7 * time.Hour), nil, quiet, IdleStep{}},
		{"near its stop", ago(7*time.Hour + 45*time.Minute), nil, quiet, IdleStep{}},
		{"stopped", ago(8 * time.Hour), nil, quiet, IdleStep{Stop: true}},
		{"kept", ago(20 * time.Hour), ago(-2 * time.Hour), quiet, IdleStep{}},
		{"kept long ago", ago(8 * time.Hour), ago(time.Hour), quiet, IdleStep{Stop: true}},
	} {
		got := Idle(p, ccrow.ComputeContainer{IdleSince: c.since, KeepUntil: c.keep}, c.u, now)
		if got.Set != c.want.Set || (got.Since == nil) != (c.want.Since == nil) || got.Stop != c.want.Stop {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	p.IdleHours = 0
	if got := Idle(p, ccrow.ComputeContainer{IdleSince: ago(1000 * time.Hour)}, quiet, now); got.Stop {
		t.Errorf("a site without idle stops: %+v", got)
	}
}

func TestAnIdleStopIsAnnouncedShortlyBefore(t *testing.T) {
	p, now := open(), time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for before, want := range map[time.Duration]bool{31 * time.Minute: false, 30 * time.Minute: true, time.Minute: true} {
		if got := stopsSoon(p, now.Add(before), now); got != want {
			t.Errorf("%v before the stop: announced %v", before, got)
		}
	}
}

func TestASetStopsOnlyWhenAllItsRunningMembersAreIdle(t *testing.T) {
	member := func(id, set string) ccrow.ComputeContainer {
		cc := ccrow.ComputeContainer{ID: id}
		if set != "" {
			cc.Set = &ccrow.Member{ID: set}
		}
		return cc
	}
	a0, a1, b0, b1, single := member("a0", "a"), member("a1", "a"), member("b0", "b"), member("b1", "b"), member("s", "")
	got := setsToStop([]ccrow.ComputeContainer{a0, a1, b0, b1, single}, []ccrow.ComputeContainer{a0, b0, b1})
	if _, b := got["b"]; !b || len(got) != 1 {
		t.Errorf("sets to stop: %v, want b", got)
	}
}
