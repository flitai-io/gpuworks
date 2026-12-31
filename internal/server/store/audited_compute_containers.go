package store

import (
	"context"
	"encoding/json"
	"time"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// AuditedComputeContainers are the compute container writes of one request, each
// recording its audit event in its own transaction (ADR 0104 decision 2).
type AuditedComputeContainers struct {
	s  *Store
	by Audit
}

// AuditedComputeContainers are the writes of the request a.
func (s *Store) AuditedComputeContainers(a Audit) *AuditedComputeContainers {
	return &AuditedComputeContainers{s: s, by: a}
}

// ModuleComputeContainers are the writes a compiled module makes for a request, as
// an action of its own. Error: messages.AuditActionNotOwned.
func (s *Store) ModuleComputeContainers(m ModuleAudit) (*AuditedComputeContainers, error) {
	if err := checkModuleAction(m.module, m.audit.Action); err != nil {
		return nil, err
	}
	return s.AuditedComputeContainers(m.audit), nil
}

// InTenant are the request's writes of the rows of tenant id.
func (a *AuditedComputeContainers) InTenant(id TenantID) *AuditedTenantComputeContainers {
	return &AuditedTenantComputeContainers{t: a.s.InTenant(id), by: a.by}
}

// SetComputeContainerPolicy replaces the site's policy.
func (a *AuditedComputeContainers) SetComputeContainerPolicy(policy ccrow.Policy) error {
	if err := policy.Check(); err != nil {
		return InvalidSettingError(SettingComputeContainers, err)
	}
	b, err := json.Marshal(policy)
	if err != nil {
		return err
	}
	return a.s.SetBusinessSetting(context.Background(), a.by, SettingComputeContainers, string(b))
}

// SaveComputeContainerSharedDir creates dir (ID 0) or replaces it. Errors:
// ccrow.ErrNotFound (no such directory or storage), ErrNameTaken.
func (a *AuditedComputeContainers) SaveComputeContainerSharedDir(dir ccrow.SharedDir) (ccrow.SharedDir, error) {
	return a.s.saveComputeContainerSharedDir(&a.by, dir)
}

// DeleteComputeContainerSharedDir removes a shared directory no compute container mounts
// (ccrow.ErrState). Its files stay.
func (a *AuditedComputeContainers) DeleteComputeContainerSharedDir(id uint) error {
	return a.s.deleteComputeContainerSharedDir(&a.by, id)
}

// AuditedTenantComputeContainers are one request's writes of one tenant's compute
// container rows. The errors are those of the writes they record.
type AuditedTenantComputeContainers struct {
	t  *TenantStore
	by Audit
}

// CreateComputeContainer stores a compute container of account w.UserID with
// its rows and, when newVolume is given, its data volume (else it mounts
// w.VolumeID), and claims its cards, or queues it, in one transaction. It reads
// what the request says from w: name, template, image, privilege, entrypoint, command,
// env, mounts, ports, keys (by their ID), SSH user, web password hash, and the ID when the caller
// chose one.
//
// Errors: ccrow.ErrNotFound (no such account), ErrNameTaken, ErrVolumeMissing,
// ErrVolumeInUse, ErrQueueFull, sshkeys.ErrMissing, *ccrow.QuotaError,
// *ccrow.BusyError, and ErrTenantDisabled.
func (a *AuditedTenantComputeContainers) CreateComputeContainer(w ccrow.ComputeContainer, newVolume *ccrow.Volume, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	return a.t.createComputeContainer(&a.by, w, newVolume, claim)
}

// StartComputeContainer claims cards for a stopped or failed compute container
// and sets it to run, or queues it when claim.Wait is set. Errors:
// ccrow.ErrState, ErrQueueFull, *QuotaError, *BusyError, and ErrTenantDisabled.
func (a *AuditedTenantComputeContainers) StartComputeContainer(id string, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	return a.t.startComputeContainer(&a.by, id, claim)
}

// MoveComputeContainer makes a compute container like id, which is stopped, on
// the node m.Want names and has the files of id copied to it; the platform then
// starts it (ArriveComputeContainer). Errors: ccrow.ErrState, ErrNameTaken,
// *QuotaError, and ErrTenantDisabled.
func (a *AuditedTenantComputeContainers) MoveComputeContainer(id string, m ccrow.Move) (ccrow.ComputeContainer, error) {
	return a.t.moveComputeContainer(&a.by, id, m)
}

// RetryComputeContainerMove has a compute container whose move failed take the
// files again, saving the system disk again when it was not or may have changed
// (most as RequestComputeContainerSnapshot). Errors: ccrow.ErrState, *QuotaError.
func (a *AuditedTenantComputeContainers) RetryComputeContainerMove(id string, most int) (ccrow.ComputeContainer, error) {
	return a.t.retryComputeContainerMove(&a.by, id, most)
}

// RestartComputeContainer starts the container of a compute container that is
// to run again, with the cards it holds.
func (a *AuditedTenantComputeContainers) RestartComputeContainer(id string) (ccrow.ComputeContainer, error) {
	return a.t.restartComputeContainer(&a.by, id)
}

// StopComputeContainer is TenantStore.StopComputeContainer, asked by the request.
func (a *AuditedTenantComputeContainers) StopComputeContainer(id, code, message string) (ccrow.ComputeContainer, error) {
	return a.t.stopComputeContainer(&a.by, id, code, message)
}

// DeleteComputeContainer marks a compute container to be removed by its node,
// which reports when the container is gone; one on no node, or on a node that
// is gone, is removed at once. Its volume and saved images stay. It reports
// whether the rows are gone.
func (a *AuditedTenantComputeContainers) DeleteComputeContainer(id string) (bool, error) {
	return a.t.deleteComputeContainer(&a.by, id)
}

// RequestComputeContainerSnapshot asks for the container of a running or stopped
// compute container to be saved as the image name. ccrow.ErrState when it has none or
// one is being saved, *ccrow.QuotaError when its owner would keep more than
// most saved images (0: no limit).
func (a *AuditedTenantComputeContainers) RequestComputeContainerSnapshot(id, name string, most int) (ccrow.ComputeContainer, error) {
	return a.t.requestComputeContainerSnapshot(&a.by, id, name, most)
}

// DeleteSavedImage marks a saved image as being deleted, which its node then
// carries out; one already marked is left as it is. Errors: ccrow.ErrNotFound,
// *InUseError.
func (a *AuditedTenantComputeContainers) DeleteSavedImage(id uint) error {
	return a.t.deleteSavedImage(&a.by, id)
}

// PushSavedImage asks for a saved image to be pushed to repository. Errors:
// ccrow.ErrNotFound, ccrow.ErrState (ccrow.SavedImage.PushTarget).
func (a *AuditedTenantComputeContainers) PushSavedImage(id uint, repository string) error {
	return a.t.pushSavedImage(&a.by, id, repository)
}

// KeepComputeContainerUntil puts the idle stop of a compute container off until
// then, nil to stop putting it off.
func (a *AuditedTenantComputeContainers) KeepComputeContainerUntil(id string, until *time.Time) (ccrow.ComputeContainer, error) {
	return a.t.keepComputeContainerUntil(&a.by, id, until)
}

// AddComputeContainerPort declares a port; ccrow.ErrNameTaken when the compute
// container has that number or name.
func (a *AuditedTenantComputeContainers) AddComputeContainerPort(id string, p ccrow.Port) (ccrow.ComputeContainer, error) {
	return a.t.addComputeContainerPort(&a.by, id, p)
}

// RemoveComputeContainerPort forgets a declared port.
func (a *AuditedTenantComputeContainers) RemoveComputeContainerPort(id string, port int) (ccrow.ComputeContainer, error) {
	return a.t.removeComputeContainerPort(&a.by, id, port)
}

// SetComputeContainerPortVisibility changes who may open a declared port;
// passwordHash is as ccrow.Port.
func (a *AuditedTenantComputeContainers) SetComputeContainerPortVisibility(id string, port int, visibility, passwordHash string) (ccrow.ComputeContainer, error) {
	return a.t.setComputeContainerPortVisibility(&a.by, id, port, visibility, passwordHash)
}

// SetComputeContainerReach makes r what compute container id reaches.
func (a *AuditedTenantComputeContainers) SetComputeContainerReach(id string, r ccrow.Reach) (ccrow.ComputeContainer, error) {
	return a.t.setComputeContainerReach(&a.by, id, r)
}

// SetComputeContainerSSHKeys makes ids those of account userID's keys that log
// in to the compute container; other accounts' keys stay. One the account has
// not is sshkeys.ErrMissing.
func (a *AuditedTenantComputeContainers) SetComputeContainerSSHKeys(id string, userID uint, ids []uint) (ccrow.ComputeContainer, error) {
	return a.t.setComputeContainerSSHKeys(&a.by, id, userID, ids)
}

// SetComputeContainerQuota overrides the quota of account userID; nil goes back to
// the site's default.
func (a *AuditedTenantComputeContainers) SetComputeContainerQuota(userID uint, quota *ccrow.Quota) error {
	return a.t.setComputeContainerQuota(&a.by, userID, quota)
}

// CreateComputeContainerVolume stores a volume of account v.UserID. Errors:
// ccrow.ErrNotFound (no such account or storage), ErrNameTaken,
// *ccrow.QuotaError when the account would keep more than most volumes (0: no
// limit).
func (a *AuditedTenantComputeContainers) CreateComputeContainerVolume(v ccrow.Volume, most int) (ccrow.Volume, error) {
	return a.t.createComputeContainerVolume(&a.by, v, most)
}

// ResizeComputeContainerVolume sets a volume's size limit (0: none). The
// compute container that mounts it gets a new body. ccrow.ErrVolumeShrinks for
// a disk that would become smaller.
func (a *AuditedTenantComputeContainers) ResizeComputeContainerVolume(id string, limitBytes int64) error {
	return a.t.resizeComputeContainerVolume(&a.by, id, limitBytes)
}

// TrashComputeContainerVolume puts a volume no compute container mounts into
// the trash, where it can be restored until purgeAt. Errors:
// ccrow.ErrVolumeMissing, ErrVolumeInUse, ErrState.
func (a *AuditedTenantComputeContainers) TrashComputeContainerVolume(id string, purgeAt time.Time) error {
	return a.t.trashComputeContainerVolume(&a.by, id, purgeAt)
}

// PurgeComputeContainerVolume deletes a volume no compute container mounts for
// good, in the trash or not; RemoveComputeContainerVolume drops the row once
// its files are gone.
func (a *AuditedTenantComputeContainers) PurgeComputeContainerVolume(id string) error {
	return a.t.purgeComputeContainerVolume(&a.by, id)
}

// RestoreComputeContainerVolume takes a volume out of the trash, under name
// when it is not "". Errors as above, and ErrNameTaken.
func (a *AuditedTenantComputeContainers) RestoreComputeContainerVolume(id, name string) error {
	return a.t.restoreComputeContainerVolume(&a.by, id, name)
}

// AddSSHKey registers k, parsed, for account k.UserID. Errors: ErrNotFound (no
// such account), sshkeys.ErrTaken.
func (a *AuditedTenantComputeContainers) AddSSHKey(k sshkeys.Key) (sshkeys.Key, error) {
	return a.t.addSSHKey(&a.by, k)
}

// RemoveSSHKey removes key id of account userID (sshkeys.ErrMissing).
func (a *AuditedTenantComputeContainers) RemoveSSHKey(userID, id uint) error {
	return a.t.removeSSHKey(&a.by, userID, id)
}

// CreateComputeContainerSet stores the members of a new set, each with the volume
// at its position in volumes unless that is nil, and claims their nodes or
// queues them, in one transaction. Errors as CreateComputeContainer.
func (a *AuditedTenantComputeContainers) CreateComputeContainerSet(members []ccrow.ComputeContainer, volumes []*ccrow.Volume, maxVolumes int, claim ccrow.SetClaim) error {
	return a.t.createComputeContainerSet(&a.by, members, volumes, maxVolumes, claim)
}

// StartComputeContainerSet has the members of claim, which are stopped or failed,
// run again. Errors as StartComputeContainer.
func (a *AuditedTenantComputeContainers) StartComputeContainerSet(set string, claim ccrow.SetClaim) error {
	return a.t.startComputeContainerSet(&a.by, set, claim)
}

// ChangeComputeContainerSet makes one change to every member of a set. Errors:
// ccrow.ErrNotFound when it has none, ccrow.ErrState.
func (a *AuditedTenantComputeContainers) ChangeComputeContainerSet(set string, order ccrow.SetOrder) error {
	return a.t.changeComputeContainerSet(&a.by, set, order)
}

// ReplaceComputeContainerSetMember gives one member of a set another node.
// Errors: ccrow.ErrNotFound, ErrState, *QuotaError, *BusyError.
func (a *AuditedTenantComputeContainers) ReplaceComputeContainerSetMember(set string, r ccrow.Replacement) error {
	return a.t.replaceComputeContainerSetMember(&a.by, set, r)
}
