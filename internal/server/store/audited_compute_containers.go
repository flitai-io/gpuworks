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
// what the request says from w: name, template, image, entrypoint, command,
// env, mounts, ports, SSH user, web password hash, and the ID when the caller
// chose one.
//
// Errors: ccrow.ErrNotFound (no such account), ErrNameTaken, ErrVolumeMissing,
// ErrVolumeInUse, ErrQueueFull, *ccrow.QuotaError, *ccrow.BusyError, and
// ErrTenantDisabled.
func (a *AuditedTenantComputeContainers) CreateComputeContainer(w ccrow.ComputeContainer, newVolume *ccrow.Volume, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	return a.t.createComputeContainer(&a.by, w, newVolume, claim)
}

// StartComputeContainer claims cards for a stopped or failed compute container
// and sets it to run, or queues it when claim.Wait is set. Errors:
// ccrow.ErrState, ErrQueueFull, *QuotaError, *BusyError, and ErrTenantDisabled.
func (a *AuditedTenantComputeContainers) StartComputeContainer(id string, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	return a.t.startComputeContainer(&a.by, id, claim)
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
// one is being saved.
func (a *AuditedTenantComputeContainers) RequestComputeContainerSnapshot(id, name string) (ccrow.ComputeContainer, error) {
	return a.t.requestComputeContainerSnapshot(&a.by, id, name)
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

// SetComputeContainerPortVisibility makes a declared port public or private.
func (a *AuditedTenantComputeContainers) SetComputeContainerPortVisibility(id string, port int, visibility string) (ccrow.ComputeContainer, error) {
	return a.t.setComputeContainerPortVisibility(&a.by, id, port, visibility)
}

// SetComputeContainerQuota overrides the quota of account userID; nil goes back to
// the site's default.
func (a *AuditedTenantComputeContainers) SetComputeContainerQuota(userID uint, quota *ccrow.Quota) error {
	return a.t.setComputeContainerQuota(&a.by, userID, quota)
}

// CreateComputeContainerVolume stores a volume of account v.UserID. Errors:
// ccrow.ErrNotFound (no such account or storage), ErrNameTaken.
func (a *AuditedTenantComputeContainers) CreateComputeContainerVolume(v ccrow.Volume) (ccrow.Volume, error) {
	return a.t.createComputeContainerVolume(&a.by, v)
}

// ResizeComputeContainerVolume sets a volume's size limit (0: none). The
// compute container that mounts it gets a new body.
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
