package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/imagecatalog/community"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/webterm"
)

func (a *apiHandlers) getSettings(w http.ResponseWriter, r *http.Request) {
	// A leadership transition closes in-flight reads with transient driver
	// errors. The request-boundary retry keeps the same freshness contract; it
	// never serves stale or cached settings.
	m, err := allSettingsWithReadRetry(r.Context(), a.d.Store.RuntimeBackend(), a.d.Store.AllSettings, store.ClusterMembershipGrantTimeout)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	// Values are JSON strings; return them parsed for convenience.
	out := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		if v == "" {
			continue
		}
		out[k] = settingValueJSON(store.SettingKey(k), v)
	}
	// The telemetry export setting holds encrypted header values; it is read
	// through its own route only.
	delete(out, store.SettingTelemetryExport.String())
	delete(out, store.SettingTemplateRepository.String())
	// Branding carries an inline logo; it is read through /branding only.
	delete(out, store.SettingBranding.String())
	// Data retention has its bounds and status beside it on its own route.
	delete(out, store.SettingDataRetention.String())
	// Audit retention is managed through Host.AuditRetention / SetAuditRetention only.
	delete(out, store.SettingAuditRetentionDays.String())
	// Access address is validated and converged through its own route only.
	delete(out, store.SettingAccessAddress.String())
	// The business settings a cluster keeps here instead of server.yaml that
	// have their own routes are read through those routes, as on a single
	// server (ADR 0120).
	for k := range serverFileSettingRoutes {
		delete(out, k.String())
	}
	delete(out, store.SettingBackgroundDebugPolicy.String())
	delete(out, store.SettingStandbyFence.String())
	delete(out, store.SettingWriteFreeze.String())
	out[store.SettingDeploymentPolicy.String()] = deploymentPolicyJSON(m[store.SettingDeploymentPolicy.String()])
	a.overlayAuthSessionSettings(out)
	writeJSON(w, http.StatusOK, out)
}

// serverFileSettingRoutes are the routes that save the settings a cluster
// keeps in the replicated database instead of server.yaml (ADR 0120
// decision 6): each is validated and applied there, never stored raw here.
var serverFileSettingRoutes = map[store.SettingKey]string{
	store.SettingUpdateChannel:    "/api/v1/updates/channel",
	store.SettingAutoCheckUpdates: "/api/v1/updates/auto-check",
	store.SettingUsageReport:      "/api/v1/usage-report/enabled",
	store.SettingOutboundPolicy:   "/api/v1/server/outbound-policy",
}

func (a *apiHandlers) putSetting(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	if key == store.SettingTemplateRepository.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "use the template repository settings endpoint", map[string]any{"setting": key, "route": "/api/v1/server/template-repository"})
		return
	}
	if store.IsInternalSchedulingSetting(store.SettingKey(key)) {
		writeErr(w, http.StatusForbidden, store.ErrInternalSchedulingSetting)
		return
	}
	if key == "default_model_source" {
		writeProductError(w, http.StatusGone, ErrorSettingRemoved, "default_model_source has been removed; choose model_source explicitly", map[string]any{"setting": key})
		return
	}
	if key == string(store.SettingImageRegistryRewrites) || key == "image_registry_mirrors" || key == "image_registry_presets" {
		// Where images are pulled from is set by pull source rules now.
		writeProductError(w, http.StatusGone, ErrorSettingRemoved, key+" has been removed; configure pull source rules under /api/v1/pull/source-rules", map[string]any{"setting": key, "route": "/api/v1/pull/source-rules"})
		return
	}
	if key == store.SettingNetwork.String() || strings.HasPrefix(key, store.SettingNetworkNodePrefix.String()) {
		// Proxies are entries of the pull settings now, selected by node
		// requirements; URL rewrites became site rules.
		writeProductError(w, http.StatusGone, ErrorSettingRemoved, key+" has been removed; configure proxies under /api/v1/pull/proxies and site rules under /api/v1/pull/source-rules", map[string]any{"setting": key, "route": "/api/v1/pull/proxies"})
		return
	}
	if key == store.SettingTelemetryExport.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "telemetry_export is set through PUT /api/v1/telemetry/export", map[string]any{"setting": key, "route": "/api/v1/telemetry/export"})
		return
	}
	if key == store.SettingBranding.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "branding is set through PATCH /api/v1/branding", map[string]any{"setting": key, "route": "/api/v1/branding"})
		return
	}
	if key == store.SettingBackgroundDebugPolicy.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "background diagnostics are configured through their own route", map[string]any{"setting": key, "route": "/api/v1/diagnostics/background-policy"})
		return
	}
	if key == store.SettingDataRetention.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "data_retention is set through PUT /api/v1/data-retention", map[string]any{"setting": key, "route": "/api/v1/data-retention"})
		return
	}
	if key == store.SettingAuditRetentionDays.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "audit_retention_days is managed through the audit retention endpoint", map[string]any{"setting": key, "route": "/api/v1/audit-events/retention"})
		return
	}
	if key == store.SettingAccessAddress.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "access_address is set through PUT /api/v1/access-address", map[string]any{"setting": key, "route": "/api/v1/access-address"})
		return
	}
	if key == store.SettingStandbyFence.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "standby_fence is managed through POST /api/v1/cluster/standby/activate", map[string]any{"setting": key, "route": "/api/v1/cluster/standby/activate"})
		return
	}
	if key == store.SettingWriteFreeze.String() {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "write_freeze is managed through PUT /api/v1/maintenance/write-freeze", map[string]any{"setting": key, "route": "/api/v1/maintenance/write-freeze"})
		return
	}
	if route, ok := serverFileSettingRoutes[store.SettingKey(key)]; ok {
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, key+" is set through "+route, map[string]any{"setting": key, "route": route})
		return
	}
	if key == store.SettingSecurityPolicy.String() {
		// A whole-object replace here would silently clear switches the body
		// does not name — including the one that decides whether /v1 asks for
		// a key — so the partial patch on its own route is the only way in.
		writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "security is set through PATCH /api/v1/security/settings", map[string]any{"setting": key, "route": "/api/v1/security/settings"})
		return
	}
	// A setting's value is JSON whose shape the key decides, so it is read
	// as bytes, refused unless it is one JSON value, decoded by the keys the
	// API validates itself below, and checked as the key's type before it is
	// stored. Nothing else is stored: one unreadable setting would be
	// reported by every read of it.
	body, ok := readJSONBody(w, r, rawRequestBody)
	if !ok {
		return
	}
	if !json.Valid(body) {
		writeErr(w, http.StatusBadRequest, store.InvalidSettingError(store.SettingKey(key), nil))
		return
	}
	var err error
	if key == "image_community_catalog" {
		var cfg community.Catalog
		if !decodeJSONBytes(w, body, &cfg, jsonBody{}) {
			return
		}
		if err := community.ValidateRepos(cfg.Repos); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		// Schema 3 added registry and siblings; a schema 2 document is the
		// same shape without them and stays valid.
		if cfg.SchemaVersion == 0 {
			cfg.SchemaVersion = 3
		}
		if cfg.SchemaVersion != 2 && cfg.SchemaVersion != 3 {
			writeProductError(w, http.StatusBadRequest, ErrorCommunityCatalogSchemaInvalid, "image_community_catalog schema_version must be 3", map[string]any{"required": 3})
			return
		}
		body, err = json.Marshal(cfg)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if key == store.SettingDeploymentPolicy.String() {
		if body, err = a.deploymentPolicyBody(w, body); err != nil {
			return
		}
	}
	var updatedTerminal *store.TerminalSettings
	if key == store.SettingTerminalPolicy.String() {
		// These values govern a feature that hands out a root shell on
		// every GPU node; the route's settings.manage, an administrator's
		// action, keeps a member from re-enabling a terminal an
		// administrator switched off. Overlay onto the currently stored policy
		// so partial PUTs (e.g. emergency {"enabled":false}) preserve
		// host_enabled, container_enabled, allowed_cidrs, and limits; only an
		// unreadable/corrupt row falls back to defaults so PUT can repair it.
		cfg, err := a.d.Store.ReadTerminalSettings()
		if err != nil {
			if !errors.Is(err, store.ErrTerminalSettingsInvalid) {
				writeErr(w, http.StatusInternalServerError, err)
				return
			}
			cfg = store.DefaultTerminalSettings()
		}
		if !decodeJSONBytes(w, body, &cfg, jsonBody{}) {
			return
		}
		normalized, err := store.NormalizeTerminalSettings(cfg)
		if err != nil {
			if writeTerminalCIDRError(w, err) {
				return
			}
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		cfg = normalized
		updatedTerminal = &cfg
		body, err = json.Marshal(cfg)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
	}
	// What the key's readers would refuse is not stored (SETTING_JSON_INVALID).
	if body, err = checkedSettingBody(store.SettingKey(key), body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !a.checkSettingStepUp(w, r, key, body) {
		return
	}
	// The generic settings route carries an arbitrary key from the URL path.
	// This is the one boundary where an untyped key legitimately enters the
	// store; every in-process caller names a store.Setting* constant instead.
	if err := setSettingWithWriteRetry(r.Context(), a.d.Store.RuntimeBackend(), a.audit(r), func(ctx context.Context, by store.Audit) error {
		if handled, err := a.saveAuthOrSessionSetting(ctx, by, store.SettingKey(key), body); handled {
			return err
		}
		return a.d.Store.SetBusinessSetting(ctx, by, store.SettingKey(key), string(body))
	}, settingsWriteRetryBudget); err != nil {
		var settingsErr *ServerSettingsError
		if errors.As(err, &settingsErr) {
			writeServerSettingsError(w, err)
			return
		}
		a.logSettingWriteError(r, err)
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if key == "orphan_cleanup" {
		a.requestSyncAllNodes()
	}
	if updatedTerminal != nil && a.d.Terminal.Sessions != nil {
		policy := *updatedTerminal
		a.d.Terminal.Sessions.DisconnectWhere(func(s *webterm.Session) bool {
			return !policy.Allows(s.Target, s.ClientAddr)
		}, webterm.ReasonPolicyClosed)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "saved"})
}
