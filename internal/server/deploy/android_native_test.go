package deploy

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestAndroidStoredLaunch(t *testing.T) {
	original := StoredLaunchConfig{Engine: proto.AndroidEngine, QuickParamsJSON: "{}"}
	out, changed, err := NormalizeStoredLaunchConfig(original)
	if err != nil || changed || out.QuickParamsJSON != "{}" {
		t.Fatalf("cannot reopen native deployment: %+v %v", out, err)
	}
	for _, bad := range []StoredLaunchConfig{
		{Engine: proto.AndroidEngine, QuickParamsJSON: `{"max_model_len":1024}`},
		{Engine: proto.AndroidEngine, ExtraArgsText: "--trust-remote-code"},
		{Engine: proto.AndroidEngine, TemplateArgs: []string{"--port", "9000"}},
		{Engine: "missing-engine"},
	} {
		if _, _, err := NormalizeStoredLaunchConfig(bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
