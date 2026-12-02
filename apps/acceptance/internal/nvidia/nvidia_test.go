package nvidia

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// Output of `nvidia-smi --query-gpu=index,name,uuid --format=csv,noheader`
// on an eight-GPU node; UUIDs shortened.
const eightGPUs = `0, NVIDIA H20, GPU-aaaa0000
1, NVIDIA H20, GPU-aaaa0001
2, NVIDIA H20, GPU-aaaa0002
3, NVIDIA H20, GPU-aaaa0003
4, NVIDIA H20, GPU-aaaa0004
5, NVIDIA H20, GPU-aaaa0005
6, NVIDIA H20, GPU-aaaa0006
7, NVIDIA H20, GPU-aaaa0007
`

func uuids(devs []kit.Device) string {
	var out []string
	for i, d := range devs {
		if d.Index != i {
			return "bad index"
		}
		out = append(out, strings.TrimPrefix(d.UUID, "GPU-aaaa"))
	}
	return strings.Join(out, ",")
}

func TestApplyVisible(t *testing.T) {
	all, err := ParseQuery(eightGPUs)
	if err != nil || len(all) != 8 || all[3].Name != "NVIDIA H20" {
		t.Fatalf("%v %v", all, err)
	}
	for visible, want := range map[string]string{
		"0,1":                         "0000,0001",
		"3, 1":                        "0003,0001",
		"GPU-aaaa0005,GPU-aaaa0002":   "0005,0002",
		"GPU-aaaa0006,9,1":            "0006",
		"":                            "",
		"-1":                          "",
		"1,1":                         "0001",
		"MIG-0c7e5a4b-1234,0":         "",
		"7,GPU-aaaa0000,GPU-bbbb0000": "0007,0000",
	} {
		if got := uuids(ApplyVisible(all, visible)); got != want {
			t.Errorf("CUDA_VISIBLE_DEVICES=%q: %s, want %s", visible, got, want)
		}
	}
}

func TestParseQueryRefusesOtherOutput(t *testing.T) {
	for _, bad := range []string{"NVIDIA-SMI has failed\n", "x, NVIDIA H20, GPU-1\n"} {
		if _, err := ParseQuery(bad); err == nil {
			t.Errorf("parsed %q", bad)
		}
	}
	if devs, err := ParseQuery("0, Some, Odd, Name, GPU-1\n"); err != nil || devs[0].Name != "Some, Odd, Name" {
		t.Fatalf("%v %v", devs, err)
	}
}

func fakeSMI(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "nvidia-smi")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestProber(t *testing.T) {
	ctx := context.Background()
	ok := fakeSMI(t, `[ "$1" = "--query-gpu=index,name,uuid" ] && [ "$2" = "--format=csv,noheader" ] || exit 9
cat <<'EOF'
`+eightGPUs+`EOF`)
	devs, err := Prober{SMI: ok}.Devices(ctx, env(nil))
	if err != nil || len(devs) != 8 {
		t.Fatalf("%v %v", devs, err)
	}
	devs, err = Prober{SMI: ok}.Devices(ctx, env(map[string]string{"CUDA_VISIBLE_DEVICES": "2,5"}))
	if err != nil || uuids(devs) != "0002,0005" {
		t.Fatalf("%v %v", devs, err)
	}

	none := fakeSMI(t, `echo "No devices were found"; exit 6`)
	if _, err := (Prober{SMI: none}).Devices(ctx, env(nil)); err == nil || !strings.Contains(err.Error(), "exited with 6: No devices were found") {
		t.Fatalf("no devices: %v", err)
	}
	if _, err := (Prober{SMI: filepath.Join(t.TempDir(), "nvidia-smi")}).Devices(ctx, env(nil)); !errors.Is(err, ErrNoSMI) {
		t.Fatalf("missing nvidia-smi: %v", err)
	}
	garbage := fakeSMI(t, `echo "Failed to initialize NVML: Driver/library version mismatch"`)
	if _, err := (Prober{SMI: garbage}).Devices(ctx, env(nil)); err == nil {
		t.Fatal("garbage accepted")
	}
	hang := fakeSMI(t, `exec sleep 30`)
	if _, err := (Prober{SMI: hang, Timeout: 100_000_000}).Devices(ctx, env(nil)); err == nil {
		t.Fatal("a hanging nvidia-smi was not timed out")
	}
}
