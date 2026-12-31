package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/provider"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// providerKindsDTO lists the kinds an account can be added for, and the
// platform types to offer them under, in order, each naming its kinds.
type providerKindsDTO struct {
	Items      []provider.KindInfo   `json:"items"`
	Total      int                   `json:"total"`
	Categories []providerCategoryDTO `json:"categories"`
	// States are the values GET /providers's state filter takes, in the order
	// the platforms page offers them: an account's own, then a cluster
	// entry's (providerListStates).
	States []string `json:"states"`
}

type providerCategoryDTO struct {
	provider.CategoryInfo
	// Kinds are the kinds filed under the type, in the order of items; none
	// for the Kubernetes type, which is added as a cluster entry.
	Kinds []string `json:"kinds"`
}

// providerCategoryOther files the kinds no platform type declares.
const providerCategoryOther provider.Category = "other"

func (a *apiHandlers) providerKinds(w http.ResponseWriter, r *http.Request) {
	kinds := []provider.KindInfo{}
	if a.d.Providers != nil {
		kinds = a.d.Providers.AvailableKinds()
	}
	writeJSON(w, http.StatusOK, providerKindsDTO{Items: kinds, Total: len(kinds), Categories: providerCategories(kinds), States: providerListStates()})
}

// providerCategories are the platform types in provider.Categories order,
// keeping a vendor type only when one of kinds is filed under it, then one for
// the kinds filed under none, and the cluster types (Kubernetes, Slurm) last.
func providerCategories(kinds []provider.KindInfo) []providerCategoryDTO {
	byCategory := map[provider.Category][]string{}
	for _, k := range kinds {
		c := k.Category
		if c == "" {
			c = providerCategoryOther
		}
		byCategory[c] = append(byCategory[c], k.Kind)
	}
	out := []providerCategoryDTO{}
	var clusters []providerCategoryDTO
	for _, c := range provider.Categories() {
		if c.KubeCluster || c.ClusterKind != "" {
			clusters = append(clusters, providerCategoryDTO{CategoryInfo: c, Kinds: []string{}})
			continue
		}
		if names := byCategory[c.ID]; len(names) > 0 {
			out = append(out, providerCategoryDTO{CategoryInfo: c, Kinds: names})
		}
		delete(byCategory, c.ID)
	}
	if names := byCategory[providerCategoryOther]; len(names) > 0 {
		out = append(out, providerCategoryDTO{CategoryInfo: provider.CategoryInfo{ID: providerCategoryOther}, Kinds: names})
	}
	return append(out, clusters...)
}

// getProvider exposes an explicit edit projection, never the credential object.
func (a *apiHandlers) getProvider(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	p, err := a.d.Store.GetProvider(parseUint(chi.URLParam(r, "id")))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	creds, err := a.d.Providers.EditableCredentials(p)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		ID        uint              `json:"id"`
		Name      string            `json:"name"`
		Kind      string            `json:"kind"`
		Endpoint  string            `json:"endpoint"`
		PublicKey string            `json:"public_key"`
		Extra     map[string]string `json:"extra"`
	}{p.ID, p.Name, p.Kind, creds.Endpoint, creds.PublicKey, creds.Extra})
}

func (a *apiHandlers) addProvider(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	var req struct {
		Kind       string            `json:"kind"`
		Name       string            `json:"name"`
		Endpoint   string            `json:"endpoint"`
		APIKey     string            `json:"api_key"`
		PublicKey  string            `json:"public_key"`
		PrivateKey string            `json:"private_key"`
		Extra      map[string]string `json:"extra"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if !validateName(w, req.Name) {
		return
	}
	p, err := a.d.Providers.AddAudited(r.Context(), a.audit(r), req.Kind, req.Name, provider.Credentials{
		Endpoint: req.Endpoint, APIKey: req.APIKey, PublicKey: req.PublicKey, PrivateKey: req.PrivateKey, Extra: req.Extra,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": p.ID, "kind": p.Kind, "name": p.Name})
}

func (a *apiHandlers) updateProvider(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	p, err := a.d.Store.GetProvider(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var req struct {
		Name       string            `json:"name"`
		Endpoint   string            `json:"endpoint"`
		APIKey     string            `json:"api_key"`
		PublicKey  string            `json:"public_key"`
		PrivateKey string            `json:"private_key"`
		Extra      map[string]string `json:"extra"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if !validateName(w, req.Name) {
		return
	}
	updated, err := a.d.Providers.UpdateAudited(r.Context(), a.audit(r), id, firstNonEmpty(strings.TrimSpace(req.Name), p.Name), provider.Credentials{
		Endpoint: req.Endpoint, APIKey: req.APIKey, PublicKey: req.PublicKey, PrivateKey: req.PrivateKey, Extra: req.Extra,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": updated.ID, "kind": updated.Kind, "name": updated.Name})
}

func (a *apiHandlers) syncProvider(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	insts, err := a.d.Providers.SyncAudited(r.Context(), a.audit(r), id)
	if err != nil {
		writeProviderOpErr(w, err)
		return
	}
	// What a sync found is what the account's instance list shows: its own instances, as stored.
	own, err := a.d.Store.AccountInstances(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	kept := make(map[string]bool, len(own))
	for _, p := range own {
		kept[p.ExternalID] = true
	}
	listed := make([]provider.Instance, 0, len(own))
	for _, inst := range insts {
		if kept[inst.ExternalID] {
			listed = append(listed, inst)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": len(listed), "instances": listed})
}

// providerInstances lists the account's own instances. The nodes of its
// managed Kubernetes clusters and the compute nodes of its HPC clusters are
// left out: the vendor lists them as instances too, but they join through
// their cluster and are the cluster's (GET /providers/{id}/clusters and
// /hpc-clusters).
func (a *apiHandlers) providerInstances(w http.ResponseWriter, r *http.Request) {
	id := parseUint(chi.URLParam(r, "id"))
	p, err := a.d.Store.GetProvider(id)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, store.ErrNotFound) {
			status = http.StatusNotFound
		}
		writeErr(w, status, err)
		return
	}
	pis, err := a.d.Store.AccountInstances(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	var caps provider.Capabilities
	if a.d.Providers != nil {
		caps, _ = a.d.Providers.KindCapabilities(p.Kind)
	}
	type instanceDTO struct {
		ExternalID     string                   `json:"external_id"`
		Name           string                   `json:"name"`
		GPUModel       string                   `json:"gpu_model"`
		GPUCount       int                      `json:"gpu_count"`
		Power          string                   `json:"power"`
		PricePerHr     float64                  `json:"price_per_hr"`
		PriceCurrency  string                   `json:"price_currency,omitempty"`
		Region         string                   `json:"region"`
		PublicIP       string                   `json:"public_ip"`
		SSHPort        int                      `json:"ssh_port"`
		SSHUser        string                   `json:"ssh_user"`
		SSHConnections []provider.SSHConnection `json:"ssh_connections"`
		Kind           string                   `json:"kind"`
		NodeID         uint                     `json:"node_id"`
		// Actions are the operations the instance allows now (power_on |
		// power_off | install | delete). A client offers exactly these.
		Actions []string `json:"actions"`
	}
	out := make([]instanceDTO, 0, len(pis))
	for _, p := range pis {
		connections := []provider.SSHConnection{}
		if strings.TrimSpace(p.SSHConnections) != "" {
			_ = json.Unmarshal([]byte(p.SSHConnections), &connections)
		}
		out = append(out, instanceDTO{
			ExternalID: p.ExternalID, Name: p.Name, GPUModel: p.GPUModel, GPUCount: p.GPUCount,
			Power: p.Power, PricePerHr: p.PricePerHr, PriceCurrency: caps.BillingCurrency, Region: p.Region, PublicIP: p.PublicIP,
			SSHPort: p.SSHPort, SSHUser: p.SSHUser, SSHConnections: connections, Kind: p.Kind, NodeID: p.NodeID,
			Actions: provider.InstanceActions(caps, p.Power, p.NodeID, p.ManagedCluster, p.HPCClusterID),
		})
	}
	writeJSON(w, http.StatusOK, dto.NewList(out))
}

func (a *apiHandlers) createProviderInstance(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	var req provider.CreateInstanceRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if !validateName(w, req.Name) || !a.nodeEnrollmentOpen(w) {
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	inst, err := a.d.Providers.CreateInstance(r.Context(), id, req)
	if err != nil {
		writeProviderOpErr(w, err)
		return
	}
	a.appendProviderAudit(r, id)
	writeJSON(w, http.StatusCreated, inst)
}

func (a *apiHandlers) deleteProviderInstance(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	err := a.d.Providers.DeleteInstanceAudited(r.Context(), a.audit(r), parseUint(chi.URLParam(r, "id")), chi.URLParam(r, "externalID"))
	if err != nil {
		writeProviderOpErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (a *apiHandlers) powerProviderInstance(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if !decodeJSONBody(w, r, &req) {
		return
	}
	var on bool
	switch strings.ToLower(strings.TrimSpace(req.Action)) {
	case "on", "power_on", "start", "running":
		on = true
	case "off", "power_off", "stop", "stopped":
		on = false
	default:
		writeProductError(w, http.StatusBadRequest, ErrorProviderActionInvalid, "action must be on or off", nil)
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	err := a.d.Providers.Power(r.Context(), id, chi.URLParam(r, "externalID"), on)
	if err != nil {
		writeProviderOpErr(w, err)
		return
	}
	a.appendProviderAudit(r, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

func (a *apiHandlers) resizeProviderInstance(w http.ResponseWriter, r *http.Request) {
	if a.d.Providers == nil {
		writeErr(w, http.StatusServiceUnavailable, unavailable(errNoProviders))
		return
	}
	var req provider.ResizeInstanceRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	id := parseUint(chi.URLParam(r, "id"))
	err := a.d.Providers.ResizeInstance(r.Context(), id, chi.URLParam(r, "externalID"), req)
	if err != nil {
		writeProviderOpErr(w, err)
		return
	}
	a.appendProviderAudit(r, id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "accepted"})
}

// statusProviderFailed answers a cloud operation the vendor (its API, or the
// instance over SSH) failed. Not 502: a CDN or tunnel in front of the server
// (Cloudflare does) swaps a 502 or 504 body for its own page, and the body is
// the reason the operator has to act on.
const statusProviderFailed = http.StatusFailedDependency

func writeProviderOpErr(w http.ResponseWriter, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	var inCluster *provider.InstanceInClusterError
	if errors.As(err, &inCluster) {
		writeErr(w, http.StatusConflict, wrapProductError(ErrorProviderInstanceInCluster, err.Error(), map[string]any{"cluster": inCluster.Cluster}, err))
		return
	}
	var inHPC *provider.InstanceInHPCClusterError
	if errors.As(err, &inHPC) {
		writeErr(w, http.StatusConflict, wrapProductError(ErrorProviderInstanceInHPCCluster, err.Error(), map[string]any{"cluster": inHPC.Cluster}, err))
		return
	}
	if errors.Is(err, provider.ErrUnsupported) {
		writeErr(w, http.StatusNotImplemented, err)
		return
	}
	writeErr(w, statusProviderFailed, err)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

const errNoProviders = staticErr("cloud providers not available")

// syncedAt is an account's last sync time as the list carries it; empty before the first.
func syncedAt(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
