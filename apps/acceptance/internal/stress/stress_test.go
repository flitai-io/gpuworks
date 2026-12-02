package stress

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// testdata/captured-cpu-vm-verify-20s.txt was captured on a node (stress-ng
// V0.20.01, 20 CPU and 2 VM stressors, --verify). testdata/derived-vm-bit-
// errors.txt is the same run with a VM stressor failing as stress-ng's
// stress-vm.c words it ("detected N bit errors while stressing memory")
// and the summary it then prints; no node at hand has bad memory.
func parse(t *testing.T, name string) Report {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	p := NewParser()
	for _, l := range strings.Split(string(raw), "\n") {
		p.Line(l)
	}
	return p.Report()
}

func valid(t *testing.T, r runkit.Result) {
	t.Helper()
	r.Schema = 1
	raw, _ := json.Marshal(r)
	apptest.Result(t, raw)
}

func TestCapturedPass(t *testing.T) {
	rep := parse(t, "captured-cpu-vm-verify-20s.txt")
	if len(rep.Metrics) != 2 || rep.Metrics[0].Stressor != "cpu" || rep.Metrics[0].BogoOpsPerS != 14917.30 || rep.Passed["cpu"] != 20 ||
		rep.Passed["vm"] != 2 || len(rep.Failed) != 0 || !rep.Completed || !rep.Successful {
		t.Fatalf("%+v", rep)
	}
	res := Judge(rep, 0)
	valid(t, res)
	if res.Verdict != "pass" || len(res.Checks) != 2 || res.Headline.Value != 14917.30 || res.Checks[1].ID != "stress_vm" {
		t.Fatalf("%+v", res)
	}
}

func TestBitErrorsFail(t *testing.T) {
	rep := parse(t, "derived-vm-bit-errors.txt")
	if rep.Failed["vm"] != 1 || rep.Successful || len(rep.Problems) != 2 {
		t.Fatalf("%+v", rep)
	}
	res := Judge(rep, 2)
	valid(t, res)
	vm := res.Checks[1]
	if res.Verdict != "fail" || vm.Status != "fail" || vm.Code != codeStressorFailed || !strings.Contains(vm.Params["message"], "bit errors") ||
		res.Checks[0].Status != "pass" || len(res.Checks) != 2 {
		t.Fatalf("%+v", res)
	}
}

// A run cut short (no closing line) or one that exits non-zero without a
// failed stressor fails as incomplete; untrustworthy metrics warn.
func TestIncompleteAndUntrusted(t *testing.T) {
	p := NewParser()
	p.Line("stress-ng: info:  [1] dispatching hogs: 2 cpu")
	res := Judge(p.Report(), 0)
	if res.Verdict != "fail" || res.Checks[len(res.Checks)-1].Code != codeIncomplete {
		t.Fatalf("%+v", res)
	}
	rep := parse(t, "captured-cpu-vm-verify-20s.txt")
	rep.Untrustworthy = 1
	res = Judge(rep, 0)
	valid(t, res)
	if res.Verdict != "warn" {
		t.Fatalf("%+v", res)
	}
	if res := Judge(parse(t, "captured-cpu-vm-verify-20s.txt"), 3); res.Verdict != "fail" {
		t.Fatalf("exit 3: %+v", res)
	}
}
