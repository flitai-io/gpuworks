package pluginbridge

import (
	"net/http"
	"strings"

	"gpuworks.ai/gpuworks/pkg/extapi"
)

// AdminIframe is the frame and the exact routes to which it can send
// management requests. Parameterized routes require a separate contract.
type AdminIframe struct {
	Routes []AdminIframeRoute `json:"routes"`
}

type AdminIframeRoute struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

func adminIframe(m *extapi.Manifest) *AdminIframe {
	if m.Requires[extapi.CapAdminIframe] == 0 && m.Uses[extapi.CapAdminIframe] == 0 {
		return nil
	}
	frame := &AdminIframe{Routes: []AdminIframeRoute{}}
	hasEntry := false
	for _, route := range m.Routes {
		if route.Access != extapi.RouteAdminSession {
			continue
		}
		if route.Pattern == extapi.AdminIframePath {
			hasEntry = hasEntry || route.Method == http.MethodGet && route.HTML
			continue
		}
		if !route.HTML && !route.Stream && !route.WebSocket && !strings.Contains(route.Pattern, "{") {
			frame.Routes = append(frame.Routes, AdminIframeRoute{Method: route.Method, Path: route.Pattern})
		}
	}
	if !hasEntry {
		return nil
	}
	return frame
}
