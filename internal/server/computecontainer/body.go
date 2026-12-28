package computecontainer

import (
	"path"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// What a container finds inside: the data volume, the models and the shared
// directories, each at one fixed place whatever the image.
const (
	VolumeTarget = "/workspace"
	modelsTarget = "/models"
	sharedTarget = "/shared"
)

// pidsLimit is plenty for data loaders and compilers and stops a fork bomb.
const pidsLimit = 32768

// surroundings is what a compute container's row does not hold but its node must be
// told, read when the body is made, so that a changed key or pull rule
// reaches the node with the next body.
type surroundings struct {
	Volume *ccrow.Volume
	Shared map[uint]ccrow.SharedDir // by ID
	// ModelPaths is where the node has the models, by ID.
	ModelPaths     map[uint]string
	AuthorizedKeys []string
	Pull           []proto.ImagePullCandidate
	Policy         ccrow.Policy
}

// placed reports whether a node holds cc, or is to create it.
func placed(cc ccrow.ComputeContainer) bool {
	return cc.NodeID != 0 && (cc.Created || cc.State != proto.ComputeContainerWaiting)
}

// nodeBody is cc as its node is told to run it; cc must be placed.
func nodeBody(cc ccrow.ComputeContainer, in surroundings) proto.ComputeContainer {
	out := proto.ComputeContainer{
		ID: cc.ID, Name: cc.Name, Desired: cc.Desired,
		Generation: cc.Generation, Binding: cc.Binding, Created: cc.Created, Start: cc.Start,
		Image: cc.Image, ImagePullCandidates: in.Pull,
		Entrypoint: cc.Entrypoint, Command: cc.Command, Env: containerEnv(cc),
		CPUMillis: cc.CPUMillis, MemoryBytes: cc.MemoryBytes, ShmBytes: cc.ShmBytes, PidsLimit: pidsLimit,
		Access: proto.ComputeContainerAccess{AuthorizedKeys: in.AuthorizedKeys, WebPasswordHash: cc.WebPasswordHash},
	}
	if cc.State == proto.ComputeContainerWaiting {
		// A created container waits stopped: it has no cards until the claim.
		out.Desired = proto.ComputeContainerDesiredStopped
	}
	out.GPUIndexes, out.GPUIdents = cards(cc.Held)
	out.Mounts, out.Models = mounted(cc, in)
	if cc.Snapshot.State == proto.ComputeContainerSnapshotRunning {
		out.Snapshot = &proto.ComputeContainerSnapshot{
			Seq: cc.Snapshot.Seq, Ref: proto.ComputeContainerSnapshotRef(cc.ID, cc.Snapshot.Seq), MaxBytes: in.Policy.ImageLimitBytes,
		}
	}
	return out
}

// mounted are the directories and models of cc as its node binds them. One
// that is gone from the site is left out: the container still starts.
func mounted(cc ccrow.ComputeContainer, in surroundings) (dirs []proto.ComputeContainerMount, models []proto.ComputeContainerModelMount) {
	if v := in.Volume; v != nil {
		dirs = append(dirs, proto.ComputeContainerMount{
			StorageID: v.StorageID, Rel: proto.ComputeContainerVolumeRel(v.ID), Target: VolumeTarget, Volume: true, LimitBytes: v.LimitBytes,
		})
	}
	for _, m := range cc.Mounts {
		if m.Kind == ccrow.MountModel {
			if host := in.ModelPaths[m.RefID]; host != "" {
				models = append(models, proto.ComputeContainerModelMount{Name: path.Base(m.Target), HostPath: host, Target: m.Target})
			}
		} else if d, ok := in.Shared[m.RefID]; ok {
			dirs = append(dirs, proto.ComputeContainerMount{StorageID: d.StorageID, Rel: d.Rel, Target: m.Target, ReadOnly: d.ReadOnly})
		}
	}
	return dirs, models
}

// containerEnv is the user's environment; the agent adds the platform's own
// variables. Nothing secret belongs here: a saved image contains it.
func containerEnv(cc ccrow.ComputeContainer) map[string]string {
	env := make(map[string]string, len(cc.Env))
	for _, e := range cc.Env {
		env[e.Name] = e.Value
	}
	return env
}

// cards are the held cards' numbers and, when every one is known, their
// hardware identities: a partial list would shift against the numbers.
func cards(held []ccrow.Card) (indexes []int, idents []string) {
	known := true
	for _, c := range held {
		indexes = append(indexes, c.Index)
		idents = append(idents, c.Ident)
		known = known && c.Ident != ""
	}
	if !known {
		idents = nil
	}
	return indexes, idents
}

// network is the network of a node's compute containers; serverPorts are the
// server's own TCP ports when it runs on that node.
func network(p ccrow.Policy, serverPorts []int) *proto.ComputeContainerNetwork {
	return &proto.ComputeContainerNetwork{Pool: p.ContainerNetwork, Deny: p.DenyNetworks, NodePorts: serverPorts}
}
