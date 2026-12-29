package engine

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// A compute container's container gets its cards exactly as an instance's does; its
// own environment and mounts stay, and a refusal leaves the workload as it
// was.
func TestGrantDevicesGivesAComputeContainerItsCards(t *testing.T) {
	grant := runtime.DeviceGrant{Devices: []runtime.Device{{Path: "/dev/davinci1", Access: runtime.DeviceAccessAll}}}
	e := NewWithProber(&headlessTestDriver{name: "docker"}, nil, slog.Default(), t.TempDir(), injectionProber{inj: gpu.RuntimeInjection{
		Env: map[string]string{"ASCEND_VISIBLE_DEVICES": "1,3"}, Grant: grant,
	}})
	cc := runtime.WorkloadSpec{Name: "gwcc-cc-0123456789ab", Env: map[string]string{"TZ": "UTC"},
		Mounts: []runtime.Mount{{Source: "/data", Target: "/data"}}}
	if err := e.GrantDevices(&cc, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(cc.GPUIndexes, []int{1, 3}) || cc.Env["ASCEND_VISIBLE_DEVICES"] != "1,3" || cc.Env["TZ"] != "UTC" ||
		!reflect.DeepEqual(cc.Grant, grant) || len(cc.Mounts) != 1 {
		t.Fatalf("granted workload = %+v", cc)
	}

	refusing := NewWithProber(&headlessTestDriver{name: "docker"}, nil, slog.Default(), t.TempDir(), injectionProber{inj: gpu.RuntimeInjection{
		UnsupportedReason: "the card's device node is gone",
	}})
	plain := runtime.WorkloadSpec{Name: "gwcc-x", Env: map[string]string{"A": "1"}}
	before := cloneWorkloadSpec(plain)
	if err := refusing.GrantDevices(&plain, []int{0}); err == nil || !strings.Contains(err.Error(), "device node is gone") {
		t.Fatalf("err = %v", err)
	}
	if !reflect.DeepEqual(plain, before) {
		t.Fatalf("a refused grant changed the workload: %+v", plain)
	}
}

// Without cards a vendor's runtime, were it the node's default, would hand out
// what the image's own environment names; the plain one hands out nothing.
func TestAComputeContainerWithoutCardsRunsOnThePlainRuntime(t *testing.T) {
	e := NewWithProber(&headlessTestDriver{name: "docker"}, nil, slog.Default(), t.TempDir(), injectionProber{})
	cc := runtime.WorkloadSpec{Name: "gwcc-x"}
	if err := e.GrantDevices(&cc, nil); err != nil || cc.Grant.RuntimeClass != runtime.PlainRuntimeClass {
		t.Fatalf("grant = %+v, %v", cc.Grant, err)
	}
}
