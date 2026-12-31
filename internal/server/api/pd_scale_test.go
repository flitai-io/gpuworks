package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/pdmode"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func seedPDScaleRig(t *testing.T, modeName string, unitsAuto bool, prefillNodes, decodeNodes []string, inFlight map[string]int) (*tokenRig, *store.Deployment, map[string]*store.Node) {
	t.Helper()
	rig := newTokenRig(t, func(d *Deps) {
		d.Online = func(string) bool { return true }
		if inFlight != nil {
			d.Gateway.InFlight = func(uuid string) int { return inFlight[uuid] }
		}
	})
	nodes := map[string]*store.Node{}
	seen := map[string]bool{}
	var nodeIDs []uint
	var primary *store.Node
	for _, name := range append(append([]string(nil), prefillNodes...), decodeNodes...) {
		if seen[name] {
			continue
		}
		seen[name] = true
		n := seedAuditNode(t, rig.st, name)
		nodes[name] = n
		nodeIDs = append(nodeIDs, n.ID)
		if primary == nil {
			primary = n
		}
	}
	mode, ok := pdmode.Lookup(modeName)
	if !ok {
		t.Fatalf("unknown mode %q", modeName)
	}
	model := seedAuditModel(t, rig.st, "org/pd-scale-m")
	pUnits := make([]map[string]any, len(prefillNodes))
	for i, n := range prefillNodes {
		pUnits[i] = map[string]any{"node_uuid": n}
	}
	dUnits := make([]map[string]any, len(decodeNodes))
	for i, n := range decodeNodes {
		dUnits[i] = map[string]any{"node_uuid": n}
	}
	placementJSON, _ := json.Marshal(map[string]any{
		"pd": map[string]any{
			"mode": modeName,
			"roles": map[string]any{
				"prefill": map[string]any{"tp": 1, "units": pUnits},
				"decode":  map[string]any{"tp": 1, "units": dUnits},
			},
		},
	})
	nodeIDsJSON, _ := json.Marshal(nodeIDs)
	dep := seedAuditDeployment(t, rig.st, store.DefaultTenantID, 1, primary, model, func(d *store.Deployment) {
		d.Engine = mode.Engine
		d.NodeIDs = string(nodeIDsJSON)
		d.Placement = string(placementJSON)
		d.UnitsAuto = unitsAuto
	})
	return rig, dep, nodes
}

func assertResponseCode(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status = %d body=%s, want %d", rec.Code, rec.Body.String(), wantStatus)
	}
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error body %q: %v", rec.Body.String(), err)
	}
	if payload.Code != wantCode {
		t.Fatalf("error code = %q (body=%s), want %q", payload.Code, rec.Body.String(), wantCode)
	}
}

func TestPDScaleOptimisticIdempotentAndDrainDeadline(t *testing.T) {
	inFlight := map[string]int{"p-busy": 12, "p-idle": 0}
	rig, dep, nodes := seedPDScaleRig(t, "vllm-nixl-ucx", true, []string{"n1", "n2"}, []string{"n3"}, inFlight)

	now := time.Now().UTC()
	for _, spec := range []struct {
		uuid, node, role string
		created          time.Time
	}{
		{"p-busy", "n1", pdmode.RolePrefill, now.Add(-10 * time.Minute)},
		{"p-idle", "n2", pdmode.RolePrefill, now.Add(-5 * time.Minute)},
		{"d-1", "n3", pdmode.RoleDecode, now.Add(-10 * time.Minute)},
	} {
		inst := &store.Instance{
			TenantID:     store.DefaultTenantID,
			UUID:         spec.uuid,
			DeploymentID: dep.ID,
			NodeID:       nodes[spec.node].ID,
			State:        proto.InstRunning,
			Role:         spec.role,
			GPUIndexes:   "[0]",
			CreatedAt:    spec.created,
		}
		if _, err := rig.st.CreateInstance(inst); err != nil {
			t.Fatal(err)
		}
	}

	// Mismatched from -> 409 PD_SCALE_COUNT_MISMATCH, writes nothing.
	rec := rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID), `{"roles":{"prefill":{"from":3,"to":1}}}`)
	assertResponseCode(t, rec, http.StatusConflict, messages.ErrorPDScaleCountMismatch)

	// Invalid drain_timeout_seconds -> 400.
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID), `{"roles":{"prefill":{"from":2,"to":1}},"drain_timeout_seconds":3601}`)
	assertResponseCode(t, rec, http.StatusBadRequest, messages.ErrorPDScaleDrainTimeoutInvalid)

	// Valid scale-down P: 2->1 with 900s drain timeout -> picks p-idle (fewest in-flight), marks draining with persisted deadline.
	before := time.Now().UTC()
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":2,"to":1}},"drain_timeout_seconds":900,"reason":"low prompt load"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("scale status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	var resp dto.Deployment
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.PD == nil {
		t.Fatal("response missing pd section")
	}
	var pRole *dto.DeploymentPDRole
	for i := range resp.PD.Roles {
		if resp.PD.Roles[i].Role == pdmode.RolePrefill {
			pRole = &resp.PD.Roles[i]
		}
	}
	if pRole == nil || pRole.Desired != 1 || pRole.Draining != 1 || pRole.NearestDrainDeadline == nil {
		t.Fatalf("prefill role = %+v, want desired=1 draining=1 nearest_drain_deadline!=nil", pRole)
	}
	idleInst, err := rig.st.InstanceByUUID("p-idle")
	if err != nil {
		t.Fatal(err)
	}
	if idleInst.State != proto.InstDraining || idleInst.DrainStartedAt == nil || idleInst.DrainDeadline == nil {
		t.Fatalf("p-idle = state:%s started:%v deadline:%v, want draining with timestamps", idleInst.State, idleInst.DrainStartedAt, idleInst.DrainDeadline)
	}
	if got := idleInst.DrainDeadline.Sub(*idleInst.DrainStartedAt); got != 900*time.Second {
		t.Fatalf("drain duration = %s, want 900s", got)
	}
	if idleInst.DrainStartedAt.Before(before.Add(-2 * time.Second)) {
		t.Fatalf("drain_started_at %v unexpectedly before %v", idleInst.DrainStartedAt, before)
	}
	busyInst, _ := rig.st.InstanceByUUID("p-busy")
	if busyInst.State != proto.InstRunning {
		t.Fatalf("p-busy state = %s, want running", busyInst.State)
	}

	// Exact retry (already at to=1) -> 200 idempotent no-op.
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":2,"to":1}},"drain_timeout_seconds":900}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("idempotent retry status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}

	// Retry at to=1 naming a still-active instance in remove -> 409 PD_SCALE_REMOVE_INVALID (with uuid).
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":2,"to":1}},"remove":["p-busy"]}`)
	assertResponseCode(t, rec, http.StatusConflict, messages.ErrorPDScaleRemoveInvalid)

	// Non-shrinking from==to with remove -> 400 PD_SCALE_REMOVE_INVALID.
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":1,"to":1}},"remove":["p-busy"]}`)
	assertResponseCode(t, rec, http.StatusBadRequest, messages.ErrorPDScaleRemoveInvalid)

	// Omitted "to" or "from" must return 400 FIELD_INVALID rather than silently decoding 0.
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":1}}}`)
	assertResponseCode(t, rec, http.StatusBadRequest, messages.ErrorFieldInvalid)
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"to":1}}}`)
	assertResponseCode(t, rec, http.StatusBadRequest, messages.ErrorFieldInvalid)
}

func TestPDScaleBoundsAndManualGrowthRefused(t *testing.T) {
	// SGLang mode forbids scaling prefill to 0 (pdmode min=1); manual placement refuses count growth but allows shrink.
	rig, dep, _ := seedPDScaleRig(t, "sglang-nvidia-nixl-ucx", false, []string{"n1", "n2"}, []string{"n3"}, nil)

	// Growing on manual placement -> 400 PD_SCALE_GROW_REQUIRES_AUTO.
	rec := rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"decode":{"from":1,"to":2}}}`)
	assertResponseCode(t, rec, http.StatusBadRequest, messages.ErrorPDScaleGrowRequiresAuto)

	// Shrinking SGLang prefill to 0 -> 400 PD_SCALE_BOUNDS.
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":2,"to":0}}}`)
	assertResponseCode(t, rec, http.StatusBadRequest, messages.ErrorPDScaleBounds)

	// Shrinking on manual placement within bounds -> 200 OK.
	rec = rig.do(rig.session, http.MethodPut, fmt.Sprintf("/api/v1/deployments/%d/pd/scale", dep.ID),
		`{"roles":{"prefill":{"from":2,"to":1}}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("manual shrink status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
}
