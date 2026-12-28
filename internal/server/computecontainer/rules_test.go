package computecontainer

import (
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func node(id uint, free, busy int) Node {
	n := Node{Capable: true, Node: ccrow.Node{ID: id, UUID: string(rune('a' + id)), Online: true, Schedulable: true, CPUMillis: 128_000, MemoryBytes: 1024 << 30}}
	for i := range free + busy {
		n.Cards = append(n.Cards, ccrow.NodeCard{Index: i, Vendor: "nvidia", Model: "H200", Free: i < free})
	}
	return n
}

func open() ccrow.Policy {
	p := ccrow.DefaultPolicy()
	p.Open = ccrow.OpenAll
	return p
}

func anywhere(uint) bool { return true }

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
	got, refused, free := Candidates(open(), nodes, want, anywhere, map[uint]bool{4: true})
	if !equal(order(got), 4, 2, 1, 3, 5) || len(refused) != 0 || !free {
		t.Fatalf("order %v refused %v", order(got), refused)
	}
}

func TestCandidatesSayWhyANodeIsLeftOut(t *testing.T) {
	offline, old, cordoned, unknown, slurm := node(2, 8, 0), node(3, 8, 0), node(4, 8, 0), node(7, 8, 0), node(8, 8, 0)
	offline.Online, old.Capable, cordoned.Schedulable, unknown.MemoryBytes, slurm.Batch = false, false, false, 0, true
	nodes := []Node{node(1, 8, 0), offline, old, cordoned, node(5, 1, 0), node(6, 8, 0), unknown, slurm}
	_, refused, _ := Candidates(open(), nodes, ccrow.Want{Model: "H200", Count: 2}, func(id uint) bool { return id != 6 }, nil)
	want := map[uint]string{2: NodeOffline, 3: NodeAgent, 4: NodeCordoned, 5: NodeCards, 6: NodeStorage, 7: NodeUnmeasured, 8: NodeBatch}
	if len(refused) != len(want) {
		t.Fatalf("refused %v", refused)
	}
	for id, why := range want {
		if refused[id] != why {
			t.Errorf("node %d: %q, want %q", id, refused[id], why)
		}
	}
	if _, refused, _ = Candidates(ccrow.DefaultPolicy(), nodes[:1], ccrow.Want{}, anywhere, nil); refused[1] != NodeClosed {
		t.Errorf("a site that opened nothing offers node 1: %v", refused)
	}
	if _, refused, _ = Candidates(open(), nodes[:1], ccrow.Want{Count: 1, NodeID: 1, Indexes: []int{9}}, anywhere, nil); refused[1] != NodeCardsNamed {
		t.Errorf("card 9 does not exist: %v", refused)
	}
}

func TestSharesOfEveryCardFitTheNode(t *testing.T) {
	p := open()
	for cards := 1; cards <= 16; cards++ {
		n := node(1, cards, 0)
		n.CPUMillis, n.MemoryBytes = 96_500, 1_081_863_163_904
		cpu, memory, shm, ok := Size(p, n, 1)
		if !ok || cpu*int64(cards) > n.CPUMillis*9/10 || memory*int64(cards) > n.MemoryBytes/10*9+100 || shm != memory/2 {
			t.Fatalf("%d cards: cpu %d memory %d shm %d ok %v", cards, cpu, memory, shm, ok)
		}
	}
	if cpu, memory, _, ok := Size(p, Node{}, 0); !ok || cpu != 2000 || memory != 8<<30 {
		t.Fatalf("without cards: %d %d %v", cpu, memory, ok)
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
		`{"idle_hours":1,"idle_notice_minutes":60}`, `{"deny_networks":["10.0.0.1"]}`, `{"container_network":""}`, `{"container_network":"fd00::/16"}`, `{"container_network":"10.0.0.0/30"}`, `{"cpu_only_memory_bytes":1}`} {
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
