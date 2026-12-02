package nccl

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

func lookupMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

// The rank contract (NNODES, NODE_RANK, MASTER_ADDR, MASTER_PORT) and the
// visible GPU count, translated into the exact nccl-tests command line and
// environment.
func TestRankContractTranslation(t *testing.T) {
	// The job's own environment carries strays the translation must not
	// pass on: an old bootstrap id, launcher ranks, a fixed device.
	jobEnviron := []string{
		"PATH=/usr/bin", "NCCL_COMM_ID=stale:1", "NCCL_TESTS_DEVICE=3", "NCCL_TESTS_COMM_RANK=9",
		"RANK=5", "WORLD_SIZE=8", "NCCL_DEBUG=WARN",
	}
	params := Params{Test: "all_reduce", MinBytes: "8", MaxBytes: "128M", Iters: 20, Check: true}
	cases := []struct {
		name     string
		contract map[string]string
		gpus     int
		args     string
		ncclEnv  []string // NCCL_COMM_ID and NCCL_TESTS_* in the tool's environment
	}{
		{
			name: "no contract: one node", contract: nil, gpus: 8,
			args: "-b 8 -e 128M -f 2 -g 8 -n 20 -c 1",
		},
		{
			name: "NNODES=1 ignores the master", contract: map[string]string{"NNODES": "1", "NODE_RANK": "0", "MASTER_ADDR": "10.0.0.1", "MASTER_PORT": "29500"}, gpus: 1,
			args: "-b 8 -e 128M -f 2 -g 1 -n 20 -c 1",
		},
		{
			name: "two nodes, rank 0", contract: map[string]string{"NNODES": "2", "NODE_RANK": "0", "MASTER_ADDR": "10.0.0.1", "MASTER_PORT": "29500"}, gpus: 8,
			args:    "-b 8 -e 128M -f 2 -g 8 -n 20 -c 1",
			ncclEnv: []string{"NCCL_COMM_ID=10.0.0.1:29500", "NCCL_TESTS_COMM_NRANKS=2", "NCCL_TESTS_COMM_RANK=0", "NCCL_TESTS_COMM_LOCAL_RANK=0"},
		},
		{
			name: "four nodes, rank 3, host name", contract: map[string]string{"NNODES": "4", "NODE_RANK": "3", "MASTER_ADDR": "gpu-node-01.cluster.local", "MASTER_PORT": "45678"}, gpus: 2,
			args:    "-b 8 -e 128M -f 2 -g 2 -n 20 -c 1",
			ncclEnv: []string{"NCCL_COMM_ID=gpu-node-01.cluster.local:45678", "NCCL_TESTS_COMM_NRANKS=4", "NCCL_TESTS_COMM_RANK=3", "NCCL_TESTS_COMM_LOCAL_RANK=0"},
		},
		{
			name: "IPv6 master gets brackets", contract: map[string]string{"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "fd00::1", "MASTER_PORT": "29500"}, gpus: 4,
			args:    "-b 8 -e 128M -f 2 -g 4 -n 20 -c 1",
			ncclEnv: []string{"NCCL_COMM_ID=[fd00::1]:29500", "NCCL_TESTS_COMM_NRANKS=2", "NCCL_TESTS_COMM_RANK=1", "NCCL_TESTS_COMM_LOCAL_RANK=0"},
		},
		{
			name: "bracketed IPv6 is accepted", contract: map[string]string{"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "[fd00::1]", "MASTER_PORT": "29500"}, gpus: 4,
			args:    "-b 8 -e 128M -f 2 -g 4 -n 20 -c 1",
			ncclEnv: []string{"NCCL_COMM_ID=[fd00::1]:29500", "NCCL_TESTS_COMM_NRANKS=2", "NCCL_TESTS_COMM_RANK=1", "NCCL_TESTS_COMM_LOCAL_RANK=0"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, err := readWorld(lookupMap(tc.contract))
			if err != nil {
				t.Fatal(err)
			}
			tester := &ncclTester{Dir: "/opt/nccl-tests/bin", Environ: func() []string { return jobEnviron }}
			devices := make([]kit.Device, tc.gpus)
			cmd := tester.Command(params, w, devices)
			if cmd.Path != "/opt/nccl-tests/bin/all_reduce_perf" || strings.Join(cmd.Args, " ") != tc.args {
				t.Fatalf("command %s %v", cmd.Path, cmd.Args)
			}
			var ncclEnv []string
			for _, kv := range cmd.Env {
				if strings.HasPrefix(kv, "NCCL_COMM_ID=") || strings.HasPrefix(kv, "NCCL_TESTS_") {
					ncclEnv = append(ncclEnv, kv)
				}
			}
			if !slices.Equal(ncclEnv, tc.ncclEnv) {
				t.Fatalf("nccl-tests environment %v, want %v", ncclEnv, tc.ncclEnv)
			}
			// Everything else of the job's environment is passed on, and
			// the device order is the one the record uses.
			for _, keep := range []string{"PATH=/usr/bin", "NCCL_DEBUG=WARN", "CUDA_DEVICE_ORDER=PCI_BUS_ID"} {
				if !slices.Contains(cmd.Env, keep) {
					t.Errorf("environment lacks %s: %v", keep, cmd.Env)
				}
			}
		})
	}
}

func TestRankContractRefusals(t *testing.T) {
	for _, bad := range []map[string]string{
		{"NNODES": "0"},
		{"NNODES": "two"},
		{"NNODES": "5000"},
		{"NODE_RANK": "1"},
		{"NNODES": "2", "NODE_RANK": "2", "MASTER_ADDR": "10.0.0.1", "MASTER_PORT": "29500"},
		{"NNODES": "2", "NODE_RANK": "-1", "MASTER_ADDR": "10.0.0.1", "MASTER_PORT": "29500"},
		{"NNODES": "2", "NODE_RANK": "1", "MASTER_PORT": "29500"},
		{"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "10.0.0.1"},
		{"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "10.0.0.1", "MASTER_PORT": "70000"},
		{"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "host name", "MASTER_PORT": "29500"},
		{"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "10.0.0.1:29500", "MASTER_PORT": "29500"},
		{"NNODES": "2", "NODE_RANK": "1", "MASTER_ADDR": "-bad", "MASTER_PORT": "29500"},
	} {
		if w, err := readWorld(lookupMap(bad)); err == nil {
			t.Errorf("%v accepted as %+v", bad, w)
		}
	}
	// A missing NODE_RANK on a multi-node run is rank 0.
	w, err := readWorld(lookupMap(map[string]string{"NNODES": "2", "MASTER_ADDR": "10.0.0.1", "MASTER_PORT": "29500"}))
	if err != nil || w.Rank != 0 || !w.MultiNode() {
		t.Fatalf("%+v %v", w, err)
	}
}

func TestCheckOffPassesCZero(t *testing.T) {
	w, _ := readWorld(lookupMap(nil))
	tester := &ncclTester{Dir: "/x", Environ: func() []string { return nil }}
	cmd := tester.Command(Params{Test: "sendrecv", MinBytes: "1M", MaxBytes: "1G", Iters: 5}, w, make([]kit.Device, 2))
	if cmd.Path != "/x/sendrecv_perf" || strings.Join(cmd.Args, " ") != "-b 1M -e 1G -f 2 -g 2 -n 5 -c 0" {
		t.Fatalf("command %s %v", cmd.Path, cmd.Args)
	}
}

func TestSizes(t *testing.T) {
	for in, want := range map[string]int64{"8": 8, "512K": 512 << 10, "128M": 128 << 20, "1g": 1 << 30, "64G": 64 << 30} {
		if got, err := ParseSize(in); err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "0", "1.5M", "-8", "8 M", "8T", "65G", "999999999999G", "M", "8MB", "0x10"} {
		if _, err := ParseSize(bad); err == nil {
			t.Errorf("ParseSize(%q) accepted", bad)
		}
	}
	if _, err := readParams(testParams, lookupMap(map[string]string{"MIN_BYTES": "1G", "MAX_BYTES": "1M"})); err == nil || !strings.Contains(err.Error(), "MIN_BYTES") {
		t.Fatalf("MIN_BYTES above MAX_BYTES: %v", err)
	}
}
