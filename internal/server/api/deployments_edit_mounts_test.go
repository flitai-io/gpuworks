package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/planning"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestEditRefusesIgnoredMountsAndStoresExtraMounts(t *testing.T) {
	h, st, id := ascendSleepingFixture(t, "edit_extra_mounts")
	before, err := st.GetDeployment(id)
	if err != nil {
		t.Fatal(err)
	}
	draft, _ := getDraft(t, h, id)
	body := dto.DeploymentEditRequest{Deployment: draft.Deployment, BaseRevision: draft.Revision}
	body.Deployment.ContainerOverrides = map[string]any{
		"mounts": []map[string]any{{"source": "/tmp", "target": "/share"}},
	}
	for _, dryRun := range []bool{false, true} {
		status, answer := putEdit(t, h, id, body, dryRun)
		var refusal struct {
			Code   string            `json:"code"`
			Params map[string]string `json:"params"`
		}
		if err := json.Unmarshal([]byte(answer), &refusal); err != nil {
			t.Fatal(err)
		}
		if status != http.StatusBadRequest || refusal.Code != ErrorRequestFieldUnknown || refusal.Params["field"] != "deployment.container_overrides.mounts" {
			t.Fatalf("edit (dry run %v) = %d %s, want rejection by field", dryRun, status, answer)
		}
	}
	unchanged, err := st.GetDeployment(id)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.ContainerOverrides != before.ContainerOverrides {
		t.Fatalf("refused edit stored overrides %s", unchanged.ContainerOverrides)
	}
	body.Deployment.ContainerOverrides = map[string]any{
		"extra_mounts": []map[string]any{{"host_path": "/tmp", "container_path": "/share", "read_only": true}},
	}
	status, answer := putEdit(t, h, id, body, false)
	if status != http.StatusOK {
		t.Fatalf("edit with extra_mounts = %d %s", status, answer)
	}
	plan := decodeEditResult(t, answer).Plan
	if !plan.Restart || len(plan.Changes) != 1 || plan.Changes[0].Field != "container_overrides.extra_mounts" {
		t.Fatalf("extra_mounts edit plan = %+v", plan)
	}
	updated, err := st.GetDeployment(id)
	if err != nil {
		t.Fatal(err)
	}
	mounts := planning.LaunchSourceFromDeployment(updated).Overrides.ExtraMounts
	if len(mounts) != 1 || mounts[0].HostPath != "/tmp" || mounts[0].ContainerPath != "/share" || !mounts[0].ReadOnly {
		t.Fatalf("launch extra mounts = %+v", mounts)
	}
}

func TestEditDraftWithPreviouslyIgnoredMounts(t *testing.T) {
	h, st, id := ascendSleepingFixture(t, "legacy_mounts")
	const old = `{"mounts":[{"source":"/tmp","target":"/share"}],"env":{"EXISTING":"yes"}}`
	if err := st.DB().Model(&store.Deployment{}).Where("id = ?", id).Update("container_overrides", old).Error; err != nil {
		t.Fatal(err)
	}
	draft, _ := getDraft(t, h, id)
	if _, found := draft.Deployment.ContainerOverrides["mounts"]; found {
		t.Fatal("draft echoes mounts the deployment never used")
	}
	body := dto.DeploymentEditRequest{Deployment: draft.Deployment, BaseRevision: draft.Revision}
	status, answer := putEdit(t, h, id, body, false)
	if status != http.StatusOK {
		t.Fatalf("unchanged draft = %d %s", status, answer)
	}
	if plan := decodeEditResult(t, answer).Plan; len(plan.Changes) != 0 || plan.Restart {
		t.Fatalf("unchanged draft planned %+v", plan)
	}
	body.Deployment.StartTimeoutSec = 900
	status, answer = putEdit(t, h, id, body, false)
	if status != http.StatusOK {
		t.Fatalf("edit of start_timeout_sec = %d %s", status, answer)
	}
	after, err := st.GetDeployment(id)
	if err != nil {
		t.Fatal(err)
	}
	if after.StartTimeoutSec != 900 || after.ContainerOverrides != `{"env":{"EXISTING":"yes"}}` {
		t.Fatalf("stored timeout = %d, overrides = %s", after.StartTimeoutSec, after.ContainerOverrides)
	}
}
