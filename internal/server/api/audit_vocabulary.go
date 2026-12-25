package api

import (
	"net/http"
	"slices"
	"strings"
)

// AuditRouteActions are the actions of the core routes that leave audit events,
// each with the kinds of the objects its routes are about, sorted. It is read
// from the route tables, so a new route is in it without another list.
func AuditRouteActions() map[string][]string {
	out := map[string][]string{}
	add := func(route, action string) {
		method, pattern, _ := strings.Cut(route, " ")
		if !auditsOutcome(method, pattern) {
			return
		}
		kinds := out[action]
		if kind := auditVocabularyKind(method, pattern); kind != "" && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
			slices.Sort(kinds)
		}
		out[action] = kinds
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
