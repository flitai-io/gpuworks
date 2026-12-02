package nccl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// testdata/captured-nic-socket-two-gpus.txt is nccl-nic with TRANSPORT=socket
// captured on a node with two PCIe GPUs: every channel "via NET/Socket".
func TestNICForcesTheNetworkTransport(t *testing.T) {
	f := newFakeRun(t, "captured-nic-socket-two-gpus.txt", 0)
	f.mode = NIC
	path := filepath.Join(t.TempDir(), "result.json")
	f.env = map[string]string{runkit.EnvResultFile: path, "TRANSPORT": "socket", "MIN_BUSBW_GBS": "0.5"}
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	tool := f.tool()
	for _, want := range []string{"NCCL_P2P_DISABLE=1", "NCCL_SHM_DISABLE=1", "NCCL_NET=Socket", "NCCL_IB_DISABLE=1", "NCCL_DEBUG=INFO"} {
		if !strings.Contains(tool[2], want) {
			t.Errorf("tool env %q lacks %s", tool[2], want)
		}
	}
	r := f.record()
	if r.Transport != "NET/Socket" || r.Params.Transport != "socket" || r.Status != kit.StatusPassed {
		t.Fatalf("record %+v %+v", r.Header, r.Transport)
	}
	res := readResultFile(t, path)
	if res.Checks[0].Params["transport"] != "NET/Socket" || res.Checks[0].Params["min"] != "0.5" || res.Headline.Value != 0.873689 {
		t.Fatalf("result %+v", res)
	}
	// Above the measured bandwidth the run fails with its code.
	f = newFakeRun(t, "captured-nic-socket-two-gpus.txt", 0)
	f.mode = NIC
	f.env = map[string]string{runkit.EnvResultFile: path, "TRANSPORT": "socket", "MIN_BUSBW_GBS": "100"}
	if code := f.run(context.Background()); code != kit.ExitFailed {
		t.Fatalf("exit %d", code)
	}
	if res := readResultFile(t, path); res.Verdict != "fail" || res.Checks[0].Code != reasonBusBWLow {
		t.Fatalf("threshold %+v", res)
	}
}

// Not applicable, exit 0, tool not run: TRANSPORT=ib without an RDMA
// adapter, or a single GPU.
func TestNICNotApplicable(t *testing.T) {
	f := newFakeRun(t, "captured-nic-socket-two-gpus.txt", 0)
	f.mode = NIC
	path := filepath.Join(t.TempDir(), "result.json")
	f.env = map[string]string{runkit.EnvResultFile: path}
	if code := f.run(context.Background()); code != 0 || f.tool() != nil {
		t.Fatalf("exit %d tool %v", code, f.tool())
	}
	if res := readResultFile(t, path); res.Verdict != "pass" || res.Checks[0].Status != runkit.CheckNA || res.Checks[0].Code != reasonNoRDMA {
		t.Fatalf("no rdma %+v", res)
	}
	// An adapter in sysfs is not enough without its devices.
	_ = os.MkdirAll(filepath.Join(f.sysRoot, "class", "infiniband", "mlx5_0"), 0o755)
	if code, msg := netApplicable(f.sysRoot, TransportIB, 2); code == "" && !dirExists("/dev/infiniband") {
		t.Fatalf("applicable without /dev/infiniband: %s", msg)
	}
	if code, _ := netApplicable(f.sysRoot, TransportSocket, 1); code != reasonOneGPU {
		t.Fatalf("one gpu: %s", code)
	}
}

func dirExists(p string) bool { _, err := os.Stat(p); return err == nil }

// A NIC run in which NCCL still used P2P or SHM did not test the adapters.
func TestNICFailsWhenNotForced(t *testing.T) {
	p := Params{Test: "all_reduce", Check: true}
	rep := TestReport{Rows: []Row{{SizeBytes: 8}}, Concluded: true, Ranks: []RankDevice{{}, {}}, Transports: map[string]int{"NET/Socket": 3, "P2P": 1}}
	if status, reason, _ := judge(p, World{Size: 1}, rep, 0, true); status != kit.StatusFailed || reason != reasonNotForced {
		t.Fatalf("%s %s", status, reason)
	}
	if status, _, _ := judge(p, World{Size: 1}, rep, 0, false); status != kit.StatusPassed {
		t.Fatalf("not forced: %s", status)
	}
}
