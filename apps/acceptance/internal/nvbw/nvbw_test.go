package nvbw

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// testdata/captured-two-gpus-no-p2p.json was captured on a node with a Quadro
// RTX 8000 and an RTX 2080 Ti on PCIe without peer access (device to
// device is waived). testdata/derived-two-gpus-p2p-one-slow.json follows
// nvbandwidth v0.9's json_output.cpp (the same keys, "N/A" cells and
// statuses) with made-up values: one slow host link and a device-to-device
// testcase in error, which no node at hand produces.
func load(t *testing.T, name string) Report {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func valid(t *testing.T, r runkit.Result) {
	t.Helper()
	r.Schema = 1
	raw, _ := json.Marshal(r)
	apptest.Result(t, raw)
}

func TestCapturedTwoGPUsWithoutPeerAccess(t *testing.T) {
	rep := load(t, "captured-two-gpus-no-p2p.json")
	if rep.Version != "v0.9" || len(rep.Testcases) != 4 {
		t.Fatalf("%+v", rep)
	}
	h2d, _ := rep.Testcase(tcH2D)
	if v, ok := h2d.Column(1); !ok || v != 6.21519 {
		t.Fatalf("h2d gpu1 %v %v", v, ok)
	}
	res := Judge(rep, 2, Thresholds{H2D: 6.25}, func(i int) int { return i })
	valid(t, res)
	// GPU 0 reaches 6.27 GB/s host to device, GPU 1 6.22: below 6.25.
	want := []struct {
		id     string
		gpu    int
		status string
	}{{"nvbw_h2d", 0, "pass"}, {"nvbw_h2d", 1, "fail"}, {"nvbw_d2h", 0, "pass"}, {"nvbw_d2h", 1, "pass"}}
	for i, w := range want {
		c := res.Checks[i]
		if c.ID != w.id || *c.Entity.GPUIndex != w.gpu || c.Status != w.status {
			t.Fatalf("check %d = %+v", i, c)
		}
	}
	if res.Checks[1].Code != codeH2DLow || res.Checks[1].Params["min"] != "6.25" {
		t.Fatalf("low h2d %+v", res.Checks[1])
	}
	if d2d := res.Checks[4]; d2d.Status != runkit.CheckNA || d2d.Code != codeNoPeers || d2d.Entity.Kind != "node" {
		t.Fatalf("d2d %+v", d2d)
	}
	if res.Verdict != runkit.VerdictFail || res.Headline.Value != 6.21519 {
		t.Fatalf("verdict %s headline %+v", res.Verdict, res.Headline)
	}
	// Without thresholds the same figures pass.
	if res := Judge(rep, 2, Thresholds{}, func(i int) int { return i }); res.Verdict != runkit.VerdictPass {
		t.Fatalf("no thresholds: %+v", res)
	}
}

func TestDeviceToDeviceAndErrors(t *testing.T) {
	rep := load(t, "derived-two-gpus-p2p-one-slow.json")
	res := Judge(rep, 2, Thresholds{D2D: 392.2}, func(i int) int { return i + 2 })
	valid(t, res)
	var d2d []runkit.Check
	for _, c := range res.Checks {
		if c.ID == "nvbw_d2d" {
			d2d = append(d2d, c)
		}
	}
	// Row minima: GPU 0 392.161 (below), GPU 1 392.413.
	if len(d2d) != 2 || d2d[0].Status != "fail" || *d2d[0].Entity.GPUIndex != 2 || d2d[1].Status != "pass" || d2d[0].Metrics[0].Value != 392.161 {
		t.Fatalf("d2d %+v", d2d)
	}
	// A testcase in error is a failed check of the node.
	broken := Report{Testcases: []Testcase{{Name: tcH2D, Status: "Error", Error: "cuda failure"}}}
	res = Judge(broken, 1, Thresholds{}, func(i int) int { return i })
	if len(res.Checks) != 2 || res.Checks[0].Code != codeTestError || res.Checks[0].Params["message"] != "cuda failure" ||
		res.Checks[1].Params["message"] != "the testcase is missing from the output" || res.Verdict != "fail" {
		t.Fatalf("errors %+v", res)
	}
	if _, err := Parse([]byte("nvbandwidth: error while loading shared libraries")); !errors.Is(err, ErrNotOutput) {
		t.Fatalf("garbage: %v", err)
	}
}
