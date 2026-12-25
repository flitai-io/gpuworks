package store

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/auth"
)

// AuditObject is what an audit event is about: its kind, its stable id and its
// name at the time. Only the constructors below make one. The zero value is an
// event without an object, filed in the caller's tenant.
type AuditObject struct {
	kind, id, name string
	tenant         TenantID // of an object that is tenant data
	// withCaller files the event of a platform object in the caller's tenant.
	withCaller bool
	// requested is an object a refused or failed request named. Nobody looked
	// it up, so its event is in the caller's tenant whoever it belongs to.
	requested bool
	// module marks an object of a compiled module, whose kind carries the
	// module's own prefix (not in auditObjectOwners) and whose tenant was
	// chosen by the module (or caller when 0).
	module bool
}

// The object kinds of the core's audit events, a closed set. A kind says whose
// data the object is, as the Ownership comment of its entity does.
const (
	auditObjectUser          = "user"
	auditObjectPlatformToken = "platform_token"
	auditObjectAPIKey        = "api_key"
	auditObjectDeployment    = "deployment"

	auditObjectNode           = "node"
	auditObjectModel          = "model"
	auditObjectSetting        = "setting"
	auditObjectPriorityClass  = "priority_class"
	auditObjectTenant         = "tenant"
	auditObjectIdentitySource = "identity_source"
	auditObjectNetwork        = "network"
	auditObjectProvider       = "provider"
	auditObjectPullCredential = "pull_credential"
	auditObjectPullProxy      = "pull_proxy"
	auditObjectPullSourceRule = "pull_source_rule"
	auditObjectSyncGroup      = "sync_group"
	auditObjectStorage        = "storage"
	// auditObjectEvent is an audit event itself. The events about the record
	// belong to the platform, whoever's event is named.
	auditObjectEvent = "audit_event"
)

type auditOwner uint8

const (
	auditOwnerTenant auditOwner = iota + 1
	auditOwnerPlatform
)

var auditObjectOwners = map[string]auditOwner{
	auditObjectUser:           auditOwnerTenant,
	auditObjectPlatformToken:  auditOwnerTenant,
	auditObjectAPIKey:         auditOwnerTenant,
	auditObjectDeployment:     auditOwnerTenant,
	auditObjectNode:           auditOwnerPlatform,
	auditObjectModel:          auditOwnerPlatform,
	auditObjectSetting:        auditOwnerPlatform,
	auditObjectPriorityClass:  auditOwnerPlatform,
	auditObjectTenant:         auditOwnerPlatform,
	auditObjectIdentitySource: auditOwnerTenant,
	auditObjectNetwork:        auditOwnerPlatform,
	auditObjectProvider:       auditOwnerPlatform,
	auditObjectPullCredential: auditOwnerPlatform,
	auditObjectPullProxy:      auditOwnerPlatform,
	auditObjectPullSourceRule: auditOwnerPlatform,
	auditObjectSyncGroup:      auditOwnerPlatform,
	auditObjectStorage:        auditOwnerPlatform,
	auditObjectEvent:          auditOwnerPlatform,
}

// AuditObjectKinds lists the object kinds of the core's audit events, sorted.
func AuditObjectKinds() []string { return slices.Sorted(maps.Keys(auditObjectOwners)) }

// filedIn is the tenant whose record o's event is in: the object's own, the
// default tenant for platform data, or caller for an event without an object
// (ADR 0104 decision 1).
func (o AuditObject) filedIn(caller TenantID) (TenantID, error) {
	if o == (AuditObject{}) || o.requested {
		return caller, nil
	}
	if o.module {
		if o.kind != "" && o.id == "" {
			return 0, fmt.Errorf("an object of kind %s has no id", o.kind)
		}
		if o.tenant != 0 {
			return o.tenant, nil
		}
		return caller, nil
	}
	switch owner := auditObjectOwners[o.kind]; {
	case owner == 0:
		return 0, fmt.Errorf("unknown object kind %q", o.kind)
	case o.id == "":
		return 0, fmt.Errorf("an object of kind %s has no id", o.kind)
	case owner == auditOwnerTenant && o.tenant == 0:
		return 0, fmt.Errorf("%s %s names no tenant", o.kind, o.id)
	case owner == auditOwnerTenant:
		return o.tenant, nil
	case o.tenant != 0:
		return 0, fmt.Errorf("%s %s is platform data, but names a tenant", o.kind, o.id)
	case o.withCaller && caller == 0:
		return 0, errors.New("the caller names no tenant")
	case o.withCaller:
		return caller, nil
	}
	return DefaultTenantID, nil
}

// auditID is a row's id as an object id; none for a row that has no id yet.
func auditID[T ~uint](id T) string {
	if id == 0 {
		return ""
	}
	return strconv.FormatUint(uint64(id), 10)
}

// UserAuditObject is an account, named by its username.
func UserAuditObject(u *User) AuditObject {
	return AuditObject{kind: auditObjectUser, id: auditID(u.ID), name: u.Username, tenant: u.TenantID}
}

// PlatformTokenAuditObject is a platform token, never its secret or hash.
func PlatformTokenAuditObject(t *PlatformToken) AuditObject {
	return AuditObject{kind: auditObjectPlatformToken, id: auditID(t.ID), name: t.Name, tenant: t.TenantID}
}

// APIKeyAuditObject is a gateway key by its prefix, never its secret or hash.
func APIKeyAuditObject(k *APIKey) AuditObject {
	return AuditObject{kind: auditObjectAPIKey, id: k.Prefix, name: k.Name, tenant: k.TenantID}
}

// DeploymentAuditObject is a deployment.
func DeploymentAuditObject(d *Deployment) AuditObject {
	return AuditObject{kind: auditObjectDeployment, id: auditID(d.ID), name: d.Name, tenant: d.TenantID}
}

// NodeAuditObject is a node by its UUID, named by its hostname until it has a
// name.
func NodeAuditObject(n *Node) AuditObject {
	name := n.Name
	if name == "" {
		name = n.Hostname
	}
	return AuditObject{kind: auditObjectNode, id: n.UUID, name: name}
}

// ModelAuditObject is a model of the platform's catalog.
func ModelAuditObject(m *Model) AuditObject {
	return AuditObject{kind: auditObjectModel, id: auditID(m.ID), name: m.Name}
}

// RegisteredModelAuditObject is a model that creating a deployment from a
// template added to the catalog. It is the one platform object whose event is
// in the caller's tenant, beside the deployment's, so that the tenant sees
// what its deployment added (ADR 0104 decision 2).
func RegisteredModelAuditObject(m *Model) AuditObject {
	o := ModelAuditObject(m)
	o.withCaller = true
	return o
}

// SettingAuditObject is a setting by its key, never its value.
func SettingAuditObject(key SettingKey) AuditObject {
	return AuditObject{kind: auditObjectSetting, id: string(key), name: string(key)}
}

// PriorityClassAuditObject is a request priority class by its name, which
// never changes.
func PriorityClassAuditObject(name string) AuditObject {
	return AuditObject{kind: auditObjectPriorityClass, id: name, name: name}
}

// TenantAuditObject is a tenant, named by its slug, which never changes.
func TenantAuditObject(t *Tenant) AuditObject {
	return AuditObject{kind: auditObjectTenant, id: auditID(t.ID), name: t.Slug}
}

// IdentitySourceAuditObject is an external identity source, filed in the
// tenant the source signs in to (or the default tenant when unknown).
func IdentitySourceAuditObject(source string, in TenantID) AuditObject {
	return AuditObject{kind: auditObjectIdentitySource, id: source, name: source, tenant: in}
}

// NetworkAuditObject is a declared network by its id and name.
func NetworkAuditObject(n *Network) AuditObject {
	return AuditObject{kind: auditObjectNetwork, id: auditID(n.ID), name: n.Name}
}

// ManagementNetworkAuditObject is the built-in management network (id 0).
func ManagementNetworkAuditObject() AuditObject {
	return AuditObject{kind: auditObjectNetwork, id: "0", name: "management"}
}

// ProviderAuditObject is a cloud account by its id and label, never its
// credentials.
func ProviderAuditObject(p *Provider) AuditObject {
	return AuditObject{kind: auditObjectProvider, id: auditID(p.ID), name: p.Name}
}

// PullCredentialAuditObject is a source credential by its id and host, never
// its username or secret.
func PullCredentialAuditObject(c *SourceCredential) AuditObject {
	return AuditObject{kind: auditObjectPullCredential, id: auditID(c.ID), name: c.Host}
}

// PullProxyAuditObject is a pull proxy entry by its id and credential-free
// proxy address, never its username, password or note.
func PullProxyAuditObject(p *PullProxy) AuditObject {
	return AuditObject{kind: auditObjectPullProxy, id: auditID(p.ID), name: pullProxyAuditName(p)}
}

func pullProxyAuditName(p *PullProxy) string {
	raw := strings.TrimSpace(p.HTTPProxy)
	if raw == "" {
		raw = strings.TrimSpace(p.HTTPSProxy)
	}
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// PullSourceRuleAuditObject is a pull source rule by its id and match pattern,
// never its free-text note.
func PullSourceRuleAuditObject(r *PullSourceRule) AuditObject {
	return AuditObject{kind: auditObjectPullSourceRule, id: auditID(r.ID), name: r.Match}
}

// SyncGroupAuditObject is a sync group by its id and name.
func SyncGroupAuditObject(g *SyncGroup) AuditObject {
	return AuditObject{kind: auditObjectSyncGroup, id: auditID(g.ID), name: g.Name}
}

// StorageAuditObject is a storage by its id and name, never its mount options
// or file paths.
func StorageAuditObject(s *Storage) AuditObject {
	return AuditObject{kind: auditObjectStorage, id: auditID(s.ID), name: s.Name}
}

// auditNodeID is a node's UUID as auth.NewUUID makes it.
var auditNodeID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// RequestedAuditObject is the object a refused or failed request named in its
// path, by kind and id. It may not exist or belong to another tenant: nothing
// is looked up, and the event is filed in the caller's tenant, so that nobody
// can write into another tenant's record by naming its objects. It reports
// false for an id that is not of the kind's form, which is then not recorded:
// what stands in its place may be a secret, such as a whole API key.
func RequestedAuditObject(kind, id string) (AuditObject, bool) {
	valid := false
	switch kind {
	case auditObjectUser, auditObjectPlatformToken, auditObjectDeployment, auditObjectModel, auditObjectTenant,
		auditObjectProvider, auditObjectPullCredential, auditObjectPullProxy, auditObjectPullSourceRule, auditObjectSyncGroup, auditObjectStorage:
		n, err := strconv.ParseUint(id, 10, 64)
		valid = err == nil && n != 0 && strconv.FormatUint(n, 10) == id // no "007", no "+7"
	case auditObjectNetwork:
		if id == "0" {
			valid = true
		} else {
			n, err := strconv.ParseUint(id, 10, 64)
			valid = err == nil && n != 0 && strconv.FormatUint(n, 10) == id
		}
	case auditObjectNode:
		valid = auditNodeID.MatchString(id)
	case auditObjectAPIKey:
		valid = len(id) == auth.APIKeyPrefixLen && strings.HasPrefix(id, "gw-")
	case auditObjectSetting:
		valid = knownSettingKey(SettingKey(id))
	case auditObjectPriorityClass:
		valid = ValidPriorityClassName(id)
	}
	if !valid {
		return AuditObject{}, false
	}
	return AuditObject{kind: kind, id: id, requested: true}, true
}
