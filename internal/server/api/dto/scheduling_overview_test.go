package dto

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A card is an array on the wire, the occupants left out when there are none.
func TestOverviewCardWire(t *testing.T) {
	for _, tc := range []struct {
		name string
		card OverviewCard
		wire string
	}{
		{"free", OverviewCard{Index: 0, Model: 0, MemoryMiB: 49152, State: 5}, `[0,0,49152,0,0,5,0]`},
		{"awake and asleep sharing", OverviewCard{Index: 3, Model: 2, MemoryMiB: 81920, AwakePct: 45, SleepingPct: 5, State: 3, Switching: true, Occupants: []int{0, 3}}, `[3,2,81920,45,5,3,1,[0,3]]`},
		{"held outside", OverviewCard{Index: 7, Model: 1, MemoryMiB: 24576, State: 2}, `[7,1,24576,0,0,2,0]`},
		// A job run holds the whole card: occupants are written, [] when none.
		{"held by a job run", OverviewCard{Index: 1, MemoryMiB: 49152, AwakePct: 100, State: 3, JobRun: intRef(2)}, `[1,0,49152,100,0,3,0,[],2]`},
		// A workspace holds the whole card: the job run slot is null.
		{"held by a workspace", OverviewCard{Index: 2, MemoryMiB: 49152, AwakePct: 100, State: 3, Workspace: intRef(1)}, `[2,0,49152,100,0,3,0,[],null,1]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(tc.card)
			if err != nil || string(raw) != tc.wire {
				t.Fatalf("marshal = %s %v, want %s", raw, err, tc.wire)
			}
			var back OverviewCard
			if err := json.Unmarshal([]byte(tc.wire), &back); err != nil || !reflect.DeepEqual(back, tc.card) {
				t.Fatalf("unmarshal = %+v %v, want %+v", back, err, tc.card)
			}
		})
	}
	for _, bad := range []string{`[1,2,3]`, `[1,2,3,4,5,6]`, `[1,2,3,4,5,6,0,[1],9,9,9]`, `[1,2,3,4,5,6,0,[1],null,"x"]`, `[1,2,3,4,5,6,0,[1],"x"]`, `{"index":1}`, `[1,2,3,4,5,"x",0]`, `[1,2,3,4,5,6,2]`, `[1,2,3,4,5,6,0,"x"]`} {
		var card OverviewCard
		if err := json.Unmarshal([]byte(bad), &card); err == nil {
			t.Errorf("%s was read as a card", bad)
		}
	}
}

// The overview's keys and defaults on the wire: empty lists are [] and a node
// without labels or contention carries neither key.
func TestSchedulingOverviewWire(t *testing.T) {
	overview := SchedulingOverview{
		Summary: OverviewSummary{
			Nodes: 2, OnlineNodes: 1, Cards: 5, Awake: 1, Asleep: 0, Free: 1, HeldOutside: 0, JobRun: 1, Workspace: 1, Unhealthy: 0, Offline: 1,
			Contention: OverviewContention{WaitingWakes: 1, HeldRequests: 4, YieldsLastHour: 2},
		},
		States:      []string{"offline", "unhealthy", "job_run", "workspace", "held_outside", "awake", "asleep", "free"},
		Models:      []string{"L20"},
		Deployments: []OverviewDeployment{{ID: 7, Name: "qwen", YieldPolicy: "timeslice"}},
		JobRuns:     []OverviewJobRun{{ID: "jobrun-0123456789ab", App: "acceptance", Job: "burn", InstanceID: "app-0123456789ab", InstanceName: "acceptance"}},
		Workspaces:  []OverviewWorkspace{{ID: "ws-0123456789ab", Name: "dev", App: "compute", InstanceID: "app-0123456789ac", InstanceName: "compute"}},
		Nodes: []OverviewNode{
			{UUID: "n1", Name: "gpu-1", Online: true, Labels: map[string]string{"zone": "a"}, Contention: 6, Cards: []OverviewCard{{MemoryMiB: 49152, AwakePct: 100, State: 5, Switching: true, Occupants: []int{0}}, {Index: 1, MemoryMiB: 49152, State: 7}, {Index: 2, MemoryMiB: 49152, AwakePct: 100, State: 2, JobRun: intRef(0)}, {Index: 3, MemoryMiB: 49152, AwakePct: 100, State: 3, Workspace: intRef(0)}}},
			{UUID: "n2", Name: "gpu-2", Cards: []OverviewCard{{MemoryMiB: 49152}}},
		},
	}
	raw, err := json.Marshal(overview)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"summary":{"nodes":2,"online_nodes":1,"cards":5,"awake":1,"asleep":0,"free":1,"held_outside":0,"job_run":1,"workspace":1,"unhealthy":0,"offline":1,` +
		`"contention":{"waiting_wakes":1,"held_requests":4,"yields_last_hour":2}},` +
		`"states":["offline","unhealthy","job_run","workspace","held_outside","awake","asleep","free"],` +
		`"models":["L20"],"deployments":[{"id":7,"name":"qwen","yield_policy":"timeslice"}],` +
		`"job_runs":[{"id":"jobrun-0123456789ab","app":"acceptance","job":"burn","instance_id":"app-0123456789ab","instance_name":"acceptance"}],` +
		`"workspaces":[{"id":"ws-0123456789ab","name":"dev","app":"compute","instance_id":"app-0123456789ac","instance_name":"compute"}],` +
		`"nodes":[{"uuid":"n1","name":"gpu-1","online":true,"labels":{"zone":"a"},"contention":6,"cards":[[0,0,49152,100,0,5,1,[0]],[1,0,49152,0,0,7,0],[2,0,49152,100,0,2,0,[],0],[3,0,49152,100,0,3,0,[],null,0]]},` +
		`{"uuid":"n2","name":"gpu-2","online":false,"cards":[[0,0,49152,0,0,0,0]]}]}`
	if string(raw) != want {
		t.Fatalf("wire =\n%s\nwant\n%s", raw, want)
	}
	var back SchedulingOverview
	if err := json.Unmarshal(raw, &back); err != nil || !reflect.DeepEqual(back, overview) {
		t.Fatalf("round trip = %+v %v", back, err)
	}
	if strings.Contains(string(raw), `"occupants"`) {
		t.Fatal("a card must not carry a key for its occupants")
	}
}

func intRef(n int) *int { return &n }
