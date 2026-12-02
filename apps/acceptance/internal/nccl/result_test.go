package nccl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

func readResultFile(t *testing.T, path string) runkit.Result {
	t.Helper()
	raw, err := os.ReadFile(path)
	var r runkit.Result
	if err != nil || json.Unmarshal(raw, &r) != nil {
		t.Fatalf("result file: %v %s", err, raw)
	}
	apptest.Result(t, raw)
	return r
}

// On the platform the job writes its result file: the average bus
// bandwidth as the headline and a check of the node with how many sizes
// came back wrong; wrong values fail it with their reason.
func TestAllReduceWritesThePlatformResultFile(t *testing.T) {
	f := newFakeRun(t, "issue290-one-node-eight-gpus.txt", 0)
	path := filepath.Join(t.TempDir(), "result.json")
	f.env = map[string]string{runkit.EnvResultFile: path}
	if code := f.run(context.Background()); code != 0 {
		t.Fatalf("exit %d\n%s", code, f.stdout.String())
	}
	r := readResultFile(t, path)
	if r.Schema != 1 || r.Verdict != runkit.VerdictPass || r.Headline == nil || r.Headline.Value != 439.369 || r.Headline.Unit != "GB/s" ||
		len(r.Checks) != 1 || r.Checks[0].Entity.Kind != "node" || metric(r.Checks[0], "wrong") != 0 || metric(r.Checks[0], "avg_busbw") != 439.369 {
		t.Fatalf("result = %+v", r)
	}

	f = newFakeRun(t, "issue131-wrong-values.txt", 0)
	f.env = map[string]string{runkit.EnvResultFile: path}
	f.run(context.Background())
	r = readResultFile(t, path)
	if r.Verdict != runkit.VerdictFail || r.Checks[0].Status != runkit.CheckFail || r.Checks[0].Code != reasonWrongValues || metric(r.Checks[0], "wrong") != 50 {
		t.Fatalf("wrong values = %+v", r)
	}
}

func metric(c runkit.Check, name string) float64 {
	for _, m := range c.Metrics {
		if m.Name == name {
			return m.Value
		}
	}
	return -1
}
