package runkit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func lookupMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

// The container's index i of a card is the host's index the platform
// lists at i; outside the platform it is i.
func TestHostGPUIndex(t *testing.T) {
	on := lookupMap(map[string]string{EnvGPUIndexes: "2, 5,7"})
	for i, want := range []int{2, 5, 7, 3} {
		if got := HostGPUIndex(on, i); got != want {
			t.Fatalf("index %d = %d, want %d", i, got, want)
		}
	}
	if HostGPUIndex(lookupMap(nil), 1) != 1 || HostGPUIndex(lookupMap(map[string]string{EnvGPUIndexes: "x"}), 0) != 0 {
		t.Fatal("outside the platform")
	}
}

// The file is written whole with schema 1, replacing what was there, and
// readable by any user; without a path nothing is written.
func TestWriteResult(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "result.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Result{Verdict: VerdictWarn, Headline: &Headline{Label: Text{EN: "Avg"}, Value: 1.5, Unit: "GB/s"},
		Checks: []Check{{ID: "c", Status: CheckWarn, Entity: GPU(3), Metrics: []Metric{{Name: "m", Value: 2}}}}}
	if err := WriteResult(lookupMap(map[string]string{EnvResultFile: path}), r); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	want := `{"schema":1,"verdict":"warn","headline":{"label":{"en":"Avg"},"value":1.5,"unit":"GB/s"},` +
		`"checks":[{"id":"c","status":"warn","entity":{"kind":"gpu","gpu_index":3},"metrics":[{"name":"m","value":2}]}]}`
	if string(raw) != want {
		t.Fatalf("file = %s\nwant   %s", raw, want)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %v", info.Mode())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("left behind %v", entries)
	}
	var back Result
	if json.Unmarshal(raw, &back) != nil || back.Schema != 1 {
		t.Fatal("round trip")
	}
	if err := WriteResult(lookupMap(nil), r); err != nil {
		t.Fatal(err)
	}
}
