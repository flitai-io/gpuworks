package store

import (
	"time"

	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// testTenant is a tenant's rows with a request's writes beside the reads and
// the platform's own writes, as the service holds them.
type testTenant struct{ *TenantStore }

func (f ccFixture) tenant(id TenantID) testTenant { return testTenant{f.s.InTenant(id)} }

func (f ccFixture) site() *AuditedComputeContainers {
	return f.s.AuditedComputeContainers(SystemAudit(AuditSourceSeed, "compute_container.test"))
}

func (t testTenant) writes() *AuditedTenantComputeContainers {
	return t.s.AuditedComputeContainers(SystemAudit(AuditSourceSeed, "compute_container.test")).InTenant(t.id)
}

func (t testTenant) CreateComputeContainer(w ccrow.ComputeContainer, newVolume *ccrow.Volume, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	return t.writes().CreateComputeContainer(w, newVolume, claim)
}

func (t testTenant) StartComputeContainer(id string, claim ccrow.Claim) (ccrow.ComputeContainer, error) {
	return t.writes().StartComputeContainer(id, claim)
}

func (t testTenant) RestartComputeContainer(id string) (ccrow.ComputeContainer, error) {
	return t.writes().RestartComputeContainer(id)
}

func (t testTenant) DeleteComputeContainer(id string) (bool, error) {
	return t.writes().DeleteComputeContainer(id)
}

func (t testTenant) RequestComputeContainerSnapshot(id, name string) (ccrow.ComputeContainer, error) {
	return t.writes().RequestComputeContainerSnapshot(id, name, 0)
}

func (t testTenant) KeepComputeContainerUntil(id string, until *time.Time) (ccrow.ComputeContainer, error) {
	return t.writes().KeepComputeContainerUntil(id, until)
}

func (t testTenant) AddComputeContainerPort(id string, p ccrow.Port) (ccrow.ComputeContainer, error) {
	return t.writes().AddComputeContainerPort(id, p)
}

func (t testTenant) RemoveComputeContainerPort(id string, port int) (ccrow.ComputeContainer, error) {
	return t.writes().RemoveComputeContainerPort(id, port)
}

func (t testTenant) SetComputeContainerPortVisibility(id string, port int, visibility, passwordHash string) (ccrow.ComputeContainer, error) {
	return t.writes().SetComputeContainerPortVisibility(id, port, visibility, passwordHash)
}

func (t testTenant) SetComputeContainerQuota(userID uint, quota *ccrow.Quota) error {
	return t.writes().SetComputeContainerQuota(userID, quota)
}

func (t testTenant) CreateComputeContainerVolume(v ccrow.Volume) (ccrow.Volume, error) {
	return t.writes().CreateComputeContainerVolume(v, 0)
}

func (t testTenant) ResizeComputeContainerVolume(id string, limitBytes int64) error {
	return t.writes().ResizeComputeContainerVolume(id, limitBytes)
}

func (t testTenant) TrashComputeContainerVolume(id string, purgeAt time.Time) error {
	return t.writes().TrashComputeContainerVolume(id, purgeAt)
}

func (t testTenant) PurgeComputeContainerVolume(id string) error {
	return t.writes().PurgeComputeContainerVolume(id)
}

func (t testTenant) RestoreComputeContainerVolume(id, name string) error {
	return t.writes().RestoreComputeContainerVolume(id, name)
}

func (t testTenant) SetComputeContainerReach(id string, r ccrow.Reach) (ccrow.ComputeContainer, error) {
	return t.writes().SetComputeContainerReach(id, r)
}

func (t testTenant) SetComputeContainerSSHKeys(id string, userID uint, ids []uint) (ccrow.ComputeContainer, error) {
	return t.writes().SetComputeContainerSSHKeys(id, userID, ids)
}

func (t testTenant) AddSSHKey(k sshkeys.Key) (sshkeys.Key, error) {
	return t.writes().AddSSHKey(k)
}

func (t testTenant) RemoveSSHKey(userID, id uint) error {
	return t.writes().RemoveSSHKey(userID, id)
}

func (t testTenant) MoveComputeContainer(id string, m ccrow.Move) (ccrow.ComputeContainer, error) {
	return t.writes().MoveComputeContainer(id, m)
}

func (t testTenant) RetryComputeContainerMove(id string) (ccrow.ComputeContainer, error) {
	return t.writes().RetryComputeContainerMove(id, 0)
}
