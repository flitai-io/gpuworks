package api

import (
	"slices"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/menu"
)

// menuEntryMainRoutes are the routes each built-in menu entry's page reads
// for its main view, as the console's client calls them. Main means the call
// the page cannot render without, not every call it makes (the monitor's
// distributions and the analytics' retention read are side panels the page
// does without).
var menuEntryMainRoutes = map[string][]string{
	"/dashboard": {"/api/v1/dashboard/summary"}, "/monitor": {"/api/v1/monitor/overview"}, "/scheduling": {"/api/v1/scheduling/overview"},
	"/analytics": {"/api/v1/analytics/usage"}, "/providers": {"/api/v1/providers"}, "/nodes": {"/api/v1/nodes"}, "/gpus": {"/api/v1/gpus"},
	"/storage": {"/api/v1/storages"}, "/networks": {"/api/v1/networks"}, "/models": {"/api/v1/models"},
	"/inference-templates": {"/api/v1/inference-templates"}, "/images": {"/api/v1/images"}, "/deployments": {"/api/v1/deployments"},
	"/batches": {"/api/v1/batches"}, "/playground/chat": {"/api/v1/playground/models"}, "/evaluations": {"/api/v1/benchmarks"},
	"/apikeys": {"/api/v1/apikeys", "/api/v1/platform-tokens"}, "/logs": {"/api/v1/logs/search"}, "/settings": {"/api/v1/settings"},
	"/tenants": {"/api/v1/tenants"},
	"/tasks":   {"/api/v1/tasks"}, "/apps/catalog": {"/api/v1/app-catalog"}, "/apps/instances": {"/api/v1/app-instances"},
}

// Each built-in menu entry names exactly the actions of the routes its page's
// main view reads (Reads, plus Action for an entry that exists for one), as
// the route action table declares them, so the menu leaves out an entry
// exactly when its page would answer ACTION_NOT_ALLOWED or
// ADMINISTRATOR_REQUIRED.
func TestBuiltinEntriesNameTheActionsTheirPagesRead(t *testing.T) {
	items := menu.Builtin().Items
	var paths []string
	for _, it := range items {
		paths = append(paths, it.Target.Path)
	}
	want := make([]string, 0, len(menuEntryMainRoutes))
	for p := range menuEntryMainRoutes {
		want = append(want, p)
	}
	slices.Sort(paths)
	slices.Sort(want)
	if !slices.Equal(paths, want) {
		t.Fatalf("built-in entries %v, main routes listed for %v", paths, want)
	}
	for _, it := range items {
		var routeActions []string
		for _, route := range menuEntryMainRoutes[it.Target.Path] {
			act, ok := coreRouteActions["GET "+route]
			if !ok {
				t.Fatalf("%s: GET %s is not in the route action table", it.ID, route)
			}
			if !slices.Contains(routeActions, act.Name()) {
				routeActions = append(routeActions, act.Name())
			}
		}
		named := append([]string(nil), it.Reads...)
		if it.Action != "" {
			named = append(named, it.Action)
		}
		slices.Sort(named)
		slices.Sort(routeActions)
		if !slices.Equal(named, routeActions) {
			t.Errorf("%s names %s, its page reads with %s", it.ID, strings.Join(named, ", "), strings.Join(routeActions, ", "))
		}
	}
}
