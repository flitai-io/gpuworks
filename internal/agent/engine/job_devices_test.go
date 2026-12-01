package engine

import (
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/gpu"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
)

// A job run's container gets its cards exactly as an instance's does: the
// typed grant and the vendor's environment from the device injection, on the
// indexes asked for; its own environment and mounts stay. A refusal leaves
// the workload as it was; no cards grants nothing.
func TestGrantDevicesGivesAJobItsCards(t *testing.T) {
	grant := runtime.DeviceGrant{Devices: []runtime.Device{{Path: "/dev/davinci1", Access: runtime.DeviceAccessAll}}}
	e := NewWithProber(&headlessTestDriver{name: "docker"}, nil, slog.Default(), t.TempDir(), injectionProber{inj: gpu.RuntimeInjection{
		Env: map[string]string{"ASCEND_VISIBLE_DEVICES": "1,3"}, Grant: grant,
	}})
	ws := runtime.WorkloadSpec{Name: "gwjob-jobrun-0123456789ab", Env: map[string]string{"DURATION": "60"},
		Mounts: []runtime.Mount{{Source: "/data", Target: "/data"}}}
	if err := e.GrantDevices(&ws, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ws.GPUIndexes, []int{1, 3}) || ws.Env["ASCEND_VISIBLE_DEVICES"] != "1,3" || ws.Env["DURATION"] != "60" ||
		!reflect.DeepEqual(ws.Grant, grant) || len(ws.Mounts) != 1 {
		t.Fatalf("granted workload = %+v", ws)
	}

	refusing := NewWithProber(&headlessTestDriver{name: "docker"}, nil, slog.Default(), t.TempDir(), injectionProber{inj: gpu.RuntimeInjection{
		UnsupportedReason: "the card's device node is gone",
	}})
	plain := runtime.WorkloadSpec{Name: "gwjob-x", Env: map[string]string{"A": "1"}}
	before := cloneWorkloadSpec(plain)
	if err := refusing.GrantDevices(&plain, []int{0}); err == nil || !strings.Contains(err.Error(), "device node is gone") {
		t.Fatalf("err = %v", err)
	}
	if !reflect.DeepEqual(plain, before) {
		t.Fatalf("a refused grant changed the workload: %+v", plain)
	}
	if err := refusing.GrantDevices(&plain, nil); err != nil || !reflect.DeepEqual(plain, before) {
		t.Fatalf("no cards = %+v %v", plain, err)
	}
}
