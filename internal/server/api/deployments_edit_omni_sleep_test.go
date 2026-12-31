package api

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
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
				reads := countWholeNodeReads(t, r.st)
				for _, dryRun := range []bool{true, false} {
					path := fmt.Sprintf("/api/v1/deployments/%d", dep.ID)
					if dryRun {
						path += "?dry_run=1"
					}
					rec := r.do(r.session, http.MethodPut, path, jsonOf(t, request))
					if n := reads.Swap(0); n != 0 {
						t.Errorf("edit (dry run %v) read the whole fleet %d times", dryRun, n)
					}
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

// The generated manual script starts a different engine command for each
// rank class. Editing its branches must enforce the same restriction as
// adding the sleep flag in engine mode.
func TestEditOmniSleepInManualCommandDraft(t *testing.T) {
	for _, tc := range []struct {
		name string
		body func(*autoRig, string, string) string
	}{
		{"multi-node", (*autoRig).pinnedMultiBody},
		{"PD", (*autoRig).pinnedPDBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAutoRig(t, 2)
			installEditOmniImage(t, r)
			body := editOmniBody(tc.body(r, "manual-omni", `,"extra_args":"--omni"`))
			preview := r.evaluateBody(t, body)
			script := preview.ManualCommandDraft
			if !preview.OK || strings.Count(script, "--omni") != 2 {
				t.Fatalf("expected two Omni branches, got errors %+v and script %q", preview.Errors, script)
			}
			dep := r.mustCreate(t, body)
			draft := r.draft(t, dep.ID)
			disabled := false
			draft.Deployment.PriorityScheduling = &disabled
			draft.Deployment.ContainerOverrides = map[string]any{
				"command_mode":                 "manual",
				"cmd_display":                  strings.ReplaceAll(script, "--omni", "--omni --enable-sleep-mode"),
				"command_includes_preparation": false,
			}
			r.checkManualOmniSleepRefusal(t, dep.ID, draft)
		})
	}
}

// No node matches the PD deployment's original pool after the labels change.
// The command must still be rejected even though a placement trial cannot
// reach launch resolution.
func TestEditOmniManualSleepWithEmptyPool(t *testing.T) {
	r := newAutoRig(t, 2)
	installEditOmniImage(t, r)
	for _, uuid := range []string{"au-1", "au-2"} {
		if _, err := r.st.SetNodeLabels(uuid, map[string]string{"pool": "inference"}); err != nil {
			t.Fatal(err)
		}
	}
	dep := r.mustCreate(t, editOmniBody(r.pdAutoBody("manual-pd", `{}`, `{}`, `,"node_requirements":{"pool":["inference"]}`)))
	for _, uuid := range []string{"au-1", "au-2"} {
		if _, err := r.st.SetNodeLabels(uuid, nil); err != nil {
			t.Fatal(err)
		}
	}
	draft := r.draft(t, dep.ID)
	draft.Deployment.ContainerOverrides = map[string]any{
		"command_mode": "manual",
		"cmd_display":  `exec vllm serve /model --omni --enable-sleep-mode --port ${GPUWORKS_API_PORT}`,
	}
	r.checkManualOmniSleepRefusal(t, dep.ID, draft)
}

func (r *autoRig) checkManualOmniSleepRefusal(t *testing.T, id uint, draft dto.DeploymentDraft) {
	t.Helper()
	before := r.storedDeployment(t, id)
	request := dto.DeploymentEditRequest{Deployment: draft.Deployment, BaseRevision: draft.Revision, Apply: "none"}
	path := fmt.Sprintf("/api/v1/deployments/%d", id)
	for _, suffix := range []string{"?dry_run=1", ""} {
		rec := r.do(r.session, http.MethodPut, path+suffix, jsonOf(t, request))
		code, _ := errorBody(t, rec.Body.String())
		if rec.Code != http.StatusBadRequest || code != messages.ErrorVLLMOmniGlobalSleep {
			t.Errorf("edit%s = %d %q, want Omni global-sleep refusal", suffix, rec.Code, code)
		}
		if after := r.storedDeployment(t, id); after.ContainerOverrides != before.ContainerOverrides {
			t.Errorf("edit%s persisted the refused manual command", suffix)
		}
	}
}

// Plain vLLM on the same image may sleep. Only an automatic single-node
// launch needs a pool fit check, once per edit.
func TestEditSleepChecksPoolOnlyForSingleNode(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  func(*autoRig) string
		reads int64
	}{
		{"single", func(r *autoRig) string { return r.singleBody("single", editOmniImage, "") }, 1},
		{"multi-node", func(r *autoRig) string { return r.multiBody("multi", "") }, 0},
		{"PD", func(r *autoRig) string { return r.pdAutoBody("pd", `{}`, `{}`, "") }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newAutoRig(t, 2)
			installEditOmniImage(t, r)
			dep := r.mustCreate(t, editOmniBody(tc.body(r)))
			draft := r.draft(t, dep.ID)
			draft.Deployment.Sleepable = true
			request := dto.DeploymentEditRequest{Deployment: draft.Deployment, BaseRevision: draft.Revision, Apply: "none"}
			path := fmt.Sprintf("/api/v1/deployments/%d", dep.ID)
			reads := countWholeNodeReads(t, r.st)
			for _, suffix := range []string{"?dry_run=1", ""} {
				rec := r.do(r.session, http.MethodPut, path+suffix, jsonOf(t, request))
				if rec.Code != http.StatusOK {
					t.Fatalf("edit%s = %d %s", suffix, rec.Code, rec.Body.String())
				}
				if n := reads.Swap(0); n != tc.reads {
					t.Errorf("edit%s read the whole fleet %d times, want %d", suffix, n, tc.reads)
				}
			}
		})
	}
}
