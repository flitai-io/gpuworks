package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func previewDeploymentRequest(t *testing.T, h *apiHandlers, req dto.DeployRequest) []string {
	t.Helper()
	rec := postJSON(t, h.evaluate, "/api/v1/evaluate", jsonStr(dto.EvaluateRequest{DeployRequest: req}), nil)
	var out dto.EvaluateResponse
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !out.OK {
		t.Fatalf("evaluate = %d %s", rec.Code, rec.Body.String())
	}
	return append(append([]string(nil), out.Entrypoint...), out.Argv...)
}

func storedPoolingTaskArgs(t *testing.T, h *apiHandlers, id uint) ([]string, string) {
	t.Helper()
	row, err := h.d.Store.GetDeployment(id)
	if err != nil {
		t.Fatal(err)
	}
	var selection deploy.CatalogSelection
	if err := json.Unmarshal([]byte(row.CatalogSelectionSnapshot), &selection); err != nil {
		t.Fatal(err)
	}
	return selection.TaskArgs, row.ExtraArgs
}

func TestRawPoolingDefaultsFollowImageAcrossDraftCloneAndEdit(t *testing.T) {
	h, modelID := engineArgsFixture(t)
	if _, err := h.d.Store.SetModelInferenceConfig(modelID, `[{"type":"openai.embeddings"}]`, ""); err != nil {
		t.Fatal(err)
	}
	const (
		imageNew = "vllm/vllm-openai:v0.30.0"
		imageOld = "vllm/vllm-openai:v0.9.0"
		userArgs = "--revision main"
	)
	created := createTemplateDeployment(t, h, map[string]any{
		"model_id": modelID, "name": "pooling-raw", "served_name": "pooling-raw",
		"node_uuid": "engine-args-node", "engine": "vllm", "image": imageNew, "extra_args": userArgs,
	})

	taskArgs, extra := storedPoolingTaskArgs(t, h, created.ID)
	if !reflect.DeepEqual(taskArgs, []string{"--runner", "pooling"}) {
		t.Fatalf("stored task defaults = %v, want the generated runner", taskArgs)
	}
	args, err := deploy.ParseArgsText(extra)
	if err != nil {
		t.Fatal(err)
	}
	if value, _ := flagValue(args, "--runner"); value != "pooling" {
		t.Fatalf("created launch lost its task default: %v", args)
	}

	draft, _ := getDraft(t, h, created.ID)
	if draft.Deployment.ExtraArgs != userArgs {
		t.Fatalf("draft extra_args = %q, want only user input %q", draft.Deployment.ExtraArgs, userArgs)
	}

	// Clone through the draft and switch engines: SGLang has no runner flag.
	sglang := draft.Deployment
	sglang.Name, sglang.ServedName = "pooling-sglang", "pooling-sglang"
	sglang.Engine, sglang.Image = "sglang", "lmsysorg/sglang:v0.5.21"
	sglang.QuickParams = map[string]any{"max_model_len": 4096}
	sglangArgv := previewDeploymentRequest(t, h, sglang)
	if _, ok := flagValue(sglangArgv, "--runner"); ok {
		t.Fatalf("SGLang preview inherited the vLLM task flag: %v", sglangArgv)
	}
	copied := createTemplateDeployment(t, h, decodeMap(t, []byte(jsonStr(sglang))))
	copiedTaskArgs, copiedExtra := storedPoolingTaskArgs(t, h, copied.ID)
	if len(copiedTaskArgs) != 0 {
		t.Fatalf("SGLang clone recorded task defaults: %v", copiedTaskArgs)
	}
	copiedArgs, _ := deploy.ParseArgsText(copiedExtra)
	if _, ok := flagValue(copiedArgs, "--runner"); ok {
		t.Fatalf("SGLang clone kept --runner: %v", copiedArgs)
	}
	copiedDraft, _ := getDraft(t, h, copied.ID)
	if copiedDraft.Deployment.ExtraArgs != userArgs {
		t.Fatalf("SGLang cloned draft extra_args = %q, want %q", copiedDraft.Deployment.ExtraArgs, userArgs)
	}
	sglangDraft, _ := getDraft(t, h, copied.ID)
	upgrade := sglangDraft.Deployment
	upgrade.Name, upgrade.ServedName = "pooling-sglang-vllm", "pooling-sglang-vllm"
	upgrade.Engine, upgrade.Image = "vllm", imageNew
	upgradeArgv := previewDeploymentRequest(t, h, upgrade)
	if value, _ := flagValue(upgradeArgv, "--runner"); value != "pooling" {
		t.Fatalf("vLLM preview after SGLang = %v, want --runner pooling", upgradeArgv)
	}

	// The same draft for the old vLLM image gets that image's task flag.
	older := draft.Deployment
	older.Name, older.ServedName = "pooling-old", "pooling-old"
	older.Image = imageOld
	older.QuickParams = map[string]any{"max_model_len": 4096}
	olderArgv := previewDeploymentRequest(t, h, older)
	if value, _ := flagValue(olderArgv, "--task"); value != "embed" || countFlag(olderArgv, "--runner") != 0 {
		t.Fatalf("vLLM 0.9.0 preview = %v, want --task embed and no --runner", olderArgv)
	}
	olderCopy := createTemplateDeployment(t, h, decodeMap(t, []byte(jsonStr(older))))
	olderTaskArgs, olderExtra := storedPoolingTaskArgs(t, h, olderCopy.ID)
	if !reflect.DeepEqual(olderTaskArgs, []string{"--task", "embed"}) {
		t.Fatalf("vLLM 0.9.0 stored task defaults = %v", olderTaskArgs)
	}
	olderArgs, _ := deploy.ParseArgsText(olderExtra)
	if value, _ := flagValue(olderArgs, "--task"); value != "embed" || countFlag(olderArgs, "--runner") != 0 {
		t.Fatalf("vLLM 0.9.0 stored launch = %v", olderArgs)
	}

	// Editing the original down to the old image switches the saved task flag.
	editDraft, _ := getDraft(t, h, created.ID)
	editDraft.Deployment.Image = imageOld
	editArgv := previewDraftArgs(t, h, created.ID, editDraft.Deployment)
	if value, _ := flagValue(editArgv, "--task"); value != "embed" || countFlag(editArgv, "--runner") != 0 {
		t.Fatalf("edit preview = %v, want --task embed and no --runner", editArgv)
	}
	status, body := putEdit(t, h, created.ID, dto.DeploymentEditRequest{Deployment: editDraft.Deployment, BaseRevision: editDraft.Revision}, false)
	if status != http.StatusOK {
		t.Fatalf("edit = %d %s", status, body)
	}
	updatedTaskArgs, updatedExtra := storedPoolingTaskArgs(t, h, created.ID)
	if !reflect.DeepEqual(updatedTaskArgs, []string{"--task", "embed"}) {
		t.Fatalf("edited task defaults = %v", updatedTaskArgs)
	}
	updatedArgs, _ := deploy.ParseArgsText(updatedExtra)
	if value, _ := flagValue(updatedArgs, "--task"); value != "embed" || countFlag(updatedArgs, "--runner") != 0 {
		t.Fatalf("edited launch = %v", updatedArgs)
	}
	finalDraft, _ := getDraft(t, h, created.ID)
	if finalDraft.Deployment.ExtraArgs != userArgs {
		t.Fatalf("draft after edit = %q, want only user input", finalDraft.Deployment.ExtraArgs)
	}
}

func TestExplicitTaskArgsStayInDraftAndLegacyRowsKeepTheirText(t *testing.T) {
	h, modelID := engineArgsFixture(t)
	if _, err := h.d.Store.SetModelInferenceConfig(modelID, `[{"type":"openai.embeddings"}]`, ""); err != nil {
		t.Fatal(err)
	}
	const explicit = "--runner pooling --revision main"
	created := createTemplateDeployment(t, h, map[string]any{
		"model_id": modelID, "name": "pooling-explicit", "served_name": "pooling-explicit",
		"node_uuid": "engine-args-node", "engine": "vllm", "image": "vllm/vllm-openai:v0.30.0", "extra_args": explicit,
	})
	taskArgs, stored := storedPoolingTaskArgs(t, h, created.ID)
	if len(taskArgs) != 0 {
		t.Fatalf("explicit user task was marked as generated: %v", taskArgs)
	}
	if stored != explicit {
		t.Fatalf("stored extra_args = %q, want %q", stored, explicit)
	}
	draft, _ := getDraft(t, h, created.ID)
	if draft.Deployment.ExtraArgs != explicit {
		t.Fatalf("explicit task changed in draft: %q", draft.Deployment.ExtraArgs)
	}

	// Rows written before task defaults were recorded have no marker; their
	// stored text is kept, because it cannot be told apart from user input.
	legacy, err := h.deploymentDraft(&store.Deployment{Engine: "vllm", ExtraArgs: "--runner pooling"}, nil)
	if err != nil || legacy.Deployment.ExtraArgs != "--runner pooling" {
		t.Fatalf("legacy draft extra_args = %q, err = %v", legacy.Deployment.ExtraArgs, err)
	}
	if strings.Contains(jsonStr(legacy), "task_args") {
		t.Fatalf("legacy draft invented task ownership: %s", jsonStr(legacy))
	}
}
