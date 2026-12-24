package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

const editOmniImage = "registry.example/omni:custom-tag"

func installEditOmniImage(t *testing.T, r *autoRig) {
	t.Helper()
	if _, err := r.st.UpsertImage(&store.Image{
		ImageRef: editOmniImage, Engine: "vllm", EngineVersion: "0.34.0",
		Framework: "cuda", FrameworkVersion: "13.0", Arch: "amd64",
		Source: "custom", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func editOmniBody(body string) string {
	body = strings.Replace(body, "vllm/vllm-openai:v0.25.1", editOmniImage, 1)
	return body
}

func TestEditingDistributedDeploymentToOmniSleepIsRefused(t *testing.T) {
	for _, shape := range []struct {
		name string
		body func(*autoRig) string
	}{
		{name: "multi-node", body: func(r *autoRig) string {
			return r.multiBody("omni-multi", `,"extra_args":"--omni"`)
		}},
		{name: "PD", body: func(r *autoRig) string {
			return r.pdAutoBody("omni-pd", `{}`, `{}`, `,"extra_args":"--omni"`)
		}},
	} {
		for _, globalFlag := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/global-flag=%v", shape.name, globalFlag), func(t *testing.T) {
				r := newAutoRig(t, 4)
				installEditOmniImage(t, r)
				dep := r.mustCreate(t, editOmniBody(shape.body(r)))
				draft := r.draft(t, dep.ID)
				edit := draft.Deployment
				if globalFlag {
					edit.ExtraArgs += " --enable-sleep-mode"
				} else {
					edit.Sleepable = true
				}
				request := dto.DeploymentEditRequest{Deployment: edit, BaseRevision: draft.Revision, Apply: "none"}
				for _, dryRun := range []bool{true, false} {
					path := fmt.Sprintf("/api/v1/deployments/%d", dep.ID)
					if dryRun {
						path += "?dry_run=1"
					}
					rec := r.do(r.session, http.MethodPut, path, jsonOf(t, request))
					if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"code":"VLLM_OMNI_GLOBAL_SLEEP_UNSUPPORTED"`) {
						t.Fatalf("edit (dry run %v) = %d %s, want Omni global-sleep refusal", dryRun, rec.Code, rec.Body.String())
					}
				}
				stored := r.storedDeployment(t, dep.ID)
				if stored.Sleepable || strings.Contains(stored.ExtraArgs, "--enable-sleep-mode") {
					t.Fatal("refused edit persisted global sleep")
				}
			})
		}
	}
}
