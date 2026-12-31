package api

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// Compute containers (ADR 0173; docs/explanation/compute-containers.md). The
// handlers decode, call the service and answer; every rule, including who may
// do what, is the service's.

// ComputeContainers is the compute container service
// (computecontainer.Service) as the handlers use it.
type ComputeContainers interface {
	List(c computecontainer.Caller, q computecontainer.ListQuery) ([]dto.ComputeContainer, int64, error)
	Offers(ctx context.Context, c computecontainer.Caller) (dto.ComputeContainerOffers, error)
	Find(c computecontainer.Caller, id string) (computecontainer.Row, error)
	Allow(c computecontainer.Caller, id string, a computecontainer.Action) (computecontainer.Row, error)
	Show(c computecontainer.Caller, list ...computecontainer.Row) ([]dto.ComputeContainer, error)
	// ImageProgram also names the node that was asked.
	ImageProgram(ctx context.Context, c computecontainer.Caller, image string) (program dto.ComputeContainerImageProgram, node string, err error)
	Create(ctx context.Context, c computecontainer.Caller, req dto.ComputeContainerCreateRequest) (computecontainer.Row, error)
	Start(ctx context.Context, c computecontainer.Caller, id string, req dto.ComputeContainerStartRequest) (computecontainer.Row, error)
	Stop(c computecontainer.Caller, id string) (computecontainer.Row, error)
	Restart(c computecontainer.Caller, id string) (computecontainer.Row, error)
	Delete(c computecontainer.Caller, id string) (gone bool, err error)
	Save(c computecontainer.Caller, id, name string) (computecontainer.Row, error)
	Move(ctx context.Context, c computecontainer.Caller, id string, req dto.ComputeContainerMoveRequest) (computecontainer.Row, error)
	Images(c computecontainer.Caller, mine bool) ([]dto.ComputeContainerSavedImage, error)
	DeleteImage(c computecontainer.Caller, id uint) error
	PushImage(c computecontainer.Caller, id uint) error
	Keep(c computecontainer.Caller, id string, hours int) (computecontainer.Row, error)
	AddPort(c computecontainer.Caller, id string, req dto.ComputeContainerPortRequest) (computecontainer.Row, error)
	SetPortVisibility(c computecontainer.Caller, id string, port int, visibility, password string) (computecontainer.Row, error)
	SetReach(c computecontainer.Caller, id string, req dto.ComputeContainerReach) (computecontainer.Row, error)
	SetKeys(c computecontainer.Caller, id string, ids []uint) (computecontainer.Row, error)
	RemovePort(c computecontainer.Caller, id string, port int) (computecontainer.Row, error)
	OpenPort(c computecontainer.Caller, login, id string, port int) (computecontainer.Row, dto.ComputeContainerPortOpen, error)
	Volumes(c computecontainer.Caller, mine bool) ([]computecontainer.VolumeRow, error)
	ShowVolumes(list ...computecontainer.VolumeRow) ([]dto.ComputeContainerVolume, error)
	CreateVolume(c computecontainer.Caller, req dto.ComputeContainerVolumeRequest) (computecontainer.VolumeRow, error)
	ResizeVolume(c computecontainer.Caller, id string, limitBytes int64) (computecontainer.VolumeRow, error)
	DeleteVolume(c computecontainer.Caller, id string, permanent bool) (computecontainer.VolumeRow, error)
	RestoreVolume(c computecontainer.Caller, id, name string) (computecontainer.VolumeRow, error)
	Keys(c computecontainer.Caller) ([]dto.SSHKey, error)
	AddKey(c computecontainer.Caller, req dto.SSHKeyRequest) (dto.SSHKey, error)
	RemoveKey(c computecontainer.Caller, id uint) error
	Policy() computecontainer.Policy
	EntryState(origin string) dto.ComputeContainerEntryState
	SetPolicy(c computecontainer.Caller, p computecontainer.Policy) error
	SharedDirs() ([]dto.ComputeContainerSharedDir, error)
	SaveSharedDir(c computecontainer.Caller, id uint, req dto.ComputeContainerSharedDirRequest) (dto.ComputeContainerSharedDir, error)
	DeleteSharedDir(c computecontainer.Caller, id uint) error
	Quota(tenantID, userID uint) (dto.ComputeContainerQuota, error)
	SetQuota(c computecontainer.Caller, tenantID, userID uint, req *dto.ComputeContainerQuotaRequest) (dto.ComputeContainerQuota, error)
}

func (a *apiHandlers) computeContainerRoutes(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(a.managementAuth, tokensWithinScope, compressJSON)
		a.containerRoutes(r)
	})
	// A terminal and an opened port are for whoever sits at the browser, an SSH key logs in as its
	// account and a quota is part of managing one, so like the rest of accounts
	// they take a login session, no token.
	r.Group(func(r chi.Router) {
		r.Use(a.managementAuth, sessionOnly)
		r.Get("/compute-containers/{id}/terminal", a.computeContainerTerminal)
		r.Post("/compute-containers/{id}/ports/{port}/open", a.openComputeContainerPort)
		r.Get("/ssh-keys", a.listSSHKeys)
		r.Post("/ssh-keys", a.addSSHKey)
		r.Delete("/ssh-keys/{id}", a.removeSSHKey)
		r.Get("/users/{id}/compute-container-quota", a.userComputeContainerQuota)
		r.Put("/users/{id}/compute-container-quota", a.setUserComputeContainerQuota)
		r.Delete("/users/{id}/compute-container-quota", a.resetUserComputeContainerQuota)
	})
}

func (a *apiHandlers) containerRoutes(r chi.Router) {
	r.Get("/compute-containers", a.listComputeContainers)
	r.Post("/compute-containers", a.createComputeContainer)
	r.Get("/compute-containers/offers", a.computeContainerOffers)
	r.Post("/compute-containers/image-program", a.computeContainerImageProgram)
	r.Get("/compute-containers/{id}", a.getComputeContainer)
	r.Delete("/compute-containers/{id}", a.deleteComputeContainer)
	r.Post("/compute-containers/{id}/start", a.startComputeContainer)
	r.Post("/compute-containers/{id}/stop", a.stopComputeContainer)
	r.Post("/compute-containers/{id}/restart", a.restartComputeContainer)
	r.Post("/compute-containers/{id}/images", a.saveComputeContainerImage)
	r.Post("/compute-containers/{id}/move", a.moveComputeContainer)
	r.Post("/compute-containers/{id}/keep", a.keepComputeContainer)
	r.Post("/compute-containers/{id}/ports", a.addComputeContainerPort)
	r.Patch("/compute-containers/{id}/ports/{port}", a.updateComputeContainerPort)
	r.Delete("/compute-containers/{id}/ports/{port}", a.removeComputeContainerPort)
	r.Put("/compute-containers/{id}/network", a.setComputeContainerReach)
	r.Put("/compute-containers/{id}/ssh-keys", a.setComputeContainerSSHKeys)
	r.Get("/compute-containers/{id}/logs", a.computeContainerLogs)

	r.Get("/compute-container-volumes", a.listComputeContainerVolumes)
	r.Post("/compute-container-volumes", a.createComputeContainerVolume)
	r.Patch("/compute-container-volumes/{id}", a.resizeComputeContainerVolume)
	r.Delete("/compute-container-volumes/{id}", a.deleteComputeContainerVolume)
	r.Post("/compute-container-volumes/{id}/restore", a.restoreComputeContainerVolume)

	r.Get("/compute-container-images", a.listComputeContainerImages)
	r.Delete("/compute-container-images/{id}", a.deleteComputeContainerImage)
	r.Post("/compute-container-images/{id}/push", a.pushComputeContainerImage)

	r.Get("/compute-container-policy", a.computeContainerPolicy)
	r.Put("/compute-container-policy", a.setComputeContainerPolicy)
	r.Get("/compute-container-shared-dirs", a.listComputeContainerSharedDirs)
	r.Post("/compute-container-shared-dirs", a.createComputeContainerSharedDir)
	r.Put("/compute-container-shared-dirs/{id}", a.updateComputeContainerSharedDir)
	r.Delete("/compute-container-shared-dirs/{id}", a.deleteComputeContainerSharedDir)
}

// computeContainerCaller is who a request acts for.
func (a *apiHandlers) computeContainerCaller(r *http.Request) computecontainer.Caller {
	claims, _ := a.claimsFromRequest(r)
	writes := a.d.Store.AuditedComputeContainers(a.audit(r))
	caller := computecontainer.CallerOf(claims)
	caller.Writes, caller.Site = computecontainer.WritesIn(writes.InTenant), writes
	return caller
}

// ModuleComputeContainerCaller is the caller of the request ctx is serving, for a
// compiled module's sets of compute containers; what it changes is audited as
// action ("<module>.<verb>"), each compute container in the change's own
// transaction. Without a caller it is refused with HOST_READ_CALLER_REQUIRED.
func ModuleComputeContainerCaller(ctx context.Context, st *store.Store, module, action string) (computecontainer.Caller, error) {
	claims, ok := auth.ClaimsFrom(ctx)
	if !ok {
		return computecontainer.Caller{}, messages.NewProductError(messages.ErrorHostReadCallerRequired,
			"compute containers are bounded by the caller of the request; this context carries none", map[string]any{"read": "compute_containers"})
	}
	writes, err := st.ModuleComputeContainers(ModuleAudit(ctx, module, action))
	if err != nil {
		return computecontainer.Caller{}, err
	}
	caller := computecontainer.CallerOf(claims)
	caller.Writes = computecontainer.WritesIn(writes.InTenant)
	return caller, nil
}

// computeContainerStatuses is the HTTP status of the service's refusals.
var computeContainerStatuses = map[string]int{
	messages.ErrorComputeContainerRequestInvalid: http.StatusBadRequest,
	messages.ErrorComputeContainerPolicyInvalid:  http.StatusBadRequest,
	messages.ErrorSSHKeyInvalid:                  http.StatusBadRequest,
	messages.ErrorComputeContainerNotFound:       http.StatusNotFound,
	messages.ErrorComputeContainerPublicPortsOff: http.StatusForbidden,
	messages.ErrorComputeContainerPrivilegedOff:  http.StatusForbidden, messages.ErrorComputeContainerPrivilegedAdminOnly: http.StatusForbidden,
}

// WriteComputeContainerError answers a refusal of the compute container service, also
// for a compiled module that uses it; those without a status of their own are
// conflicts with the present state.
func WriteComputeContainerError(w http.ResponseWriter, r *http.Request, err error) {
	if writeInUse(w, r, err) {
		return
	}
	var refused *messages.ProductError
	if !errors.As(err, &refused) {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	status, ok := computeContainerStatuses[refused.Code()]
	if !ok {
		status = http.StatusConflict
	}
	var taken *computecontainer.NoCardsError
	if errors.As(err, &taken) {
		writeErrWith(w, status, err, map[string]any{"start_options": taken.Options})
		return
	}
	writeErr(w, status, err)
}

// computeContainerStates are the states the list filters by.
var computeContainerStates = proto.ComputeContainerStates()

// listComputeContainers serves GET
// /api/v1/compute-containers?page=&page_size=&state=&mine=.
func (a *apiHandlers) listComputeContainers(w http.ResponseWriter, r *http.Request) {
	q, err := parseListQuery(r, computeContainerStates)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	items, total, err := a.d.ComputeContainers.List(a.computeContainerCaller(r), computecontainer.ListQuery{
		Mine: r.URL.Query().Get("mine") == "true", States: slices.Sorted(maps.Keys(q.states)), Search: q.search, Offset: (q.page - 1) * q.pageSize, Limit: q.pageSize,
	})
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, dto.ComputeContainerPage{Items: items, Page: q.page, PageSize: q.pageSize, Total: total})
}

func (a *apiHandlers) computeContainerOffers(w http.ResponseWriter, r *http.Request) {
	offers, err := a.d.ComputeContainers.Offers(r.Context(), a.computeContainerCaller(r))
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, offers)
}

// computeContainerImageProgram has a node read what an image runs by itself,
// with the logins it pulls with.
func (a *apiHandlers) computeContainerImageProgram(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerImageProgramRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	program, uuid, err := a.d.ComputeContainers.ImageProgram(r.Context(), a.computeContainerCaller(r), req.Image)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	if node, err := a.d.Store.NodeByUUID(uuid); err == nil {
		a.appendAudit(r, store.NodeAuditObject(node))
	}
	writeJSON(w, http.StatusOK, program)
}

func (a *apiHandlers) getComputeContainer(w http.ResponseWriter, r *http.Request) {
	c := a.computeContainerCaller(r)
	cc, err := a.d.ComputeContainers.Find(c, chi.URLParam(r, "id"))
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	a.answerComputeContainer(w, r, c, http.StatusOK, cc)
}

// answerComputeContainer answers one compute container as c sees it.
func (a *apiHandlers) answerComputeContainer(w http.ResponseWriter, r *http.Request, c computecontainer.Caller, status int, cc computecontainer.Row) {
	shown, err := a.d.ComputeContainers.Show(c, cc)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	writeJSON(w, status, shown[0])
}

// changeComputeContainer runs a change of the compute container the path names and
// answers what the compute container is now.
func (a *apiHandlers) changeComputeContainer(w http.ResponseWriter, r *http.Request, change func(c computecontainer.Caller, id string) (computecontainer.Row, error)) {
	c := a.computeContainerCaller(r)
	cc, err := change(c, chi.URLParam(r, "id"))
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	a.answerComputeContainer(w, r, c, http.StatusOK, cc)
}

func (a *apiHandlers) createComputeContainer(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerCreateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	c := a.computeContainerCaller(r)
	cc, err := a.d.ComputeContainers.Create(r.Context(), c, req)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	a.answerComputeContainer(w, r, c, http.StatusCreated, cc)
}

func (a *apiHandlers) startComputeContainer(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerStartRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.Start(r.Context(), c, id, req)
	})
}

func (a *apiHandlers) stopComputeContainer(w http.ResponseWriter, r *http.Request) {
	a.changeComputeContainer(w, r, a.d.ComputeContainers.Stop)
}

func (a *apiHandlers) restartComputeContainer(w http.ResponseWriter, r *http.Request) {
	a.changeComputeContainer(w, r, a.d.ComputeContainers.Restart)
}

func (a *apiHandlers) saveComputeContainerImage(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerImageRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.Save(c, id, req.Name)
	})
}

// moveComputeContainer answers the new compute container, on the other node.
func (a *apiHandlers) moveComputeContainer(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerMoveRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	c := a.computeContainerCaller(r)
	cc, err := a.d.ComputeContainers.Move(r.Context(), c, chi.URLParam(r, "id"), req)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	a.answerComputeContainer(w, r, c, http.StatusCreated, cc)
}

func (a *apiHandlers) keepComputeContainer(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerKeepRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.Keep(c, id, req.Hours)
	})
}

func (a *apiHandlers) addComputeContainerPort(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerPortRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.AddPort(c, id, req)
	})
}

func (a *apiHandlers) updateComputeContainerPort(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerPortVisibilityRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.SetPortVisibility(c, id, pathPort(r), req.Visibility, req.Password)
	})
}

func (a *apiHandlers) removeComputeContainerPort(w http.ResponseWriter, r *http.Request) {
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.RemovePort(c, id, pathPort(r))
	})
}

func (a *apiHandlers) setComputeContainerReach(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerReach
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.SetReach(c, id, req)
	})
}

func (a *apiHandlers) setComputeContainerSSHKeys(w http.ResponseWriter, r *http.Request) {
	var req dto.ComputeContainerSSHKeysRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	a.changeComputeContainer(w, r, func(c computecontainer.Caller, id string) (computecontainer.Row, error) {
		return a.d.ComputeContainers.SetKeys(c, id, req.SSHKeyIDs)
	})
}

// pathPort is the port the path names, 0 for no number: no compute container declares
// port 0, so the service answers that it does not exist.
func pathPort(r *http.Request) int {
	port, _ := strconv.Atoi(chi.URLParam(r, "port"))
	return port
}

// deleteComputeContainer answers 204 when the compute container is gone
// already, else 202: its node removes the container first.
func (a *apiHandlers) deleteComputeContainer(w http.ResponseWriter, r *http.Request) {
	gone, err := a.d.ComputeContainers.Delete(a.computeContainerCaller(r), chi.URLParam(r, "id"))
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	if gone {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (a *apiHandlers) computeContainerLogs(w http.ResponseWriter, r *http.Request) {
	cc, err := a.d.ComputeContainers.Allow(a.computeContainerCaller(r), chi.URLParam(r, "id"), computecontainer.ActionLogs)
	if err != nil {
		WriteComputeContainerError(w, r, err)
		return
	}
	a.streamContainerLogs(w, r, cc.NodeID, cc.ID)
}
