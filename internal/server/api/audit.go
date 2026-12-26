package api

import (
	"context"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// audit is who makes the management request r, for the store to record with
// the write (ADR 0104 decision 2): the identity managementAuth resolved, the
// action of r's route, and the request id, addresses and credential reference
// the access log has. A request an agent sent for the user names the agent and
// has the id and addresses of the request the agent serves.
func (a *apiHandlers) audit(r *http.Request) store.Audit {
	id, _ := r.Context().Value(identityKey{}).(identity)
	return auditOf(r, id, a.requestOrigin(r), routeActionName(r))
}

// appendAudit records an after-effect OK audit event for r (logged and
// counted by the store on failure).
func (a *apiHandlers) appendAudit(r *http.Request, obj store.AuditObject) {
	if a.d.Store == nil {
		return
	}
	_ = a.d.Store.AppendAudit(r.Context(), a.audit(r), obj, store.AuditResultOK, "")
}

// enrollmentAudit is audit for the administrator routes of the enrollment
// listener, which all take act and only a login session (enrollmentAction).
func enrollmentAudit(proxies *auth.ProxyTrust, act auth.Action) func(*http.Request) store.Audit {
	return func(r *http.Request) store.Audit {
		claims, _ := r.Context().Value(enrollmentClaimsContextKey{}).(auth.Claims)
		return auditOf(r, identity{claims: claims}, originOf(proxies, r), act.Name())
	}
}

// clusterEnrollmentAudit is audit for POST /api/v1/cluster/enrollment/certificate,
// authenticated by a one-use invitation token rather than a user session.
func clusterEnrollmentAudit(proxies *auth.ProxyTrust, r *http.Request) store.Audit {
	origin := originOf(proxies, r)
	mark, _ := r.Context().Value(auditMarkKey{}).(*store.AuditMark)
	return store.Audit{
		Tenant: store.DefaultTenantID, ActorKind: store.AuditActorEnrollmentToken,
		Action: auth.ActionServerConfigure.Name(), RequestID: middleware.GetReqID(r.Context()),
		ClientAddr: origin.client, PeerAddr: origin.peer, Mark: mark,
	}
}

func auditOf(r *http.Request, id identity, origin requestOrigin, action string) store.Audit {
	kind := store.AuditActorSession
	if id.token != nil {
		kind = store.AuditActorPlatformToken
	}
	tenant := store.TenantID(id.claims.TenantID)
	if id.claims.InDefaultTenant() {
		tenant = store.DefaultTenantID // claims without a tenant are its
	}
	mark, _ := r.Context().Value(auditMarkKey{}).(*store.AuditMark)
	return store.Audit{
		Tenant: tenant, ActorKind: kind, ActorUserID: id.claims.UserID, ActorName: id.claims.Username,
		OnBehalfOf: origin.agent, Action: action, RequestID: middleware.GetReqID(r.Context()),
		ClientAddr: origin.client, PeerAddr: origin.peer, CredentialRef: id.credentialRef(),
		Mark: mark,
	}
}

// publicAudit is audit for a route of ext that anyone may call: nobody is
// signed in, so the extension acts by itself, in the default tenant.
func (a *apiHandlers) publicAudit(r *http.Request, ext *auditedExtension) store.Audit {
	origin := a.requestOrigin(r)
	mark, _ := r.Context().Value(auditMarkKey{}).(*store.AuditMark)
	return store.Audit{
		Tenant: store.DefaultTenantID, ActorKind: store.AuditActorExtension, ActorName: ext.name, Action: ext.action,
		RequestID: middleware.GetReqID(r.Context()), ClientAddr: origin.client, PeerAddr: origin.peer, Mark: mark,
	}
}

// enrollmentTokenAudit is audit for a node enrolling with a cluster's
// enrollment token (ADR 0104 revision, item 5). ActorName is filled once the
// token resolves to a cluster; the token itself is never recorded.
func (a *apiHandlers) enrollmentTokenAudit(r *http.Request, clusterName string) store.Audit {
	origin := a.requestOrigin(r)
	mark, _ := r.Context().Value(auditMarkKey{}).(*store.AuditMark)
	return store.Audit{
		Tenant: store.DefaultTenantID, ActorKind: store.AuditActorEnrollmentToken, ActorName: clusterName,
		Action: auth.ActionNodesEnroll.Name(), RequestID: middleware.GetReqID(r.Context()),
		ClientAddr: origin.client, PeerAddr: origin.peer, Mark: mark,
	}
}

// ModuleAudit builds the store.ModuleAudit for a compiled module's write from
// ctx (ADR 0104 decision 5). In a signed-in request the actor is the caller,
// with OnBehalfOf set to module unless an agent (assistant or mcp) already
// acts for the user; without a signed-in caller (a public route or a module's
// background goroutine) the actor is the module in the default tenant, still
// carrying the request's id, addresses and audit mark on a public route.
func ModuleAudit(ctx context.Context, module, action string) store.ModuleAudit {
	origin, _ := ctx.Value(requestOriginKey{}).(requestOrigin)
	mark, _ := ctx.Value(auditMarkKey{}).(*store.AuditMark)
	reqID := middleware.GetReqID(ctx)
	if id, ok := ctx.Value(identityKey{}).(identity); ok {
		kind := store.AuditActorSession
		if id.token != nil {
			kind = store.AuditActorPlatformToken
		}
		tenant := store.TenantID(id.claims.TenantID)
		if id.claims.InDefaultTenant() {
			tenant = store.DefaultTenantID
		}
		onBehalfOf := origin.agent
		if onBehalfOf == "" {
			onBehalfOf = module
		}
		return store.NewModuleAudit(module, store.Audit{
			Tenant: tenant, ActorKind: kind, ActorUserID: id.claims.UserID, ActorName: id.claims.Username,
			OnBehalfOf: onBehalfOf, Action: action, RequestID: reqID,
			ClientAddr: origin.client, PeerAddr: origin.peer, CredentialRef: id.credentialRef(),
			Mark: mark,
		})
	}
	return store.NewModuleAudit(module, store.Audit{
		Tenant: store.DefaultTenantID, ActorKind: store.AuditActorExtension, ActorName: module,
		Action: action, RequestID: reqID,
		ClientAddr: origin.client, PeerAddr: origin.peer, Mark: mark,
	})
}

// RequestAudit builds a core store.Audit from the signed-in caller in ctx for
// core actions invoked through app.Host (audit.retention_set, audit.verify,
// audit.read on export), carrying the request's id, addresses, credential
// reference and audit mark so the extension middleware does not add a second
// route-level ok event.
func RequestAudit(ctx context.Context, action string) store.Audit {
	origin, _ := ctx.Value(requestOriginKey{}).(requestOrigin)
	mark, _ := ctx.Value(auditMarkKey{}).(*store.AuditMark)
	reqID := middleware.GetReqID(ctx)
	if id, ok := ctx.Value(identityKey{}).(identity); ok {
		kind := store.AuditActorSession
		if id.token != nil {
			kind = store.AuditActorPlatformToken
		}
		tenant := store.TenantID(id.claims.TenantID)
		if id.claims.InDefaultTenant() {
			tenant = store.DefaultTenantID
		}
		return store.Audit{
			Tenant: tenant, ActorKind: kind, ActorUserID: id.claims.UserID, ActorName: id.claims.Username,
			OnBehalfOf: origin.agent, Action: action, RequestID: reqID,
			ClientAddr: origin.client, PeerAddr: origin.peer, CredentialRef: id.credentialRef(),
			Mark: mark,
		}
	}
	return store.Audit{
		Tenant: store.DefaultTenantID, Action: action, RequestID: reqID,
		ClientAddr: origin.client, PeerAddr: origin.peer, Mark: mark,
	}
}

// requestOrigin is where a request came from.
type requestOrigin struct {
	// agent is what sent it for the user (the store.AuditBy values), empty for
	// the user. The server sets it where the agent's requests are made; no
	// part of a request can.
	agent string
	// client is the address of the client, and peer that of the socket when it
	// is another one, as the access log has them.
	client, peer string
}

// requestOriginKey holds the requestOrigin of a request the server makes to
// itself for an agent, which has no address of its own.
type requestOriginKey struct{}

func (a *apiHandlers) requestOrigin(r *http.Request) requestOrigin {
	if o, ok := r.Context().Value(requestOriginKey{}).(requestOrigin); ok {
		return o
	}
	return originOf(a.sessionPolicy.Proxies, r)
}

// originOf is the origin of a request that arrived on a listener which trusts
// proxies to name the client.
func originOf(proxies *auth.ProxyTrust, r *http.Request) requestOrigin {
	o := requestOrigin{client: proxies.ClientAddr(r)}
	if peer := auth.PeerAddr(r); peer != o.client {
		o.peer = peer
	}
	return o
}

// asAgent is ctx for a request that agent makes to this server while it serves
// one that came from o. The request reports its writes on a mark of its own.
func (o requestOrigin) asAgent(ctx context.Context, agent string) context.Context {
	o.agent = agent
	return context.WithValue(context.WithValue(ctx, requestOriginKey{}, o), auditMarkKey{}, (*store.AuditMark)(nil))
}

// routeActionName is what the events of the core route r was routed to are
// named: its audit-only name (auditRouteNames) or else its action (ADR 0101);
// on an extension's route the action of its events (auditedExtension). It is
// empty for a route without any.
func routeActionName(r *http.Request) string {
	route := chi.RouteContext(r.Context())
	if route == nil {
		return ""
	}
	if name := auditRouteNames[r.Method+" "+route.RoutePattern()]; name != "" {
		return name
	}
	if act, ok := coreRouteAction(r.Method, route.RoutePattern()); ok {
		return act.Name()
	}
	if ext := auditedExtensionOf(r); ext != nil {
		return ext.action
	}
	return ""
}
