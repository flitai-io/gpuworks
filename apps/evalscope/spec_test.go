// Package evalscope holds the EvalScope app's compose file to the platform's
// reader. The app itself is Python and TypeScript (studio_service/, studio/,
// patches/); this test is its only Go.
package evalscope

import (
	"reflect"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/apps/internal/apptest"
	"gpuworks.ai/gpuworks/internal/appspec"
)

// The compose file passes the platform's reader with no problem and keeps
// what the image and the studio service rely on: one resident service below
// a base path, the gateway, the sandbox, the two views and the data layout.
func TestComposeFile(t *testing.T) {
	spec := apptest.Load(t, ".")
	if spec.Name != "evalscope" || len(spec.Services) != 1 || len(spec.Jobs()) != 0 {
		t.Fatalf("spec = %+v", spec)
	}
	s := spec.Resident()
	if s.Image != "gpuworks/app-evalscope:1.14.0-r7" || !s.Gateway || s.Sandbox != appspec.SandboxDocker {
		t.Fatalf("service = %+v", s)
	}
	if s.Web == nil || s.Web.HealthPath != "/health" || !s.Web.BasePath {
		t.Fatalf("web = %+v", s.Web)
	}
	wantViews := []appspec.WebView{
		{Key: "studio", Path: "/studio/", Label: appspec.Text{EN: "Eval Studio", ZH: "Eval Studio"}},
		{Key: "classic", Path: "/dashboard", Label: appspec.Text{EN: "Classic", ZH: "经典"}},
	}
	if !reflect.DeepEqual(s.Web.Views, wantViews) {
		t.Fatalf("views = %+v", s.Web.Views)
	}
	if !slices.Equal(s.Command, []string{"evalscope", "service", "--host", "${GPUWORKS_WEB_HOST:-0.0.0.0}",
		"--port", "${GPUWORKS_WEB_PORT:-9000}", "--outputs", "/data/instance/outputs"}) {
		t.Fatalf("command = %v", s.Command)
	}
	env := map[string]string{}
	for _, e := range s.Environment {
		env[e.Name] = e.Value
	}
	// The studio service reads these two itself (evalscope_studio/entry.py);
	// the gateway reaches EvalScope's defaults under its own names.
	for name, want := range map[string]string{
		"GPUWORKS_BASE_PATH":        "${GPUWORKS_BASE_PATH:-/}",
		"GPUWORKS_IDENTITY_SECRET":  "${GPUWORKS_IDENTITY_SECRET:-}",
		"EVALSCOPE_DEFAULT_API_URL": "${GPUWORKS_GATEWAY_URL:-}",
		"EVALSCOPE_DEFAULT_API_KEY": "${GPUWORKS_GATEWAY_KEY:-}",
		"EVALSCOPE_OUTPUT_DIR":      "/data/instance/outputs",
		"EVALSCOPE_STUDIO_DIR":      "/data/app/studio",
		"MODELSCOPE_CACHE":          "/data/app/datasets",
	} {
		if env[name] != want {
			t.Errorf("environment %s = %q, want %q", name, env[name], want)
		}
	}
	if len(s.Volumes) != 5 || s.Volumes[2].Base != appspec.VarInstanceData || s.Volumes[2].Sub != "outputs" ||
		s.Volumes[2].Label == nil || s.Volumes[2].Label.EN != "Evaluation outputs and reports" {
		t.Fatalf("volumes = %+v", s.Volumes)
	}
	if spec.Data == nil || spec.Data.Prefer != appspec.DataPreferShared || !spec.Data.AllowLocal {
		t.Fatalf("data = %+v", spec.Data)
	}
	if !reflect.DeepEqual(s.IgnoredOnPlatform, []string{"services.evalscope.ports"}) {
		t.Fatalf("ignored = %v", s.IgnoredOnPlatform)
	}
}
