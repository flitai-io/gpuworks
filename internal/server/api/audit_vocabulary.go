package api

import (
	"net/http"
	"slices"
	"strings"
)

// auditRouteExtraKinds lists object kinds a route's success event names when
// its path carries no parameter for that kind.
var auditRouteExtraKinds = map[string][]string{
	"PUT /api/v1/access-address":             {"setting"},
	"DELETE /api/v1/access-address":          {"setting"},
	"POST /api/v1/access-address/check":      {"setting"},
	"POST /api/v1/access-address/retry":      {"node"},
	"PATCH /api/v1/branding":                 {"setting"},
	"PUT /api/v1/data-retention":             {"setting"},
	"PUT /api/v1/mcp/settings":               {"setting"},
	"PATCH /api/v1/security/settings":        {"setting"},
	"PUT /api/v1/server/listen":              {"setting"},
	"PUT /api/v1/server/outbound-policy":     {"setting"},
	"PUT /api/v1/server/template-repository": {"setting"},
	"PUT /api/v1/ssh-key":                    {"platform_ssh_key"},
	"POST /api/v1/ssh-key/rotate":            {"platform_ssh_key"},
	"PUT /api/v1/telemetry/export":           {"setting"},
	"POST /api/v1/telemetry/export/test":     {"setting"},
	"PUT /api/v1/updates/auto-check":         {"setting"},
	"PUT /api/v1/updates/channel":            {"setting"},
	"PUT /api/v1/usage-report/enabled":       {"setting"},
	"POST /api/v1/plugins/install":           {"plugin"},
}

// AuditRouteActions are the actions of the core routes that leave audit events,
// each with the kinds of the objects its routes are about, sorted. It is read
// from the route tables, so a new route is in it without another list.
func AuditRouteActions() map[string][]string {
	out := map[string][]string{}
	addKind := func(action, kind string) {
		kinds := out[action]
		if kind != "" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
			slices.Sort(kinds)
		}
		out[action] = kinds
	}
	add := func(route, action string) {
		method, pattern, _ := strings.Cut(route, " ")
		if !auditsOutcome(method, pattern) {
			return
		}
		addKind(action, auditVocabularyKind(method, pattern))
		for _, kind := range auditRouteExtraKinds[route] {
			addKind(action, kind)
		}
	}
	for route, act := range coreRouteActions {
		if auditRouteNames[route] != "" {
			continue
		}
		add(route, act.Name())
	}
	for route, name := range auditRouteNames {
		add(route, name)
	}
	return out
}

// auditVocabularyKind is the kind of the object the events of a route can name:
// the one in its path, or the one a POST to the collection creates, whose
// success names it though its path cannot.
func auditVocabularyKind(method, pattern string) string {
	if kind, _, ok := auditRouteObject(pattern); ok {
		return kind
	}
	if method == http.MethodPost {
		for object, kind := range auditRouteObjects {
			if object[:strings.LastIndex(object, "/")] == pattern {
				return kind
			}
		}
	}
	return ""
}
