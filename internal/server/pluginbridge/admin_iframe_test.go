package pluginbridge

import (
	"reflect"
	"testing"

	"gpuworks.ai/gpuworks/pkg/extapi"
)

func TestAdminIframeAllowsOnlyDeclaredStaticSessionRoutes(t *testing.T) {
	manifest := &extapi.Manifest{
		Uses: map[string]int{extapi.CapAdminIframe: 1},
		Routes: []extapi.RouteDecl{
			{Method: "GET", Pattern: "/ui", Access: extapi.RouteAdminSession, HTML: true},
			{Method: "PUT", Pattern: "/config", Access: extapi.RouteAdminSession},
			{Method: "GET", Pattern: "/.well-known/status", Access: extapi.RouteAdminSession},
			{Method: "GET", Pattern: "/public", Access: extapi.RoutePublic},
			{Method: "GET", Pattern: "/events", Access: extapi.RouteAdminSession, Stream: true},
			{Method: "DELETE", Pattern: "/items/{id}", Access: extapi.RouteAdminSession},
		},
	}
	frame := adminIframe(manifest)
	if frame == nil || !reflect.DeepEqual(frame.Routes, []AdminIframeRoute{
		{Method: "PUT", Path: "/config"},
		{Method: "GET", Path: "/.well-known/status"},
	}) {
		t.Fatalf("frame = %+v", frame)
	}
	delete(manifest.Uses, extapi.CapAdminIframe)
	if adminIframe(manifest) != nil {
		t.Fatal("package did not opt in to the console frame")
	}
}
