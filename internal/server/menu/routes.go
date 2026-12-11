package menu

import (
	"net/url"
	"strings"
)

// ConsolePages are the console's page routes, in react-router's syntax
// (":param" is one segment, a trailing "?" makes it optional, "*" is the
// rest). An internal target must open one of them, or the page of an
// installed extension's entry. TestConsolePagesMatchTheConsoleRoutes keeps
// this list equal to the routes in ui/src/App.tsx.
var ConsolePages = []string{
	"/dashboard",
	"/monitor", "/monitor/d/:id",
	"/analytics/:tab?",
	"/tasks", "/tasks/job-runs/:id",
	"/nodes", "/nodes/:uuid/terminal",
	"/gpus",
	"/providers", "/zstack", "/kubernetes",
	"/models", "/ai-store/ai-model",
	"/inference-templates", "/inference-templates/*",
	"/images",
	"/storage", "/storage/:id",
	"/networks", "/networks/guide", "/networks/:id",
	"/deploy", "/deployments",
	"/scheduling",
	"/batches",
	"/playground/*",
	"/evaluations", "/evaluations/compare", "/evaluations/:id",
	"/apps", "/apps/catalog", "/apps/instances", "/apps/instances/:id", "/apps/open/:name", "/apps/open/:name/:page",
	"/apikeys",
	"/logs",
	"/settings",
	"/tenants",
}

// maxPathLen bounds an internal target, query and fragment included.
const maxPathLen = 512

// KnownPath reports whether p, a console path with an optional query or
// fragment, opens one of the console's pages or one of extra (the paths of
// installed extensions' entries, matched exactly or as a prefix of a
// sub-page).
func KnownPath(p string, extra []string) bool {
	if len(p) > maxPathLen || !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") {
		return false
	}
	u, err := url.Parse(p)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Opaque != "" {
		return false
	}
	pathname := u.Path
	if pathname != "/" && strings.HasSuffix(pathname, "/") {
		pathname = strings.TrimSuffix(pathname, "/")
	}
	for _, route := range ConsolePages {
		if routeMatches(route, pathname) {
			return true
		}
	}
	for _, route := range extra {
		if route != "" && (pathname == route || strings.HasPrefix(pathname, strings.TrimSuffix(route, "/")+"/")) {
			return true
		}
	}
	return false
}

func routeMatches(route, pathname string) bool {
	want := strings.Split(strings.TrimPrefix(route, "/"), "/")
	got := strings.Split(strings.TrimPrefix(pathname, "/"), "/")
	for i, seg := range want {
		switch {
		case seg == "*":
			return true
		case strings.HasPrefix(seg, ":") && strings.HasSuffix(seg, "?"):
			if i >= len(got) {
				return i == len(want)-1
			}
			if got[i] == "" {
				return false
			}
		case i >= len(got):
			return false
		case strings.HasPrefix(seg, ":"):
			if got[i] == "" {
				return false
			}
		case seg != got[i]:
			return false
		}
	}
	return len(got) == len(want)
}
