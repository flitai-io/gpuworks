package api

import (
	"net/http"
	"slices"
	"strings"
)

// auditRouteExtraKinds lists object kinds a route's success event names when
// its path carries no parameter for that kind (or names a parent resource for
// refusals).
var auditRouteExtraKinds = map[string][]string{
	"POST /api/v1/community/copies/{id}/clone":            {"inference_template"},
	"POST /api/v1/community/imports":                      {"community_copy", "community_stage"},
	"POST /api/v1/images/import":                          {"image", "setting"},
	"POST /api/v1/images/sync":                            {"setting"},
	"PATCH /api/v1/images/{id}":                           {"image_series"},
	"POST /api/v1/inference-templates/channels/{channel}": {"inference_template"},
	"POST /api/v1/inference-templates/clone":              {"inference_template"},
	"POST /api/v1/inference-templates/import":             {"inference_template"},
	"DELETE /api/v1/inference-templates":                  {"inference_template"},
	"DELETE /api/v1/inference-templates/spec":             {"inference_template"},
	"POST /api/v1/models/local/preview":                   {"node"},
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
