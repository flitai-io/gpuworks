package proxy

import (
	"encoding/json"
	"net/http"
)

// model is one entry of the GET /v1/models list. The two fact fields are
// omitempty: a model that declares no context length (registered from a
// repository without a config.json) or no modalities leaves them out, so the
// list never claims a zero it does not mean.
type model struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	OwnedBy string `json:"owned_by"`
	// ContextLength is the context length the model declares, in tokens.
	ContextLength int64 `json:"context_length,omitempty"`
	// InputModalities are the inputs the model declares it takes, for example
	// ["text","image"].
	InputModalities []string `json:"input_modalities,omitempty"`
}

// ModelsHandler serves GET /v1/models listing deployed served-names (OpenAI
// shape), only those of the caller's tenant (the key's, or the default
// tenant's for a request the gateway accepted without a key) whose
// deployments the caller's API key may call (ADR 0099 decision 4).
//
// It answers from the route table the gateway routes requests by, not from
// the store: a client polling the list reads no deployment rows, and every
// name it lists is one a request can reach. A name several deployments share
// (created before served names were unique) is listed once, and the list is
// in name order so two polls with no change read the same.
//
// Each listed model also carries what the model row declares about itself —
// its context length and its input modalities — because an upstream gateway
// routing through this one has to state both to its own clients and the
// route table does not hold them. They come from the model cache
// (model_facts_cache.go), which reads the models table and no deployment, so
// a poll still reads no deployment row. A model that declares neither leaves
// both fields out.
func (p *Proxy) ModelsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, identity, ok := p.authenticate(w, r)
		if !ok {
			return
		}
		out := []model{}
		for _, served := range p.routes.servedModels(callerTenant(caller), identity.Allows) {
			entry := model{ID: served.name, Object: "model", OwnedBy: "gpuworks"}
			if served.modelID != 0 {
				if fact, err := p.facts.forModel(served.modelID); err == nil {
					entry.ContextLength = fact.contextLength
					entry.InputModalities = fact.supported
				}
			}
			out = append(out, entry)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": out})
	}
}
