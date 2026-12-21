package inferencecatalog

import (
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/accelerator"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestAndroidInventory(t *testing.T) {
	phone := store.Node{OS: "android", Arch: "arm64", GPUVendor: accelerator.VendorQualcomm, State: store.NodeStateOnline, GPUs: []store.GPU{{ArchID: "SM8850", HealthStatus: "OK"}}}
	caps := []string{proto.AndroidBundleCap + proto.AndroidQ2K, proto.AndroidBundleCap + "qwen4-35b-a3b"}
	if got := AndroidModels(&phone, caps); !slices.Equal(got, []string{proto.AndroidQ2K}) {
		t.Fatal(got)
	}
	if len(AndroidModels(&phone, nil)) > 0 {
		t.Fatal("chip alone should not offer a download")
	}
	phone.GPUs[0].SchedulingStopped = true
	if len(AndroidModels(&phone, caps)) > 0 {
		t.Fatal("stopped card was offered")
	}
	phone.GPUs[0].SchedulingStopped = false
	phone.State = store.NodeStateOffline
	if len(AndroidModels(&phone, caps)) > 0 {
		t.Fatal("offline device was offered")
	}
}
