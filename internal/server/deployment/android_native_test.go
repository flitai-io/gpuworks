package deployment

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/inferencecatalog"
)

func TestAndroidRegisteredModelDeployment(t *testing.T) {
	s, st, other := createFixture(t)
	node, err := st.RegisterNode("android", "test-hash", "Android")
	if err != nil {
		t.Fatal(err)
	}
	status := proto.NodeStatus{Sys: proto.SysInfo{OS: "android", Arch: "arm64", GPUVendor: "qualcomm", Framework: "hexagon"}, GPUs: []proto.GPUInfo{{UUID: "soc-android", Name: "SM8850", ArchID: "SM8850", Vendor: "qualcomm", Healthy: true, MemoryTotalBytes: 16 << 30}}}
	if err = st.UpdateNodeStatus(node.UUID, status); err != nil {
		t.Fatal(err)
	}
	caps := []string{proto.CapAndroidNative, proto.AndroidBundleCap + proto.AndroidQ2K}
	s.d.NodeCaps = func(string) []string { return caps }
	if err = inferencecatalog.SyncAndroidInventory(st, node.ID, caps); err != nil {
		t.Fatal(err)
	}
	model, err := st.FindModelArtifact("fengerhu1/Qwen4-35B-A3B-gguf-hexagon-q2k", "modelscope", "", "")
	if err != nil {
		t.Fatal(err)
	}
	req := dto.DeployRequest{ModelID: other, Engine: proto.AndroidEngine, NodeUUID: node.UUID, TemplateSpecName: proto.AndroidQ2K, Replicas: 1}
	if _, err = s.Create(t.Context(), testCaller, req); err == nil {
		t.Fatal("unrelated model accepted")
	}
	req.ModelID = model.ID
	req.HealthCheckThresholdSec = 601
	if _, err = s.Create(t.Context(), testCaller, req); err == nil {
		t.Fatal("bad health threshold accepted")
	}
	req.HealthCheckThresholdSec = 25
	created, err := s.Create(t.Context(), testCaller, req)
	if err != nil {
		t.Fatal(err)
	}
	if created.OwnerAccountID != testCaller.Account || created.ModelID != model.ID || !created.HealthCheck || created.HealthCheckThresholdSec != 25 || created.Image != "" {
		t.Fatalf("unexpected launch %+v", created)
	}
}
