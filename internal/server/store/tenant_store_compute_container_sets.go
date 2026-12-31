package store

import (
	"errors"
	"slices"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// Sets of compute containers (ADR 0174). A member is a row like any other; what a
// set adds is that its rows change together, in one transaction, and get their
// nodes together.

// setRows are the rows of the members of set, those being deleted included.
func (t *TenantStore) setRows(db *gorm.DB, set string) ([]ComputeContainer, error) {
	var rows []ComputeContainer
	if set == "" {
		return nil, ccrow.ErrNotFound
	}
	if err := t.computeContainers(db).Where("set_id = ?", set).Order("set_pos").Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, ccrow.ErrNotFound
	}
	return rows, nil
}

// createComputeContainerSet is the write of the method of that name.
func (t *TenantStore) createComputeContainerSet(by *Audit, members []ccrow.ComputeContainer, volumes []*ccrow.Volume, maxVolumes int, claim ccrow.SetClaim) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, done *written) error {
		rows := make([]*ComputeContainer, len(members))
		if err := newSetID(tx, members); err != nil {
			return err
		}
		for i, w := range members {
			row, err := t.insertMember(tx, w, volumes[i], maxVolumes)
			if err != nil {
				return err
			}
			rows[i] = &row
			t.memberChanged(done, rows[i], bodyChanged)
		}
		return t.claimSet(tx, rows, claim, false)
	})
}

// newSetID refuses the ID of a set that exists, in whichever tenant.
func newSetID(tx *gorm.DB, members []ccrow.ComputeContainer) error {
	var taken int64
	if len(members) > 0 && members[0].Set != nil {
		if err := acrossTenants(tx).db.Model(&ComputeContainer{}).Where("set_id = ? AND set_id <> ''", members[0].Set.ID).Count(&taken).Error; err != nil {
			return err
		}
	}
	if taken > 0 {
		return ccrow.ErrState
	}
	return nil
}

func (t *TenantStore) insertMember(tx *gorm.DB, w ccrow.ComputeContainer, newVolume *ccrow.Volume, maxVolumes int) (ComputeContainer, error) {
	if w.Set == nil || w.Set.ID == "" || w.Set.Module == "" {
		return ComputeContainer{}, ccrow.ErrState
	}
	id, err := newRandomID("cc-")
	if err != nil {
		return ComputeContainer{}, err
	}
	w.ID = id
	return t.insertComputeContainer(tx, w, newVolume, ccrow.Quota{MaxVolumes: maxVolumes})
}

// memberChanged names row in the audit of w and announces it.
func (t *TenantStore) memberChanged(w *written, row *ComputeContainer, change computeContainerChange) {
	w.changed(t.computeContainerObject(row))
	id := row.ID
	w.then(func() { t.s.computeContainerChanged(t.id, id, change == bodyChanged) })
}

// claimSet takes the nodes of claim for rows, one place each, or queues them all
// when claim.Wait is set or they wait already (queued).
func (t *TenantStore) claimSet(tx *gorm.DB, rows []*ComputeContainer, claim ccrow.SetClaim, queued bool) error {
	plans, err := t.planSet(tx, rows, claim, queued)
	if err != nil {
		return err
	}
	busy := busyPlans(plans)
	if busy != nil && !queued && claim.Wait == nil {
		return busy
	}
	for i, row := range rows {
		place, plan := placeOf(claim, row.SetPos), plans[i]
		if busy != nil {
			plan.on = nil // none has its node before all have
		} else {
			row.SetAddress, row.SetRDMA = place.Address, place.RDMA
			if err := t.writeSetEnv(tx, row, place.Env); err != nil {
				return err
			}
		}
		if err := t.settleClaim(tx, row, ccrow.Claim{Want: place.Want, Wait: claim.Wait}, plan, queued); err != nil {
			return err
		}
	}
	return nil
}

// planSet plans the claim of every row, by reads alone.
func (t *TenantStore) planSet(db *gorm.DB, rows []*ComputeContainer, claim ccrow.SetClaim, queued bool) ([]claimPlan, error) {
	if len(rows) == 0 || len(claim.Places) != len(rows) {
		return nil, ccrow.ErrState
	}
	if err := t.admitMachines(db, rows, claim.MaxMachines); err != nil {
		return nil, err
	}
	facts := txClaimFacts{t, db}
	out := make([]claimPlan, len(rows))
	for i, row := range rows {
		place := placeOf(claim, row.SetPos)
		if place == nil || place.Want.Count == 0 {
			return nil, ccrow.ErrState
		}
		var err error
		if out[i], err = planClaim(facts, row, ccrow.Claim{Want: place.Want, Candidates: []ccrow.Candidate{place.Candidate}}, queued); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// busyPlans is why not every one of plans has its node, nil when each has.
func busyPlans(plans []claimPlan) *ccrow.BusyError {
	var out *ccrow.BusyError
	for _, p := range plans {
		if p.on != nil {
			continue
		}
		if out == nil {
			out = &ccrow.BusyError{}
		}
		out.Ahead, out.Memory = max(out.Ahead, p.ahead), out.Memory || p.noMemory
	}
	return out
}

func placeOf(claim ccrow.SetClaim, pos int) *ccrow.Place {
	i := slices.IndexFunc(claim.Places, func(p ccrow.Place) bool { return p.Pos == pos })
	if i < 0 {
		return nil
	}
	return &claim.Places[i]
}

// admitMachines refuses rows when their owner's sets would have more than most
// nodes together with them.
func (t *TenantStore) admitMachines(db *gorm.DB, rows []*ComputeContainer, most int) error {
	if most <= 0 {
		return nil
	}
	ids := make([]string, len(rows))
	for i, r := range rows {
		ids[i] = r.ID
	}
	var used int64
	if err := t.computeContainers(t.mark(db)).Where("user_id = ? AND set_id <> '' AND id NOT IN ? AND state NOT IN ?", rows[0].UserID, ids,
		withoutNode).Count(&used).Error; err != nil {
		return err
	}
	if int(used)+len(rows) > most {
		return &ccrow.QuotaError{Kind: ccrow.QuotaMachines, Used: int(used), Want: len(rows), Limit: most}
	}
	return nil
}

// writeSetEnv makes env what row's module gives it. A container that was made with
// another environment is made anew, with its files.
func (t *TenantStore) writeSetEnv(tx *gorm.DB, row *ComputeContainer, env []ccrow.Env) error {
	var old []ComputeContainerSetEnv
	if err := computeContainerChildren(t.mark(tx), []string{row.ID}).Order("pos").Find(&old).Error; err != nil {
		return err
	}
	if slices.EqualFunc(old, env, func(o ComputeContainerSetEnv, e ccrow.Env) bool { return o.Name == e.Name && o.Value == e.Value }) {
		return nil
	}
	if row.Created {
		row.Binding++
	}
	if err := computeContainerChildren(t.mark(tx), []string{row.ID}).Delete(&ComputeContainerSetEnv{}).Error; err != nil {
		return err
	}
	for pos, e := range env {
		if err := t.mark(tx).Create(&ComputeContainerSetEnv{ComputeContainerID: row.ID, Pos: pos, Name: e.Name, Value: e.Value}).Error; err != nil {
			return err
		}
	}
	return nil
}

// startComputeContainerSet is the write of the method of that name.
func (t *TenantStore) startComputeContainerSet(by *Audit, set string, claim ccrow.SetClaim) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, done *written) error {
		all, err := t.setRows(t.mark(tx), set)
		if err != nil {
			return err
		}
		if err := tenantRefusalTx(tx, t.id); err != nil {
			return err
		}
		var rows []*ComputeContainer
		for i := range all {
			row := &all[i]
			if placeOf(claim, row.SetPos) == nil {
				continue
			}
			if !startable(row) {
				return ccrow.ErrState
			}
			started(row)
			rows = append(rows, row)
		}
		if err := t.claimSet(tx, rows, claim, false); err != nil {
			return err
		}
		t.setChanged(done, all, rows)
		return nil
	})
}

// setChanged names changed in the audit and has the nodes of all members told: each
// knows the addresses of the others.
func (t *TenantStore) setChanged(done *written, all []ComputeContainer, changed []*ComputeContainer) {
	named := map[string]bool{}
	for _, row := range changed {
		named[row.ID] = true
		t.memberChanged(done, row, bodyChanged)
	}
	for _, row := range all {
		if !named[row.ID] {
			id := row.ID
			done.then(func() { t.s.publishOwned(t.id, ccrow.TopicDesired, id, ccrow.ChangeUpdated) })
		}
	}
}

// ClaimWaitingComputeContainerSet claims for the waiting members of a set in their
// place in the queue; claim.Wait is not needed. Errors as
// ClaimWaitingComputeContainer.
func (t *TenantStore) ClaimWaitingComputeContainerSet(set string, claim ccrow.SetClaim) error {
	claim.Wait = nil
	if busy, err := t.setStillBusy(set, claim); err != nil {
		return err
	} else if busy != nil {
		return busy
	}
	var busy *ccrow.BusyError
	err := t.s.computeContainerWrite(nil, t.db(), func(tx *gorm.DB, done *written) error {
		busy = nil
		rows, all, err := t.waitingRows(t.mark(tx), set)
		if err != nil {
			return err
		}
		if err := tenantRefusalTx(tx, t.id); err != nil {
			return err
		}
		if err := t.claimSet(tx, rows, claim, true); err != nil {
			return err
		}
		if rows[0].State == proto.ComputeContainerWaiting {
			busy = &ccrow.BusyError{} // the nodes they wait on may have changed, which commits
			for _, row := range rows {
				t.memberChanged(done, row, rowChanged)
			}
			return nil
		}
		t.setChanged(done, all, rows)
		return nil
	})
	switch {
	case err == nil && busy != nil:
		return busy
	case refusedForOwner(err):
		if stop := t.computeContainers(t.db()).Where("set_id = ? AND state = ?", set, proto.ComputeContainerWaiting).Update("wait_node_id", 0).Error; stop != nil {
			return stop
		}
	}
	return err
}

// waitingRows are the members of set that wait, and all of them.
func (t *TenantStore) waitingRows(db *gorm.DB, set string) (waiting []*ComputeContainer, all []ComputeContainer, err error) {
	if all, err = t.setRows(db, set); err != nil {
		return nil, nil, err
	}
	for i := range all {
		if all[i].State == proto.ComputeContainerWaiting {
			waiting = append(waiting, &all[i])
		}
	}
	if len(waiting) == 0 {
		return nil, all, ccrow.ErrState
	}
	return waiting, all, nil
}

// setStillBusy reports, by reads alone, that a claim for the waiting members of
// set would change nothing, as stillBusy does for one.
func (t *TenantStore) setStillBusy(set string, claim ccrow.SetClaim) (*ccrow.BusyError, error) {
	db := t.reader()
	rows, _, err := t.waitingRows(db, set)
	if err != nil || t.s.TenantRefusal(t.id) != nil {
		return nil, err
	}
	plans, err := t.planSet(db, rows, claim, true)
	if refusedForOwner(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	busy := busyPlans(plans)
	for i, row := range rows {
		if row.WaitNodeID != placeOf(claim, row.SetPos).Candidate.NodeID && len(plans[i].candidates) > 0 {
			return nil, nil
		}
	}
	return busy, nil
}

// StopComputeContainerSet stops the members of a set for the platform.
func (t *TenantStore) StopComputeContainerSet(set, code, message string) error {
	return t.changeComputeContainerSet(nil, set, ccrow.SetOrder{Change: ccrow.SetStop, Code: code, Message: message})
}

// changeComputeContainerSet is the write of the method of that name.
func (t *TenantStore) changeComputeContainerSet(by *Audit, set string, order ccrow.SetOrder) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, done *written) error {
		rows, err := t.setRows(t.mark(tx), set)
		if err != nil {
			return err
		}
		for i := range rows {
			row := &rows[i]
			if row.Desired == proto.ComputeContainerDesiredDeleted {
				continue
			}
			change, gone := unchanged, false
			switch order.Change {
			case ccrow.SetStop:
				change, err = t.stopRow(tx, row, order.Code, order.Message)
			case ccrow.SetRestart:
				change, err = t.restartRow(tx, row)
			case ccrow.SetKeep:
				change, err = t.keepRow(tx, row, order.KeepUntil)
			case ccrow.SetDelete:
				change = bodyChanged
				gone, err = t.markDeleted(tx, row)
			default:
				err = errors.New("no such change of a set: " + string(order.Change))
			}
			switch {
			case err != nil:
				return err
			case gone:
				done.changed(t.computeContainerObject(row))
				id := row.ID
				done.then(func() { t.s.computeContainerDeleted(t.id, id) })
			case change != unchanged:
				t.memberChanged(done, row, change)
			}
		}
		return nil
	})
}

// replaceComputeContainerSetMember is the write of the method of that name.
func (t *TenantStore) replaceComputeContainerSetMember(by *Audit, set string, r ccrow.Replacement) error {
	return t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, done *written) error {
		all, err := t.setRows(t.mark(tx), set)
		if err != nil {
			return err
		}
		if err := tenantRefusalTx(tx, t.id); err != nil {
			return err
		}
		at := slices.IndexFunc(all, func(row ComputeContainer) bool { return row.SetPos == r.Place.Pos })
		if at < 0 {
			return ccrow.ErrNotFound
		}
		old := &all[at]
		lost := old.Code == proto.ErrorComputeContainerNodeLost
		if (old.Desired != proto.ComputeContainerDesiredRunning && !lost) || old.State == proto.ComputeContainerWaiting ||
			old.SnapshotState == proto.ComputeContainerSnapshotRunning || r.Place.Candidate.NodeID == old.NodeID {
			return ccrow.ErrState
		}
		w, err := oneComputeContainer(tx, *old)
		if err != nil {
			return err
		}
		if err := t.retire(tx, done, old, r.Volume == nil); err != nil {
			return err
		}
		for i := range w.Ports {
			w.Ports[i].EntryPort = 0
		}
		if r.Volume != nil {
			w.VolumeID = ""
		}
		row, err := t.insertMember(tx, w, r.Volume, r.MaxVolumes)
		if err != nil {
			return err
		}
		if err := t.claimSet(tx, []*ComputeContainer{&row}, ccrow.SetClaim{Places: []ccrow.Place{r.Place}, MaxMachines: r.MaxMachines}, false); err != nil {
			return err
		}
		t.memberChanged(done, &row, bodyChanged)
		return t.tellOthers(tx, done, all, at, r.Env)
	})
}

// retire takes old out of its set and has it deleted, under another name since
// the one that comes has its own. The volume goes over to that one if volume. It
// keeps its module: until its node says that it is gone it is listed by itself,
// and its cards are still not among those its owner has alone.
func (t *TenantStore) retire(tx *gorm.DB, done *written, old *ComputeContainer, volume bool) error {
	var err error
	if old.Name, err = nextName(t.computeContainers(t.mark(tx)), old.UserID, old.Name); err != nil {
		return err
	}
	old.SetID, old.SetPos = "", 0
	if volume {
		old.VolumeID = ""
	}
	if err := t.saveComputeContainer(tx, old); err != nil {
		return err
	}
	gone, err := t.markDeleted(tx, old)
	if err != nil {
		return err
	}
	if !gone {
		t.memberChanged(done, old, bodyChanged)
		return nil
	}
	done.changed(t.computeContainerObject(old))
	id := old.ID
	done.then(func() { t.s.computeContainerDeleted(t.id, id) })
	return nil
}

// tellOthers gives the members of all but the one at the environment they have
// from now on, and has their nodes told who their peers are.
func (t *TenantStore) tellOthers(tx *gorm.DB, done *written, all []ComputeContainer, at int, env map[int][]ccrow.Env) error {
	for i := range all {
		row := &all[i]
		if i == at || row.Desired == proto.ComputeContainerDesiredDeleted {
			continue
		}
		if to, ok := env[row.SetPos]; ok {
			binding := row.Binding
			if err := t.writeSetEnv(tx, row, to); err != nil {
				return err
			}
			if row.Binding != binding {
				if err := t.saveComputeContainer(tx, row); err != nil {
					return err
				}
			}
		}
		id := row.ID
		done.then(func() { t.s.computeContainerChanged(t.id, id, true) })
	}
	return nil
}

// preparedSet are the members of set when every one may start: none is left whose
// container is still to be made and that is not ready for it.
func (t *TenantStore) preparedSet(tx *gorm.DB, set string) ([]string, error) {
	rows, err := t.setRows(t.mark(tx), set)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, r := range rows {
		if !ccrow.Ready(r.Created, r.State) {
			return nil, nil
		}
		ids = append(ids, r.ID)
	}
	return ids, nil
}
