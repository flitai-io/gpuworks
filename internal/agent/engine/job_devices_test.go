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

// viewProber answers the host's identities for a container that sees the
// host's devices and indexes from zero for one that sees its grant only, as
// a vendor's injection does.
type viewProber struct{ injectionProber }

func (p viewProber) RuntimeInjectionForDriver(indexes []int, target runtime.Target) gpu.RuntimeInjection {
	inj := gpu.RuntimeInjection{Env: map[string]string{"TEST_VISIBLE_DEVICES": "0,1"}, Grant: p.inj.Grant}
	if target.View == runtime.ViewHost {
		inj.Env["TEST_VISIBLE_DEVICES"] = "GPU-host-1,GPU-host-3"
	}
	return inj
}

// A privileged job sees every card of the host: its visibility variables
// name its cards as the host does, through the same vendor-neutral
// injection; the grant itself is the one an unprivileged job gets.
func TestPrivilegedJobSeesItsCardsByHostIdentity(t *testing.T) {
	grant := runtime.DeviceGrant{ToolkitDevices: []int{1, 3}}
	e := NewWithProber(&headlessTestDriver{name: "docker"}, nil, slog.Default(), t.TempDir(), viewProber{injectionProber{inj: gpu.RuntimeInjection{Grant: grant}}})
	plain := runtime.WorkloadSpec{Name: "gwjob-a", Env: map[string]string{}}
	if err := e.GrantDevices(&plain, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	privileged := runtime.WorkloadSpec{Name: "gwjob-b", Env: map[string]string{}, Privileged: true}
	if err := e.GrantDevices(&privileged, []int{1, 3}); err != nil {
		t.Fatal(err)
	}
	if plain.Env["TEST_VISIBLE_DEVICES"] != "0,1" || privileged.Env["TEST_VISIBLE_DEVICES"] != "GPU-host-1,GPU-host-3" {
		t.Fatalf("visibility: plain %q, privileged %q", plain.Env["TEST_VISIBLE_DEVICES"], privileged.Env["TEST_VISIBLE_DEVICES"])
	}
	if !reflect.DeepEqual(plain.Grant, privileged.Grant) {
		t.Fatalf("grants differ: %+v %+v", plain.Grant, privileged.Grant)
	}
}
