package api

import (
	"context"
	"net/http"
	"strconv"

	"gpuworks.ai/gpuworks/internal/server/deployment"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// auditedModelStore adapts *store.Store to the model registration, refresh and
// source-id use-case interfaces so every write carries the request's audit
// context and commits atomically with its audit event.
type auditedModelStore struct {
	*store.Store
	ctx   context.Context
	audit store.Audit
}

func (a *apiHandlers) auditedModelStore(r *http.Request) auditedModelStore {
	return auditedModelStore{Store: a.d.Store, ctx: r.Context(), audit: a.audit(r)}
}

func (a *apiHandlers) modelRegistrarFor(r *http.Request) *deployment.ModelRegistrar {
	return deployment.NewModelRegistrar(a.auditedModelStore(r), a.storeDeployments(), a.logoFiles())
}

func (s auditedModelStore) RegisterModel(m *store.Model) (*store.Model, error) {
	return s.Store.RegisterModelAudited(s.ctx, s.audit, m)
}

func (s auditedModelStore) FindOrCreateModel(m *store.Model) (*store.Model, error) {
	return s.Store.FindOrCreateModelAudited(s.ctx, s.audit, m)
}

func (s auditedModelStore) UpsertModel(m *store.Model) (*store.Model, error) {
	return s.Store.UpsertModelAudited(s.ctx, s.audit, m)
}

func (s auditedModelStore) SetModelSourceURL(id uint, sourceURL string) error {
	return s.Store.SetModelSourceURLAudited(s.ctx, s.audit, id, sourceURL)
}

func (s auditedModelStore) SetModelSourceID(id uint, sourceID string) (*store.Model, bool, error) {
	return s.Store.SetModelSourceIDAudited(s.ctx, s.audit, id, sourceID)
}

func (a *apiHandlers) auditModelObject(modelID uint) store.AuditObject {
	if a.d.Store != nil {
		if m, err := a.d.Store.GetModel(modelID); err == nil {
			return store.ModelAuditObject(m)
		}
	}
	if obj, ok := store.RequestedAuditObject("model", strconv.FormatUint(uint64(modelID), 10)); ok {
		return obj
	}
	return store.AuditObject{}
}
