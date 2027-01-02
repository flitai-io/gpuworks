package api

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// auditRouteNames are the names of the events of the routes behind
// managementAuth whose events do not have the action of ADR 0101: those that
// take none, what people do to their own account, and those whose action covers
// several things an audit must tell apart. They name events only: the action
// still decides who is allowed.
var auditRouteNames = map[string]string{
	"PUT /api/v1/apikeys/{prefix}/name":               auth.AuditAPIKeyRename,
	"POST /api/v1/apikeys/{prefix}/enable":            auth.AuditAPIKeyEnable,
	"POST /api/v1/apikeys/{prefix}/rotate":            auth.AuditAPIKeyRotate,
	"POST /api/v1/auth/password":                      auth.AuditPassword,
	"POST /api/v1/auth/mfa/totp/enrollment":           auth.AuditMFAEnrollStart,
	"POST /api/v1/auth/mfa/totp":                      auth.AuditMFAEnrollConfirm,
	"POST /api/v1/auth/mfa/recovery-codes/regenerate": auth.AuditMFARecoveryCodesRegenerate,
	"POST /api/v1/auth/mfa/{method}/remove":           auth.AuditMFARemove,
	"POST /api/v1/auth/step-up":                       auth.AuditStepUp,
	"POST /api/v1/notices/read":                       auth.AuditNoticesRead,

	"POST /api/v1/users":                                auth.AuditUserCreate,
	"POST /api/v1/users/{id}/disable":                   auth.AuditUserDisable,
	"POST /api/v1/users/{id}/enable":                    auth.AuditUserEnable,
	"POST /api/v1/users/{id}/lock":                      auth.AuditUserLock,
	"POST /api/v1/users/{id}/unlock":                    auth.AuditUserUnlock,
	"POST /api/v1/users/{id}/grant-admin":               auth.AuditUserGrantAdmin,
	"POST /api/v1/users/{id}/revoke-admin":              auth.AuditUserRevokeAdmin,
	"POST /api/v1/users/{id}/password":                  auth.AuditUserResetPassword,
	"POST /api/v1/users/{id}/mfa/reset":                 auth.AuditUserResetMFA,
	"POST /api/v1/users/{id}/revoke-api-keys":           auth.AuditUserRevokeAPIKeys,
	"PUT /api/v1/users/{id}/display-name":               auth.AuditUserSetDisplayName,
	"POST /api/v1/users/{id}/identities":                auth.AuditUserLinkIdentity,
	"DELETE /api/v1/users/{id}/identities/{identityID}": auth.AuditUserUnlinkIdentity,
	"PUT /api/v1/users/{id}/compute-container-quota":    auth.AuditUserSetQuota,
	"DELETE /api/v1/users/{id}/compute-container-quota": auth.AuditUserResetQuota,

	"POST /api/v1/tenants":              auth.AuditTenantCreate,
	"PATCH /api/v1/tenants/{id}":        auth.AuditTenantRename,
	"POST /api/v1/tenants/{id}/disable": auth.AuditTenantDisable,
	"POST /api/v1/tenants/{id}/enable":  auth.AuditTenantEnable,
}

// auditRouteObjects is what a refused or failed request was about: the kind of
// the object that the last parameter of the pattern names, for the route of
// that pattern and for every route below it.
var auditRouteObjects = map[string]string{
	"/api/v1/agent-upgrades/{id}":                "agent_upgrade",
	"/api/v1/ai/configs/{id}":                    "ai_config",
	"/api/v1/apikeys/{prefix}":                   "api_key",
	"/api/v1/batches/{id}":                       "batch",
	"/api/v1/benchmarks/{id}":                    "benchmark",
	"/api/v1/community/copies/{id}":              "community_copy",
	"/api/v1/community/stages/{id}":              "community_stage",
	"/api/v1/deployments/{id}":                   "deployment",
	"/api/v1/image-series/{id}":                  "image_series",
	"/api/v1/images/nodes/{uuid}":                "node",
	"/api/v1/images/versions/{id}":               "image",
	"/api/v1/images/{id}":                        "image",
	"/api/v1/instances/{uuid}":                   "instance",
	"/api/v1/kube/clusters/{uuid}":               "kube_cluster",
	"/api/v1/models/{id}":                        "model",
	"/api/v1/networks/{id}":                      "network",
	"/api/v1/nodes/{uuid}":                       "node",
	"/api/v1/platform-tokens/{id}":               "platform_token",
	"/api/v1/plugins/overrides/{oid}":            "plugin_override",
	"/api/v1/plugins/{id}":                       "plugin",
	"/api/v1/priority-classes/{name}":            "priority_class",
	"/api/v1/providers/{id}":                     "provider",
	"/api/v1/pull/credentials/{id}":              "pull_credential",
	"/api/v1/pull/proxies/{id}":                  "pull_proxy",
	"/api/v1/pull/source-rules/{id}":             "pull_source_rule",
	"/api/v1/pull/sync-groups/{id}":              "sync_group",
	"/api/v1/settings/{key}":                     "setting",
	"/api/v1/slurm/clusters/{uuid}":              "slurm_cluster",
	"/api/v1/storages/{id}":                      "storage",
	"/api/v1/tenants/{id}":                       "tenant",
	"/api/v1/terminal/sessions/{id}":             "terminal_session",
	"/api/v1/users/{id}":                         "user",
	"/api/v1/ssh-keys/{id}":                      "ssh_key",
	"/api/v1/compute-containers/{id}":            "compute_container",
	"/api/v1/compute-container-images/{id}":      "compute_container_image",
	"/api/v1/compute-container-volumes/{id}":     "compute_container_volume",
	"/api/v1/compute-container-shared-dirs/{id}": "compute_container_shared_dir",
}

// auditRouteObject is the kind of the object in the path of a route, and the
// parameter that has its id.
func auditRouteObject(pattern string) (kind, param string, ok bool) {
	for at := strings.LastIndex(pattern, "}"); at >= 0; at = strings.LastIndex(pattern[:at], "}") {
		named := pattern[:at+1]
		if kind, ok := auditRouteObjects[named]; ok {
			return kind, named[strings.LastIndex(named, "{")+1 : at], true
		}
	}
	return "", "", false
}

// requestedObject is the object r names in its path, none when the route has
// none or the path holds something else in its place.
func requestedObject(r *http.Request, pattern string) store.AuditObject {
	kind, param, ok := auditRouteObject(pattern)
	if !ok {
		return store.AuditObject{}
	}
	obj, _ := store.RequestedAuditObject(kind, chi.URLParam(r, param))
	return obj
}
