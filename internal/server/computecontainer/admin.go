package computecontainer

import (
	"errors"
	"net/url"
	"path"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

// What administrators decide: the site's policy, the shared directories and
// one person's quota. The routes admit administrators only.

// Policy is what administrators decide about compute containers.
type Policy = ccrow.Policy

// Policy is the site's policy.
func (s *Service) Policy() Policy { return s.Store.ComputeContainerPolicy() }

// EntryState is what became of the policy's Entry on this server, for who
// reaches the console at origin.
func (s *Service) EntryState(origin string) dto.ComputeContainerEntryState {
	state := s.Entry.State()
	console, err := url.Parse(origin)
	state.HTTPOnConsoleHost = err == nil && state.HTTP != nil && strings.EqualFold(state.HTTP.Host, console.Hostname())
	return state
}

// SetPolicy replaces it. Run tells the nodes what containers may reach now
// (networksChanged).
func (s *Service) SetPolicy(c Caller, p Policy) error {
	if err := p.Check(); err != nil {
		return messages.WrapProductError(messages.ErrorComputeContainerPolicyInvalid, err.Error(), map[string]any{"detail": err.Error()}, err)
	}
	if _, err := environment(p.Env); err != nil {
		return err
	}
	if err := s.Entry.Check(p.Entry); err != nil {
		return messages.WrapProductError(messages.ErrorComputeContainerPolicyInvalid, err.Error(), map[string]any{"detail": err.Error()}, err)
	}
	return c.Site.SetComputeContainerPolicy(p)
}

// SharedDirs are the directories users can mount at /shared.
func (s *Service) SharedDirs() ([]dto.ComputeContainerSharedDir, error) {
	list, err := s.Store.ComputeContainerSharedDirs()
	if err != nil {
		return nil, err
	}
	ids := make([]uint, 0, len(list))
	for _, d := range list {
		ids = append(ids, d.StorageID)
	}
	storages, err := s.Store.StorageNames(ids)
	if err != nil {
		return nil, err
	}
	out := make([]dto.ComputeContainerSharedDir, 0, len(list))
	for _, d := range list {
		out = append(out, showSharedDir(d, storages[d.StorageID].Name))
	}
	return out, nil
}

func showSharedDir(d ccrow.SharedDir, storage string) dto.ComputeContainerSharedDir {
	return dto.ComputeContainerSharedDir{ID: d.ID, Name: d.Name, StorageID: d.StorageID, Storage: storage, Path: d.Rel, ReadOnly: d.ReadOnly}
}

// SaveSharedDir adds a shared directory, or changes the one with id.
func (s *Service) SaveSharedDir(c Caller, id uint, req dto.ComputeContainerSharedDirRequest) (dto.ComputeContainerSharedDir, error) {
	var none dto.ComputeContainerSharedDir
	if err := checkName("name", req.Name); err != nil {
		return none, err
	}
	rel := path.Clean("/" + req.Path)[1:]
	if rel == "" || strings.Contains(req.Path, "..") || strings.ContainsAny(req.Path, "\\\x00") || rel == ".gpuworks" || strings.HasPrefix(rel, ".gpuworks/") {
		return none, invalid("path", ReasonFormat) // the platform's own files are never shared
	}
	storages, err := s.Store.StorageNames([]uint{req.StorageID})
	if err != nil {
		return none, err
	}
	storage, ok := storages[req.StorageID]
	if !ok {
		return none, notFound("storage")
	}
	saved, err := c.Site.SaveComputeContainerSharedDir(ccrow.SharedDir{ID: id, Name: req.Name, StorageID: req.StorageID, Rel: rel, ReadOnly: req.ReadOnly})
	if err != nil {
		return none, sharedDirRefusal(req.Name, err)
	}
	return showSharedDir(saved, storage.Name), nil
}

// DeleteSharedDir takes a shared directory back; its files stay. One a
// container mounts is refused.
func (s *Service) DeleteSharedDir(c Caller, id uint) error {
	return sharedDirRefusal("", c.Site.DeleteComputeContainerSharedDir(id))
}

// sharedDirRefusal leaves the refusal of one in use as the store words it.
func sharedDirRefusal(name string, err error) error {
	switch {
	case errors.Is(err, ccrow.ErrNotFound):
		return notFound("shared_dir")
	case errors.Is(err, ccrow.ErrNameTaken):
		return refusal(ccrow.ComputeContainer{Name: name}, err)
	}
	return err
}

// Quota is an account's quota and what it uses. tenantID is the account's.
func (s *Service) Quota(tenantID, userID uint) (dto.ComputeContainerQuota, error) {
	q, own, err := s.InTenant(tenantID).ComputeContainerQuota(userID)
	if err != nil {
		return dto.ComputeContainerQuota{}, refusal(ccrow.ComputeContainer{}, err)
	}
	if !own {
		q = s.Store.ComputeContainerPolicy().Quota()
	}
	cards, computeContainers, err := s.InTenant(tenantID).ComputeContainerUsage(userID)
	return dto.ComputeContainerQuota{MaxGPUs: q.MaxCards, MaxComputeContainers: q.MaxComputeContainers, Own: own, GPUs: cards, ComputeContainers: computeContainers}, err
}

// maxQuota bounds an account's own quota.
const maxQuota = 10000

// SetQuota gives an account its own quota, or with nil the site's again.
func (s *Service) SetQuota(c Caller, tenantID, userID uint, req *dto.ComputeContainerQuotaRequest) (dto.ComputeContainerQuota, error) {
	var own *ccrow.Quota
	if req != nil {
		if req.MaxGPUs < 0 || req.MaxGPUs > maxQuota || req.MaxComputeContainers < 0 || req.MaxComputeContainers > maxQuota {
			return dto.ComputeContainerQuota{}, invalid("quota", ReasonRange)
		}
		own = &ccrow.Quota{MaxCards: req.MaxGPUs, MaxComputeContainers: req.MaxComputeContainers}
	}
	if err := c.Writes(tenantID).SetComputeContainerQuota(userID, own); err != nil {
		return dto.ComputeContainerQuota{}, refusal(ccrow.ComputeContainer{}, err)
	}
	return s.Quota(tenantID, userID)
}
