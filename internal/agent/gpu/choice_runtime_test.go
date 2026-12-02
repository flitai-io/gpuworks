package gpu

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/accelerator"
)

// Use a registered prober identity with synthetic runtime facts. The standalone
// selection policy can be exercised without adding a discovery-only vendor.
func discoveryOnlyRuntime(vendor string) (bool, bool) {
	if vendor == accelerator.VendorKunlunxin {
		return false, true
	}
	return accelerator.WorkloadRuntimeDeclared(vendor)
}

func TestDiscoveryOnlySelection(t *testing.T) {
	monitor := &choiceTestProber{vendor: accelerator.VendorKunlunxin, available: true}
	nvidia := &choiceTestProber{vendor: accelerator.VendorNVIDIA, available: true}
	nvidiaFailed := &choiceTestProber{vendor: accelerator.VendorNVIDIA}
	ppu := &choiceTestProber{vendor: accelerator.VendorPPU, available: true}
	ppuFailed := &choiceTestProber{vendor: accelerator.VendorPPU}
	unknown := &choiceTestProber{vendor: "unknown", available: true}
	for _, tc := range []struct {
		name    string
		probers []Prober
		bus     []string
		want    Prober
	}{
		{"failed workload stays visible", []Prober{monitor, nvidiaFailed}, []string{"kunlunxin", "nvidia"}, nvidiaFailed},
		{"both tools work", []Prober{monitor, nvidia}, []string{"kunlunxin", "nvidia"}, nvidia},
		{"monitor only", []Prober{monitor, nvidia}, []string{"kunlunxin"}, monitor},
		{"no PCI facts use old order", []Prober{monitor, nvidia}, nil, monitor},
		{"unknown vendor keeps old order", []Prober{unknown, nvidia}, []string{"nvidia"}, unknown},
		{"unknown PCI vendor is not workload evidence", []Prober{monitor, unknown}, []string{"unknown"}, monitor},
		{"keep native priority", []Prober{monitor, ppu, nvidia}, []string{"ppu", "nvidia"}, ppu},
		{"working physical NVIDIA beats failed PPU", []Prober{monitor, ppuFailed, nvidia}, []string{"ppu", "nvidia"}, nvidia},
		{"compatibility CLI cannot hide failed PPU", []Prober{monitor, ppuFailed, nvidia}, []string{"ppu"}, ppuFailed},
		{"workload where monitor also failed", []Prober{&choiceTestProber{vendor: monitor.Vendor()}, nvidia}, []string{"nvidia"}, nvidia},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := make(map[string]bool, len(tc.bus))
			for _, v := range tc.bus {
				bus[v] = true
			}
			if got := selectAvailable(tc.probers, func(v string) bool { return bus[v] }, discoveryOnlyRuntime); got != tc.want {
				t.Fatalf("selected %v, want %v", got, tc.want)
			}
		})
	}
	probers := []Prober{monitor, nvidiaFailed}
	if chosenProber(probers, monitor.Vendor()) != monitor || chosenProber(probers, nvidiaFailed.Vendor()) != nvidiaFailed {
		t.Fatal("explicit choice did not keep the named backend")
	}
}

func TestDiscoveryOnlyPCIQualification(t *testing.T) {
	for _, tc := range []struct {
		name, vendor, id, device, driver string
		kfd, wantWorkload                bool
	}{
		{"AMD display only", "amd", "0x1002", "0x1586", "amdgpu", false, false},
		{"AMD compute", "amd", "0x1002", "0x1586", "amdgpu", true, true},
		{"AMD foreign driver despite KFD", "amd", "0x1002", "0x1586", "pci-stub", true, false},
		{"NVIDIA VFIO", "nvidia", "0x10de", "0x2204", "vfio-pci", false, false},
		{"NVIDIA PCI stub", "nvidia", "0x10de", "0x2204", "pci-stub", false, false},
		{"NVIDIA other driver", "nvidia", "0x10de", "0x2204", "nouveau", false, false},
		{"NVIDIA unbound", "nvidia", "0x10de", "0x2204", "", false, true},
		{"NVIDIA native", "nvidia", "0x10de", "0x2204", "nvidia", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeBusCard(t, root, "0000:43:00.0", tc.id, tc.device, "0x030000", tc.driver)
			if tc.kfd {
				writeAMDCensusCompute(t, root)
			}
			_, physical := pciBusVendors(root, os.ReadFile)
			monitor := &choiceTestProber{vendor: accelerator.VendorKunlunxin, available: true}
			workload := &choiceTestProber{vendor: tc.vendor}
			want := monitor
			if tc.wantWorkload {
				want = workload
			}
			if got := selectAvailable([]Prober{monitor, workload}, physical, discoveryOnlyRuntime); got != want {
				t.Fatalf("selected %v, want %v", got, want)
			}
		})
	}
}

func TestAutomaticSelectionBlockedKFDReadIsBoundedAcrossRedetections(t *testing.T) {
	newBus := func() string {
		root := t.TempDir()
		writeBusCard(t, root, "0000:43:00.0", "0x1002", "0x1586", "0x030000", "amdgpu")
		writeAMDCensusCompute(t, root)
		return root
	}
	started, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	var reads atomic.Int32
	blocked := func(path string) ([]byte, error) {
		if strings.Contains(path, "/kfd/topology/") {
			if reads.Add(1) == 1 {
				close(started)
			}
			<-release
		}
		return os.ReadFile(path)
	}
	monitor := &choiceTestProber{vendor: accelerator.VendorKunlunxin, available: true}
	amd := &choiceTestProber{vendor: accelerator.VendorAMD, available: true}
	redetect := func(root string) Prober {
		_, physical := pciBusVendors(root, blocked)
		return selectAvailable([]Prober{monitor, amd}, physical, discoveryOnlyRuntime)
	}
	result := make(chan Prober, 1)
	root := newBus()
	go func() { result <- redetect(root) }()
	select {
	case <-started:
	case <-time.After(3 * censusAMDReadTimeout):
		t.Fatal("did not start the KFD qualification read")
	}
	select {
	case got := <-result:
		if got != monitor {
			t.Fatalf("blocked AMD read hid discovery-only vendor: %v", got)
		}
	case <-time.After(3 * censusAMDReadTimeout):
		t.Fatal("automatic selection waited for the kernel read")
	}
	if got := redetect(newBus()); got != monitor || reads.Load() != 1 {
		t.Fatalf("redetection selected %v and started %d KFD reads", got, reads.Load())
	}
	unblock()
	if got := redetect(newBus()); got != amd {
		t.Fatalf("fresh redetection after KFD read recovered selected %v", got)
	}
}

func TestAMDDiscoveryDoesNotStartAnotherBlockedDeviceRead(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	defer func() {
		close(release)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if _, err := boundedSysfsRead(ctx, &amdDiscoveryRead, func() (struct{}, error) { return struct{}{}, nil }); err != nil {
			t.Error("AMD discovery did not release its read slot after unblocking")
		}
	}()
	var reads atomic.Int32
	read := func(string) ([]byte, error) {
		if reads.Add(1) == 1 {
			close(started)
		}
		<-release
		return nil, os.ErrNotExist
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan bool, 1)
	go func() { done <- (&AMDProber{readFile: read}).available(ctx) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("did not start the AMD device read")
	}
	cancel()
	select {
	case available := <-done:
		if available {
			t.Fatal("canceled discovery marked AMD available")
		}
	case <-time.After(time.Second):
		t.Fatal("canceled discovery waited for the kernel read")
	}
	ctx, cancelRetry := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancelRetry()
	if (&AMDProber{readFile: read}).available(ctx) || reads.Load() != 1 {
		t.Fatalf("a fresh AMD prober started another device read (reads=%d)", reads.Load())
	}
}
