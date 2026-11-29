// Package adminroutes defines the management actions that the packager signs
// and the running plugin checks against each request's principal.
package adminroutes

import "gpuworks.ai/gpuworks/pkg/extapi"

func For(id string) []extapi.RouteDecl {
	return []extapi.RouteDecl{
		{Method: "GET", Pattern: "/config", Action: id + ".read_config", Access: extapi.RouteAdminSession, Ungated: true},
		{Method: "GET", Pattern: "/overview", Action: id + ".read_overview", Access: extapi.RouteAdminSession, Ungated: true},
		{Method: "GET", Pattern: "/portal", Action: id + ".read_portal", Access: extapi.RouteAdminSession, Ungated: true},
		{Method: "GET", Pattern: "/ui", Action: id + ".read_ui", Access: extapi.RouteAdminSession, Ungated: true, HTML: true},
		{Method: "POST", Pattern: "/accounts", Action: id + ".create_account", Access: extapi.RouteAdminSession, Ungated: true},
		{Method: "PUT", Pattern: "/config", Action: id + ".write_config", Access: extapi.RouteAdminSession, Ungated: true},
	}
}
