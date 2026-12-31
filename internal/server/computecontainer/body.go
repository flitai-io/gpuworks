package computecontainer

import (
	"maps"
	"path"
	"slices"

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
// told, read when the body is made, so that a changed model path or pull rule
// reaches the node with the next body.
type surroundings struct {
	Volume *ccrow.Volume
	Shared map[uint]ccrow.SharedDir // by ID
	// ModelPaths is where the node has the models, by ID.
	ModelPaths map[uint]string
	HostKey    string
	Pull       []proto.ImagePullCandidate
	Policy     ccrow.Policy
	// Set is what the members of its set have in common, nil without one.
	Set *peers
}

// placed reports whether a node holds cc, or is to create it.
func placed(cc ccrow.ComputeContainer) bool {
	return cc.NodeID != 0 && cc.MovesFrom == "" && (cc.Created || cc.State != proto.ComputeContainerWaiting)
}

// nodeBody is cc as its node is told to run it; cc must be placed.
func nodeBody(cc ccrow.ComputeContainer, in surroundings) proto.ComputeContainer {
	out := proto.ComputeContainer{
		ID: cc.ID, Name: cc.Name, Desired: cc.Desired,
		Generation: cc.Generation, Binding: cc.Binding, Created: cc.Created, Start: cc.Start,
		Image: cc.Image, ImagePullCandidates: in.Pull,
		RunProgram: cc.RunProgram, Privileged: cc.Privileged, Entrypoint: cc.Entrypoint, Command: cc.Command, Env: containerEnv(in.Policy, cc),
		CPUMillis: cc.CPUMillis, MemoryBytes: cc.MemoryBytes, ShmBytes: cc.ShmBytes, PidsLimit: pidsLimit,
		Access: proto.ComputeContainerAccess{AuthorizedKeys: authorizedKeys(cc), SSHHostKey: in.HostKey, WebPasswordHash: cc.WebPasswordHash},
	}
	if in.Set != nil {
		in.Set.addTo(&out, cc)
	}
	if cc.Reach.Mode != ccrow.NetworkSite {
		own := nodeReach(cc.Reach)
		out.Reach = &own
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

// authorizedKeys are the lines of the keys that log in to cc, each once: two
// accounts may have registered the same. The gateway, the only way to the
// container's SSH server, decides at each login whether their accounts still may.
func authorizedKeys(cc ccrow.ComputeContainer) []string {
	out := []string{}
	for _, k := range cc.Keys {
		if !slices.Contains(out, k.PublicKey) {
			out = append(out, k.PublicKey)
		}
	}
	return out
}

// mounted are the directories and models of cc as its node binds them. One
// that is gone from the site is left out: the container still starts.
func mounted(cc ccrow.ComputeContainer, in surroundings) (dirs []proto.ComputeContainerMount, models []proto.ComputeContainerModelMount) {
	if v := in.Volume; v != nil {
		dirs = append(dirs, volumeMount(*v))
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

func volumeMount(v ccrow.Volume) proto.ComputeContainerMount {
	return proto.ComputeContainerMount{StorageID: v.StorageID, Rel: proto.ComputeContainerVolumeRel(v.ID), Target: VolumeTarget,
		Volume: true, Format: v.Format, LimitBytes: v.LimitBytes}
}

// containerEnv is the site's environment, over it what the module of its set gives
// it, and over that the user's own; the agent adds the platform's own
// variables. Nothing secret belongs here: a saved image contains it.
func containerEnv(p ccrow.Policy, cc ccrow.ComputeContainer) map[string]string {
	env := make(map[string]string, len(p.Env)+len(cc.Env))
	maps.Copy(env, p.Env)
	if cc.Set != nil {
		for _, e := range cc.Set.Env {
			env[e.Name] = e.Value
		}
	}
	for _, e := range cc.Env {
		env[e.Name] = e.Value
	}
	return env
}

// setEnv are the variables the module of cc's set gives it, as its programs find
// them: the user's own value of the same name comes first.
func setEnv(cc ccrow.ComputeContainer) []ccrow.Env {
	env := containerEnv(ccrow.Policy{}, cc)
	out := make([]ccrow.Env, len(cc.Set.Env))
	for i, e := range cc.Set.Env {
		out[i] = ccrow.Env{Name: e.Name, Value: env[e.Name]}
	}
	return out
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
// server's own TCP ports when it runs on that node, machines the addresses of the
// nodes that have a container on their own network.
func network(p ccrow.Policy, serverPorts []int, machines []string) *proto.ComputeContainerNetwork {
	return &proto.ComputeContainerNetwork{Pool: p.ContainerNetwork, ComputeContainerReach: nodeReach(p.Reach()), NodePorts: serverPorts, Machines: machines}
}

func nodeReach(r ccrow.Reach) proto.ComputeContainerReach {
	return proto.ComputeContainerReach{Allow: r.Allow, Deny: r.Denied()}
}
