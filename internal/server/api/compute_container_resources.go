package api

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// What compute containers use besides themselves: data volumes, SSH keys,
// shared directories, quotas and the site's policy.

func (a *apiHandlers) listComputeContainerVolumes(w http.ResponseWriter, r *http.Request) {
	list, err := a.d.ComputeContainers.Volumes(a.computeContainerCaller(r), r.URL.Query().Get("mine") == "true")
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	shown, err := a.d.ComputeContainers.ShowVolumes(list...)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]dto.ComputeContainerVolume{"items": shown})
}

// changedVolume answers a changed volume, or why it was not changed.
func (a *apiHandlers) changedVolume(w http.ResponseWriter, r *http.Request, status int, v computecontainer.VolumeRow, err error) {
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	shown, err := a.d.ComputeContainers.ShowVolumes(v)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, status, shown[0])
}

func (a *apiHandlers) createComputeContainerVolume(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerVolumeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	v, err := a.d.ComputeContainers.CreateVolume(a.computeContainerCaller(r), req)
	a.changedVolume(w, r, http.StatusCreated, v, err)
}

func (a *apiHandlers) resizeComputeContainerVolume(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerVolumeResizeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	v, err := a.d.ComputeContainers.ResizeVolume(a.computeContainerCaller(r), chi.URLParam(r, "id"), req.LimitBytes)
	a.changedVolume(w, r, http.StatusOK, v, err)
}

// deleteComputeContainerVolume answers 202: a node moves the files to the trash, or
// with permanent=true erases them.
func (a *apiHandlers) deleteComputeContainerVolume(w http.ResponseWriter, r *http.Request) {
	v, err := a.d.ComputeContainers.DeleteVolume(a.computeContainerCaller(r), chi.URLParam(r, "id"), r.URL.Query().Get("permanent") == "true")
	a.changedVolume(w, r, http.StatusAccepted, v, err)
}

// restoreComputeContainerVolume answers 202: a node moves the files back first.
func (a *apiHandlers) restoreComputeContainerVolume(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerVolumeRestoreRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	v, err := a.d.ComputeContainers.RestoreVolume(a.computeContainerCaller(r), chi.URLParam(r, "id"), req.Name)
	a.changedVolume(w, r, http.StatusAccepted, v, err)
}

func (a *apiHandlers) listSSHKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := a.d.ComputeContainers.Keys(a.computeContainerCaller(r))
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]dto.SSHKey{"items": keys})
}

func (a *apiHandlers) addSSHKey(w http.ResponseWriter, r *http.Request) {
	var req dto.SSHKeyRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	key, err := a.d.ComputeContainers.AddKey(a.computeContainerCaller(r), req)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, key)
}

func (a *apiHandlers) removeSSHKey(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	if err := a.d.ComputeContainers.RemoveKey(a.computeContainerCaller(r), id); err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *apiHandlers) computeContainerPolicy(w http.ResponseWriter, r *http.Request) {
	a.writeComputeContainerPolicy(w, r)
}

// writeComputeContainerPolicy answers the policy, what became of its entry and
// the host whose stored login pushes to its image repository.
func (a *apiHandlers) writeComputeContainerPolicy(w http.ResponseWriter, r *http.Request) {
	policy := a.d.ComputeContainers.Policy()
	loginHost := ""
	if registry := policy.ImageRegistry(); registry != "" {
		var err error
		if loginHost, err = store.NormalizeCredentialHost(registry); err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, struct {
		computecontainer.Policy
		EntryState               dto.ComputeContainerEntryState `json:"entry_state"`
		ImageRepositoryLoginHost string                         `json:"image_repository_login_host"`
	}{policy, a.d.ComputeContainers.EntryState(a.managementRequestOrigin(r)), loginHost})
}

// setComputeContainerPolicy replaces the policy. The body is laid over the present
// one, so a client that predates a field leaves it as it is.
func (a *apiHandlers) setComputeContainerPolicy(w http.ResponseWriter, r *http.Request) {
	p := a.d.ComputeContainers.Policy()
	env := p.Env
	p.Env = nil // JSON adds to a map; the body's replaces it
	if !decodeJSONBody(w, r, &p) {
		return
	}
	if p.Env == nil {
		p.Env = env
	}
	if err := a.d.ComputeContainers.SetPolicy(a.computeContainerCaller(r), p); err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	a.writeComputeContainerPolicy(w, r)
}

func (a *apiHandlers) listComputeContainerSharedDirs(w http.ResponseWriter, r *http.Request) {
	dirs, err := a.d.ComputeContainers.SharedDirs()
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]dto.ComputeContainerSharedDir{"items": dirs})
}

func (a *apiHandlers) createComputeContainerSharedDir(w http.ResponseWriter, r *http.Request) {
	a.saveComputeContainerSharedDir(w, r, 0, http.StatusCreated)
}

func (a *apiHandlers) updateComputeContainerSharedDir(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	if id == 0 {
		writeErr(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	a.saveComputeContainerSharedDir(w, r, id, http.StatusOK)
}

func (a *apiHandlers) saveComputeContainerSharedDir(w http.ResponseWriter, r *http.Request, id uint, status int) {
	var req dto.ComputeContainerSharedDirRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	dir, err := a.d.ComputeContainers.SaveSharedDir(a.computeContainerCaller(r), id, req)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, status, dir)
}

func (a *apiHandlers) deleteComputeContainerSharedDir(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	if err := a.d.ComputeContainers.DeleteSharedDir(a.computeContainerCaller(r), id); err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// userComputeContainerQuota serves GET /api/v1/users/{id}/compute-container-quota.
func (a *apiHandlers) userComputeContainerQuota(w http.ResponseWriter, r *http.Request) {
	a.answerComputeContainerQuota(w, r, func(_ computecontainer.Caller, tenant, user uint) (dto.ComputeContainerQuota, error) {
		return a.d.ComputeContainers.Quota(tenant, user)
	})
}

// setUserComputeContainerQuota gives an account its own quota.
func (a *apiHandlers) setUserComputeContainerQuota(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerQuotaRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.answerComputeContainerQuota(w, r, func(c computecontainer.Caller, tenant, user uint) (dto.ComputeContainerQuota, error) {
		return a.d.ComputeContainers.SetQuota(c, tenant, user, &req)
	})
}

// resetUserComputeContainerQuota gives an account the site's quota again.
func (a *apiHandlers) resetUserComputeContainerQuota(w http.ResponseWriter, r *http.Request) {
	a.answerComputeContainerQuota(w, r, func(c computecontainer.Caller, tenant, user uint) (dto.ComputeContainerQuota, error) {
		return a.d.ComputeContainers.SetQuota(c, tenant, user, nil)
	})
}

// answerComputeContainerQuota runs act for the account the path names, one of the
// caller's tenant, and answers its quota.
func (a *apiHandlers) answerComputeContainerQuota(w http.ResponseWriter, r *http.Request, act func(c computecontainer.Caller, tenant, user uint) (dto.ComputeContainerQuota, error)) {
	user, err := a.inTenant(r).UserByID(parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	quota, err := act(a.computeContainerCaller(r), uint(user.TenantID), user.ID)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, quota)
}
