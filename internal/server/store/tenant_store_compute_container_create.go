package store

import (
	"crypto/rand"
	"encoding/hex"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// newRandomID is prefix followed by 12 random hex digits.
func newRandomID(prefix string) (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(b[:]), nil
}

// createComputeContainer is the write of
// AuditedTenantComputeContainers.CreateComputeContainer.
func (t *TenantStore) createComputeContainer(by *Audit, w ccrow.ComputeContainer, newVolume *ccrow.Volume, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	if w.ID == "" {
		id, err := newRandomID("cc-")
		if err != nil {
			return ccrow.ComputeContainer{}, err
		}
		w.ID = id
	}
	if !proto.ValidComputeContainerID(w.ID) {
		return ccrow.ComputeContainer{}, ccrow.ErrState
	}
	if claim.Wait == nil {
		if err := t.refusedBeforeCreate(w, newVolume, claim); err != nil {
			return ccrow.ComputeContainer{}, err
		}
	}
	err := t.s.computeContainerWrite(by, t.db(), func(tx *gorm.DB, done *written) error {
		row, err := t.insertComputeContainer(tx, w, newVolume, claim.Quota)
		if err != nil {
			return err
		}
		done.changed(t.computeContainerObject(&row))
		done.then(func() { t.s.computeContainerChanged(t.id, row.ID, true) })
		return t.claimCards(tx, &row, claim, false)
	})
	if err != nil {
		return ccrow.ComputeContainer{}, err
	}
	return t.ComputeContainer(w.ID)
}

// insertComputeContainer checks and writes the rows of w, which is to run and has
// no cards yet.
func (t *TenantStore) insertComputeContainer(tx *gorm.DB, w ccrow.ComputeContainer, newVolume *ccrow.Volume, quota ccrow.Quota) (ComputeContainer, error) {
	if err := t.admitComputeContainer(tx, w, quota); err != nil {
		return ComputeContainer{}, err
	}
	if err := ownSSHKeys(tx, w.UserID, sshKeyIDs(w.Keys)); err != nil {
		return ComputeContainer{}, err
	}
	if err := t.requireSavedImage(tx, w.Image); err != nil {
		return ComputeContainer{}, err
	}
	volumeID, err := t.attachVolume(tx, w, newVolume, quota.MaxVolumes)
	if err != nil {
		return ComputeContainer{}, err
	}
	now := time.Now().UTC()
	row := ComputeContainer{
		ID: w.ID, TenantID: t.id, UserID: w.UserID, Name: w.Name, Template: w.Template,
		Desired: proto.ComputeContainerDesiredRunning, State: proto.ComputeContainerPending,
		Generation: 1, Binding: 1, StartSeq: 1,
		Image: w.Image, RunProgram: w.RunProgram, Privileged: w.Privileged, VolumeID: volumeID, SSHUser: w.SSHUser, WebPasswordHash: w.WebPasswordHash,
		CreatedAt: now, UpdatedAt: now,
	}
	if set := w.Set; set != nil {
		row.SetID, row.SetModule, row.SetPos = set.ID, set.Module, set.Pos
	}
	if err := t.mark(tx).Create(&row).Error; err != nil {
		return row, t.computeContainerCreateError(tx, row, err)
	}
	return row, t.createComputeContainerRows(tx, w)
}

func (t *TenantStore) computeContainerCreateError(tx *gorm.DB, row ComputeContainer, err error) error {
	if !isUniqueConstraint(err) {
		return err
	}
	if row.VolumeID != "" {
		mounts, mErr := volumeMounts(tx, []string{row.VolumeID})
		if mErr != nil {
			return err
		}
		if mounts[row.VolumeID] != "" {
			return ccrow.ErrVolumeInUse
		}
	}
	return ccrow.ErrNameTaken
}

// refusedBeforeCreate turns down, by reads alone, a new compute container that finds
// no cards and would not queue. Whatever else would refuse it is left to the
// transaction, which checks everything again.
func (t *TenantStore) refusedBeforeCreate(w ccrow.ComputeContainer, newVolume *ccrow.Volume, claim ccrow.Claim) error {
	db := t.reader()
	if t.admitComputeContainer(db, w, claim.Quota) != nil {
		return nil //nolint:nilerr // The transaction refuses it, with the reason.
	}
	row := ComputeContainer{ID: w.ID, TenantID: t.id, UserID: w.UserID}
	if newVolume == nil {
		var err error
		if row.VolumeID, err = t.attachVolume(db, w, nil, 0); err != nil {
			return nil //nolint:nilerr // The transaction refuses it, with the reason.
		}
	}
	return t.noCards(db, &row, claim)
}

// admitComputeContainer refuses a new compute container the tenant, the
// account, its names or its quota do not allow.
func (t *TenantStore) admitComputeContainer(tx *gorm.DB, w ccrow.ComputeContainer, quota ccrow.Quota) error {
	if err := tenantRefusalTx(tx, t.id); err != nil {
		return err
	}
	if err := t.requireAccount(tx, w.UserID); err != nil {
		return err
	}
	var names []string
	if err := t.computeContainers(t.mark(tx)).Where("user_id = ?", w.UserID).Pluck("name", &names).Error; err != nil {
		return err
	}
	if slices.Contains(names, w.Name) {
		return ccrow.ErrNameTaken
	}
	if w.Set != nil {
		return nil // its module limits these
	}
	var kept int64
	if err := t.computeContainers(t.mark(tx)).Where("user_id = ? AND set_module = '' AND desired <> ?", w.UserID, proto.ComputeContainerDesiredDeleted).Count(&kept).Error; err != nil {
		return err
	}
	return oneMore(ccrow.QuotaComputeContainers, int(kept), quota.MaxComputeContainers)
}

// oneMore refuses one more of kind to who has used of at most limit; 0 is no
// limit.
func oneMore(kind string, used, limit int) error {
	if limit > 0 && used >= limit {
		return &ccrow.QuotaError{Kind: kind, Used: used, Want: 1, Limit: limit}
	}
	return nil
}

// requireAccount is ccrow.ErrNotFound unless userID is an account of the
// tenant.
func (t *TenantStore) requireAccount(tx *gorm.DB, userID uint) error {
	_, err := t.account(tx, userID)
	return err
}

// account is the account userID of the tenant (ccrow.ErrNotFound).
func (t *TenantStore) account(tx *gorm.DB, userID uint) (User, error) {
	var rows []User
	if err := t.users(t.mark(tx)).Select(slices.Concat(accountStateColumns, []string{"tenant_id", "username"})).Where("id = ?", userID).Find(&rows).Error; err != nil {
		return User{}, err
	}
	if len(rows) == 0 {
		return User{}, ccrow.ErrNotFound
	}
	return rows[0], nil
}

func (t *TenantStore) createComputeContainerRows(tx *gorm.DB, w ccrow.ComputeContainer) error {
	var rows []any
	for list, values := range map[string][]string{computeContainerEntrypoint: w.Entrypoint, computeContainerCommand: w.Command} {
		for pos, v := range values {
			rows = append(rows, &ComputeContainerArg{ComputeContainerID: w.ID, List: list, Pos: pos, Value: v})
		}
	}
	for pos, e := range w.Env {
		rows = append(rows, &ComputeContainerEnv{ComputeContainerID: w.ID, Pos: pos, Name: e.Name, Value: e.Value})
	}
	for pos, m := range w.Mounts {
		if m.Kind == ccrow.MountShared {
			if err := requireSharedDir(tx, m.RefID); err != nil {
				return err
			}
		}
		rows = append(rows, &ComputeContainerMount{ComputeContainerID: w.ID, Pos: pos, Kind: m.Kind, RefID: m.RefID, Target: m.Target})
	}
	for pos, p := range w.Ports {
		rows = append(rows, portRow(w.ID, pos, p))
	}
	if err := t.createNetworks(tx, w.ID, w.Reach); err != nil {
		return err
	}
	if err := t.attachSSHKeys(tx, w.ID, sshKeyIDs(w.Keys)); err != nil {
		return err
	}
	for _, row := range rows {
		if err := t.mark(tx).Create(row).Error; err != nil {
			return err
		}
	}
	return nil
}
