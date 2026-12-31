package computecontainer

import (
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

func TestNodeBody(t *testing.T) {
	cc := ccrow.ComputeContainer{
		ID: "cc-3f2a9c0d1e4b", Name: "train", NodeID: 7, Desired: proto.ComputeContainerDesiredRunning, State: proto.ComputeContainerPending,
		Generation: 1, Binding: 2, Start: 3, Image: "a/b:1", Env: []ccrow.Env{{Name: "A", Value: "1"}}, VolumeID: "vol-1", Keys: []sshkeys.Key{{PublicKey: "ssh-ed25519 AAAA"}},
		Mounts: []ccrow.Mount{{Kind: "model", RefID: 1, Target: "/models/qwen"}, {Kind: "shared", RefID: 2, Target: "/shared/data"},
			{Kind: "model", RefID: 9, Target: "/models/gone"}, {Kind: "shared", RefID: 9, Target: "/shared/gone"}},
		RunProgram: true, Entrypoint: []string{"/bin/sh"}, Command: []string{"-c", "x"}, WebPasswordHash: "sha256:x:y", CPUMillis: 1000, MemoryBytes: 2048, ShmBytes: 1024,
		Held:     []ccrow.Card{{Index: 3, Ident: "GPU-3"}, {Index: 5, Ident: "GPU-5"}},
		Snapshot: ccrow.Snapshot{Seq: 4, State: proto.ComputeContainerSnapshotRunning},
	}
	in := surroundings{
		Volume:     &ccrow.Volume{ID: "vol-1", StorageID: 9, Format: proto.ComputeContainerVolumeDisk, LimitBytes: 100},
		Shared:     map[uint]ccrow.SharedDir{2: {Name: "data", StorageID: 8, Rel: "sets/x", ReadOnly: true}},
		ModelPaths: map[uint]string{1: "/data/qwen"}, HostKey: "host key",
		Policy: ccrow.Policy{ImageLimitBytes: 50},
	}
	got := nodeBody(cc, in)
	want := proto.ComputeContainer{
		ID: cc.ID, Name: "train", Desired: "running", Generation: 1, Binding: 2, Start: 3, Image: "a/b:1",
		RunProgram: true, Entrypoint: []string{"/bin/sh"}, Command: []string{"-c", "x"}, Env: map[string]string{"A": "1"},
		Mounts: []proto.ComputeContainerMount{
			{StorageID: 9, Rel: ".gpuworks/volumes/vol-1", Target: "/workspace", Volume: true, Format: proto.ComputeContainerVolumeDisk, LimitBytes: 100},
			{StorageID: 8, Rel: "sets/x", Target: "/shared/data", ReadOnly: true},
		},
		Models:     []proto.ComputeContainerModelMount{{Name: "qwen", HostPath: "/data/qwen", Target: "/models/qwen"}},
		GPUIndexes: []int{3, 5}, GPUIdents: []string{"GPU-3", "GPU-5"},
		CPUMillis: 1000, MemoryBytes: 2048, ShmBytes: 1024, PidsLimit: pidsLimit,
		Access:   proto.ComputeContainerAccess{AuthorizedKeys: []string{"ssh-ed25519 AAAA"}, SSHHostKey: "host key", WebPasswordHash: "sha256:x:y"},
		Snapshot: &proto.ComputeContainerSnapshot{Seq: 4, Ref: proto.ComputeContainerSnapshotRef(cc.ID, 4), MaxBytes: 50},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	cc.Held[1].Ident = ""
	if got := nodeBody(cc, in); got.GPUIdents != nil || len(got.GPUIndexes) != 2 {
		t.Errorf("a partly known identity list: %v %v", got.GPUIndexes, got.GPUIdents)
	}
}

func TestAWaitingComputeContainerDoesNotRun(t *testing.T) {
	cc := ccrow.ComputeContainer{NodeID: 7, State: proto.ComputeContainerWaiting, Desired: proto.ComputeContainerDesiredRunning}
	if placed(cc) {
		t.Error("a node is told of a compute container that never had cards")
	}
	cc.Created = true
	if !placed(cc) || nodeBody(cc, surroundings{}).Desired != proto.ComputeContainerDesiredStopped {
		t.Error("a created compute container that waits must stay stopped")
	}
}
