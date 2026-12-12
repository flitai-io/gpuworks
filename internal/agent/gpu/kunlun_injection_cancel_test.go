package gpu

import (
	"context"
	"os"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// Inventory is not the last operation in an injection: cancellation can arrive
// while the selected device identities are being checked against sysfs.
func TestKunlunInjectionCanceledDuringDeviceValidation(t *testing.T) {
	p, _ := kunlunFixture(t)
	if _, err := p.Probe(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	inspect := p.stat
	p.stat = func(path string) (os.FileInfo, error) {
		info, err := inspect(path)
		if path == "/dev/xpuctrl" {
			cancel()
		}
		return info, err
	}
	injection := p.runtimeInjectionForDriver(ctx, []int{0, 1}, runtime.TargetNamed(runtime.DriverDocker), 1)
	if !strings.Contains(injection.UnsupportedReason, "context canceled") {
		t.Fatalf("canceled device validation accepted: %+v", injection)
	}
	if len(injection.Grant.DockerDeviceArgs()) != 0 || len(injection.Env) != 0 || len(injection.Mounts) != 0 {
		t.Fatalf("canceled validation exposed partial resources: %+v", injection)
	}
}
