package store

import (
	"cmp"
	"slices"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func oneComputeContainer(db *gorm.DB, row ComputeContainer) (ccrow.ComputeContainer, error) {
	out, err := loadComputeContainers(db, []ComputeContainer{row})
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return out[0], nil
}

// computeContainerRows are the child rows of a set of compute containers.
type computeContainerRows struct {
	args   []ComputeContainerArg
	nets   []ComputeContainerNetwork
	envs   []ComputeContainerEnv
	sets   []ComputeContainerSetEnv
	mounts []ComputeContainerMount
	ports  []ComputeContainerPort
	keys   []ComputeContainerSSHKey
	bound  []ComputeContainerBoundCard
	claims []CardClaim
}

// loadComputeContainers joins rows, which db's handle read, with their child rows:
// one read per child table per chunk, however many compute containers.
func loadComputeContainers(db *gorm.DB, rows []ComputeContainer) ([]ccrow.ComputeContainer, error) {
	out := make([]ccrow.ComputeContainer, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	ids := make([]string, len(rows))
	at := make(map[string]int, len(rows))
	for i, r := range rows {
		ids[i], at[r.ID] = r.ID, i
		out[i] = r.ccrow()
	}
	var attached []ComputeContainerSSHKey
	err := inChunks(ids, func(chunk []string) error {
		var c computeContainerRows
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, list, pos").Find(&c.args).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, list, pos").Find(&c.nets).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, pos").Find(&c.envs).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, pos").Find(&c.sets).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, pos").Find(&c.mounts).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, pos").Find(&c.ports).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, ssh_key_id").Find(&c.keys).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, gpu_index").Find(&c.bound).Error; err != nil {
			return err
		}
		if err := computeContainerChildren(db, chunk).Order("compute_container_id, gpu_index").Find(&c.claims).Error; err != nil {
			return err
		}
		c.addTo(out, at)
		attached = append(attached, c.keys...)
		moves, err := movesFrom(db, chunk)
		for from, to := range moves {
			out[at[from]].MovingTo = to
		}
		return err
	})
	if err != nil {
		return out, err
	}
	return out, addSSHKeysTo(db, out, at, attached)
}

func (c computeContainerRows) addTo(out []ccrow.ComputeContainer, at map[string]int) {
	for _, a := range c.args {
		w := &out[at[a.ComputeContainerID]]
		if a.List == computeContainerEntrypoint {
			w.Entrypoint = append(w.Entrypoint, a.Value)
		} else {
			w.Command = append(w.Command, a.Value)
		}
	}
	for _, n := range c.nets {
		reach := &out[at[n.ComputeContainerID]].Reach
		if n.List == computeContainerAllow {
			reach.Allow = append(reach.Allow, n.Prefix)
		} else {
			reach.Deny = append(reach.Deny, n.Prefix)
		}
	}
	for _, e := range c.envs {
		w := &out[at[e.ComputeContainerID]]
		w.Env = append(w.Env, ccrow.Env{Name: e.Name, Value: e.Value})
	}
	for _, e := range c.sets {
		if set := out[at[e.ComputeContainerID]].Set; set != nil {
			set.Env = append(set.Env, ccrow.Env{Name: e.Name, Value: e.Value})
		}
	}
	for _, m := range c.mounts {
		w := &out[at[m.ComputeContainerID]]
		w.Mounts = append(w.Mounts, ccrow.Mount{Kind: m.Kind, RefID: m.RefID, Target: m.Target})
	}
	for _, p := range c.ports {
		w := &out[at[p.ComputeContainerID]]
		w.Ports = append(w.Ports, ccrow.Port{Port: p.Port, Name: p.Name, Protocol: p.Protocol, Visibility: p.Visibility, PasswordHash: p.PasswordHash, EntryPort: p.EntryPort})
	}
	for _, b := range c.bound {
		w := &out[at[b.ComputeContainerID]]
		w.Bound = append(w.Bound, ccrow.Card{Index: b.GPUIndex, Ident: b.Ident})
	}
	for _, claim := range c.claims {
		w := &out[at[claim.ComputeContainerID]]
		if claim.Held {
			w.Held = append(w.Held, ccrow.Card{Index: claim.GPUIndex, Ident: claim.Ident})
		} else {
			w.Want.Indexes = append(w.Want.Indexes, claim.GPUIndex)
		}
	}
	for i := range out {
		slices.SortFunc(out[i].Held, func(a, b ccrow.Card) int { return cmp.Compare(a.Index, b.Index) })
	}
}

func (r ComputeContainer) ccrow() ccrow.ComputeContainer {
	out := ccrow.ComputeContainer{
		ID: r.ID, TenantID: uint(r.TenantID), UserID: r.UserID, Name: r.Name, NodeID: r.NodeID, Template: r.Template,
		Desired: r.Desired, State: r.State, Code: r.Code, Message: r.Message,
		Generation: r.Generation, Binding: r.Binding, Start: r.StartSeq, Created: r.Created,
		Image: r.Image, RunProgram: r.RunProgram, Privileged: r.Privileged, VolumeID: r.VolumeID, SSHUser: r.SSHUser, WebPasswordHash: r.WebPasswordHash,
		CPUMillis: r.CPUMillis, MemoryBytes: r.MemoryBytes, ShmBytes: r.ShmBytes,
		Want: ccrow.Want{Vendor: r.WantVendor, Model: r.WantModel, Count: r.WantCount, NodeID: r.WantNodeID,
			Size: ccrow.Size{CPUMillis: r.WantCPUMillis, MemoryBytes: r.WantMemoryBytes}},
		WaitSince: r.WaitSince, WaitDeadline: r.WaitDeadline, WaitNodeID: r.WaitNodeID, IdleSince: r.IdleSince, KeepUntil: r.KeepUntil,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, StartedAt: r.StartedAt, StoppedAt: r.StoppedAt,
		Snapshot: ccrow.Snapshot{Seq: r.SnapshotSeq, Name: r.SnapshotName, State: r.SnapshotState,
			Code: r.SnapshotCode, Message: r.SnapshotMessage, SizeBytes: r.SnapshotSizeBytes},
		MovesFrom: r.MovesFrom, Reach: ccrow.Reach{Mode: r.NetworkMode},
	}
	if r.SetID != "" {
		out.Set = &ccrow.Member{ID: r.SetID, Module: r.SetModule, Pos: r.SetPos, Address: r.SetAddress, RDMA: r.SetRDMA}
	}
	return out
}

// computeContainerChanged announces a committed change of compute container id
// with its tenant; toNode says what its node is told changed too.
func (s *Store) computeContainerChanged(tenant TenantID, id string, toNode bool) {
	s.publishOwned(tenant, ccrow.Topic, id, ccrow.ChangeUpdated)
	if toNode {
		s.publishOwned(tenant, ccrow.TopicDesired, id, ccrow.ChangeUpdated)
	}
}

// computeContainerDeleted announces that the rows of compute container id are gone.
func (s *Store) computeContainerDeleted(tenant TenantID, id string) {
	s.publishOwned(tenant, ccrow.Topic, id, ccrow.ChangeDeleted)
}
