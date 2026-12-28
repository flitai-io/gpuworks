package auditaccess

import (
	"maps"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auditlog"
	"gpuworks.ai/gpuworks/internal/server/auth"
)

// The object kinds of the events no core route records.
const (
	kindAccount           = "user"
	kindEvent             = "audit_event"
	kindIdentitySource    = "identity_source"
	kindSetting           = "setting"
	kindCluster           = "cluster"
	kindClusterInvitation = "cluster_invitation"
	kindClusterMember     = "cluster_member"
)

// Vocabulary is what a core audit event can say. routes are the actions of the
// routes that record events, each with the object kinds of its routes, and kinds
// every object kind there is. The actions recorded without such a route are
// added: signing in, what people do to their own account, and what happens to
// the record itself.
func Vocabulary(routes map[string][]string, kinds []string) dto.AuditVocabulary {
	of := maps.Clone(routes)
	for _, name := range auth.AuditOnlyActions() {
		if strings.HasPrefix(name, "auth.") {
			of[name] = []string{kindAccount}
		}
	}
	of[auth.AuditSignIn] = []string{kindIdentitySource, kindAccount}
	of[auth.AuditUserRename] = []string{kindAccount}
	of[auditlog.ActionTrim] = []string{kindEvent}
	of[auditlog.ActionTrimSize] = []string{kindEvent}
	of[auditlog.ActionRetentionSet] = []string{kindSetting}
	of[auditlog.ActionRestore] = []string{kindEvent}
	of[auth.ActionAuditRead.Name()] = []string{}
	of[auth.ActionAuditVerify.Name()] = []string{kindEvent}
	// Cluster enrollment and inter-member routes live on separate routers and
	// record server.configure against cluster objects.
	serverCfg := append([]string(nil), of[auth.ActionServerConfigure.Name()]...)
	for _, k := range []string{kindCluster, kindClusterInvitation, kindClusterMember} {
		if !slices.Contains(serverCfg, k) {
			serverCfg = append(serverCfg, k)
		}
	}
	slices.Sort(serverCfg)
	of[auth.ActionServerConfigure.Name()] = serverCfg

	out := dto.AuditVocabulary{
		Actions: make([]dto.AuditAction, 0, len(of)), ObjectKinds: kinds, Results: auditlog.Results(), ActorKinds: auditlog.ActorKinds(),
	}
	for _, name := range slices.Sorted(maps.Keys(of)) {
		out.Actions = append(out.Actions, dto.AuditAction{Name: name, ObjectKinds: append([]string{}, of[name]...)})
	}
	return out
}

// StorageInfo is whether the server keeps audit events, and what their storage
// can do beyond keeping and reading them.
type StorageInfo struct {
	Kept bool
	auditlog.Capabilities
}
