package app

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/agent/engine"
	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/agent/gpu/pcilink"
	"gpuworks.ai/gpuworks/internal/proto"
)

// Somebody outside the platform holds card 1. The card stays reported with
// their process, a listing that cannot be read keeps the last answer, and a
// card confirmed free is released after the usual rounds. This runs the real
// NodeRuntime.CardHealthFindings through the real IluvatarProber with a
// temporary ixsmi, so it covers the vendor's comma-and-quote command line
// without a GPU.
func TestAnIluvatarProcessOutsideThePlatformStaysReportedUntilReleased(t *testing.T) {
	dir := t.TempDir()
	apps := filepath.Join(dir, "apps.csv")
	t.Setenv("PATH", dir)
	t.Setenv("GPUWORKS_IXSMI_REPLAY", apps)
	script := `#!/bin/sh
case "$1" in
--query-compute-apps=*) exec /bin/cat "$GPUWORKS_IXSMI_REPLAY" ;;
*) echo "unexpected ixsmi query: $*" >&2; exit 85 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "ixsmi"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	n := newNodeRuntime(slog.New(slog.DiscardHandler), nil, t.TempDir(), "none", &gpu.IluvatarProber{}, nil)
	n.cards.heldCards = func() engine.HeldCards { return engine.HeldCards{} }
	n.cards.pcie.reader = pcilink.Reader{Root: t.TempDir()}

	cards := func() []proto.GPUInfo {
		return []proto.GPUInfo{
			{Index: 0, Vendor: accelerator.VendorIluvatar, PCIeBDF: "0000:35:00.0", Healthy: true},
			{Index: 1, Vendor: accelerator.VendorIluvatar, PCIeBDF: "0000:36:00.0", Healthy: true},
		}
	}
	read := func(sample string, want int) {
		t.Helper()
		if err := os.WriteFile(apps, []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
		gpus := cards()
		n.CardHealthFindings(t.Context(), gpus, true)
		if got := gpus[0].ForeignProcesses; len(got) != 0 {
			t.Fatalf("card 0 = %+v, want no process outside the platform", got)
		}
		got := gpus[1].ForeignProcesses
		if len(got) != want {
			t.Fatalf("card 1 has %d processes outside the platform, want %d: %+v", len(got), want, got)
		}
		if want == 0 {
			return
		}
		// ixsmi prints the whole command line, including its comma and
		// quotation marks, but the report names only the executable:
		// arguments can contain credentials.
		const name = "python3"
		if got[0].PID != 1522991 || got[0].Name != name || got[0].MemoryBytes != 3138<<20 {
			t.Fatalf("card 1 process = %+v", got[0])
		}
	}

	// The capture has a VLLM engine on a card this report does not include,
	// and the outside process on card 1.
	capture, err := os.ReadFile(filepath.Join("..", "gpu", "testdata", "ixsmi-mr-v100-apps.txt"))
	if err != nil {
		t.Fatal(err)
	}
	read(string(capture), 1)
	// A partial row is not a free card: the last complete answer stands.
	read("1522991, truncated\n", 1)
	for i := 1; i < occupancyReleaseRounds; i++ {
		read("", 1)
	}
	read("", 0)
}
