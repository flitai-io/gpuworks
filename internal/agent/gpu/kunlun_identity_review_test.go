package gpu

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// Synthetic VMD addresses exercise the same-domain collision that motivated
// accelerator.NormalizeBDF. Injection must consult the full sysfs address.
func TestKunlunLargePCIDomainIsNotTruncated(t *testing.T) {
	p, raw := kunlunFixture(t)
	*raw = strings.Replace(*raw, "00000000:07:00.0", "00010000:09:00.0", -1)
	oldRead := p.readFile
	p.readFile = func(path string) ([]byte, error) {
		switch path {
		case "/sys/bus/pci/devices/10000:09:00.0/vendor":
			return []byte("0x2057"), nil
		case "/sys/bus/pci/devices/10000:09:00.0/kunlun/xpu0/dev":
			return []byte("195:0"), nil
		case "/sys/bus/pci/devices/10000:09:00.0/numa_node":
			return []byte("-1"), nil
		}
		return oldRead(path)
	}
	cards, err := p.Probe(t.Context())
	if err != nil || len(cards) != 2 || cards[0].PCIeBDF != "10000:09:00.0" || cards[1].PCIeBDF != "0000:09:00.0" || !cards[0].Healthy || !cards[1].Healthy {
		t.Fatalf("%+v %v", cards, err)
	}
	// Name the container runtime: the driver is not what this test is about,
	// and Kunlun refuses rather than assume one.
	if inj := p.RuntimeInjectionForDriver([]int{0, 1}, runtime.TargetNamed("docker")); inj.UnsupportedReason != "" {
		t.Fatal(inj.UnsupportedReason)
	}
	p.readFile = func(path string) ([]byte, error) {
		if strings.Contains(path, "10000:09:00.0") {
			return nil, os.ErrNotExist
		}
		return oldRead(path)
	}
	inj := p.RuntimeInjectionForDriver([]int{0}, runtime.TargetNamed("docker"))
	if !strings.Contains(inj.UnsupportedReason, "/sys/bus/pci/devices/10000:09:00.0/vendor") || !strings.Contains(inj.UnsupportedReason, os.ErrNotExist.Error()) || len(inj.Grant.DockerDeviceArgs()) != 0 {
		t.Fatalf("domain-zero fallback: %+v", inj)
	}
}

func TestKunlunMissingUUIDRetainsIndexMetricsButNotLaunchPermission(t *testing.T) {
	p, raw := kunlunFixture(t)
	*raw = strings.Replace(*raw, "<uuid>GPU-fixture-1</uuid>", "<uuid></uuid>", 1)
	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	metrics, err := p.Metrics(t.Context())
	if err != nil || len(metrics) != 2 || metrics[0].Index != 0 || metrics[0].UUID != "" || metrics[0].Values["gpuworks_gpu_memory_total_bytes"] != 96<<30 {
		t.Fatalf("metrics lost: %+v %v", metrics, err)
	}
	// The named cause matters: refusing for want of a runtime driver would
	// pass this assertion without ever reaching the identity check.
	if inj := p.RuntimeInjectionForDriver([]int{0}, runtime.TargetNamed("docker")); inj.UnsupportedReason != "invalid or duplicate Kunlun device selection" || len(inj.Grant.DockerDeviceArgs()) != 0 {
		t.Fatalf("unidentified card was authorized: %+v", inj)
	}
}

func TestKunlunAvailableRequiresExplicitBrand(t *testing.T) {
	p, raw := kunlunFixture(t)
	*raw = strings.ReplaceAll(*raw, "KUNLUNXIN", "INTEL")
	if p.Available() {
		t.Fatal("a non-Kunlun brand was claimed by the Kunlun prober")
	}
}

func TestKunlunInjectionRequiresProbeBaselineAndManagesWholeInventory(t *testing.T) {
	p, _ := kunlunFixture(t)
	inj := p.RuntimeInjectionForDriver([]int{1}, runtime.TargetNamed("docker"))
	if inj.UnsupportedReason != "Kunlun injection requires a successful probe baseline" || inj.Failure == nil || len(inj.Grant.DockerDeviceArgs()) != 0 || len(inj.ClearEnv) != 0 || len(inj.Grant.Replaces.Devices) != 0 {
		t.Fatalf("injection without probe baseline: %+v", inj)
	}

	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	inj = p.RuntimeInjectionForDriver([]int{1}, runtime.TargetNamed("docker"))
	if inj.UnsupportedReason != "" {
		t.Fatal(inj.UnsupportedReason)
	}
	if strings.Join(inj.Grant.Replaces.Devices, ",") != "/dev/xpu0,/dev/xpu1,/dev/xpuctrl" {
		t.Fatalf("managed device paths = %+v", inj.Grant.Replaces)
	}
	if len(inj.ClearEnv) != 2 || inj.ClearEnv[0] != "XPU_VISIBLE_DEVICES" || inj.ClearEnv[1] != "CUDA_VISIBLE_DEVICES" {
		t.Fatalf("managed environment = %+v", inj.ClearEnv)
	}
	if inj.Env["XPU_VISIBLE_DEVICES"] != "0" || inj.Env["CUDA_VISIBLE_DEVICES"] != "0" {
		t.Fatalf("Docker must use compact container-logical XPU indexes: %+v", inj.Env)
	}
}

func TestKunlunInjectionReadsHostSysfsWhenCLIOnHost(t *testing.T) {
	p, raw := kunlunFixture(t)
	*raw = strings.ReplaceAll(*raw, "P800 PCIe", "P800 OAM")
	*raw = strings.ReplaceAll(*raw, "00000000:07:00.0", "00000000:63:00.0")
	*raw = strings.ReplaceAll(*raw, "<minor_number>0</minor_number>", "<minor_number>2</minor_number>")
	oldStat := p.stat
	p.stat = func(path string) (os.FileInfo, error) {
		if path == "/dev/xpu2" {
			return kunlunDeviceInfo{minor: 2, major: 195, mode: os.ModeDevice | os.ModeCharDevice}, nil
		}
		return oldStat(path)
	}
	p.readFile = nil // Exercise the production sysfs reader with a synthetic host.
	base := "/sys/bus/pci/devices/0000:63:00.0"
	host := withHostRoot(t, base+"/vendor", base+"/device", base+"/kunlun/xpu2/dev", "/sys/class/kunlun/xpuctrl/dev")
	for path, value := range map[string]string{
		base + "/vendor":                "0x1d22",
		base + "/device":                "0x3688",
		base + "/kunlun/xpu2/dev":       "195:2",
		"/sys/class/kunlun/xpuctrl/dev": "195:255",
	} {
		if err := os.WriteFile(filepath.Join(host, path), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	inj := p.RuntimeInjectionForDriver([]int{2}, runtime.TargetNamed("docker"))
	if inj.UnsupportedReason != "" || !strings.Contains(strings.Join(inj.Grant.DockerDeviceArgs(), " "), "/dev/xpu2:/dev/xpu2:rwm") {
		t.Fatalf("host XPU injection: %+v", inj)
	}
}
