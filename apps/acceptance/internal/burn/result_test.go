package burn

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// On the platform the job writes its result file: one check per GPU by its
// host index, with the burn's metrics, and the passed count as the
// headline; a faulty GPU fails its check with the reason code.
func TestBurnWritesThePlatformResultFile(t *testing.T) {
	f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
	path := filepath.Join(t.TempDir(), "result.json")
	f.env = map[string]string{runkit.EnvResultFile: path, runkit.EnvGPUIndexes: "3,5"}
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	var got runkit.Result
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &got) != nil {
		t.Fatalf("result file: %v %s", err, raw)
	}
	if taken := apptest.Result(t, raw); len(taken.Checks) != 2 || *taken.Checks[1].GPUIndex != 5 {
		t.Fatalf("taken = %+v", taken)
	}
	if got.Schema != 1 || got.Verdict != runkit.VerdictPass || got.Headline == nil || got.Headline.Value != 2 || len(got.Checks) != 2 {
		t.Fatalf("result = %s", raw)
	}
	for i, want := range []int{3, 5} {
		c := got.Checks[i]
		if c.Status != runkit.CheckPass || c.Entity == nil || c.Entity.Kind != "gpu" || *c.Entity.GPUIndex != want || c.Metrics[0].Name != "errors" {
			t.Fatalf("check %d = %+v", i, c)
		}
	}
}

func TestBurnResultFileNamesTheFaultyGPU(t *testing.T) {
	gpus := []GPUResult{{Index: 0, Passed: true, ToolVerdict: VerdictOK, Iterations: 3}, {Index: 1, ToolVerdict: VerdictFaulty, Errors: 4}}
	lookup := func(name string) (string, bool) { return map[string]string{runkit.EnvGPUIndexes: "6,7"}[name], true }
	got := resultFile(lookup, gpus, kit.StatusFailed)
	if got.Verdict != runkit.VerdictFail || got.Checks[1].Status != runkit.CheckFail || got.Checks[1].Code != reasonGPUFaulty ||
		*got.Checks[1].Entity.GPUIndex != 7 || got.Checks[1].Metrics[0].Value != 4 || got.Headline.Value != 1 {
		t.Fatalf("result = %+v", got)
	}
	// Outside the platform the file is not written.
	f := newFakeRun(t, twoGPUs, "issue96-two-gpus-ok.txt", 0)
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d", code)
	}
}
