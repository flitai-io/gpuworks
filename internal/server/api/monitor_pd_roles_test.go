package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
)

type recordingWindowMonitor struct {
	MonitorService
	gotWindow time.Duration
	answer    dto.MonitorDeployment
}

func (m *recordingWindowMonitor) Deployment(ctx context.Context, id uint, rng time.Duration) (dto.MonitorDeployment, error) {
	m.gotWindow = 5 * time.Minute
	return m.answer, nil
}

func (m *recordingWindowMonitor) DeploymentWithWindow(ctx context.Context, id uint, rng, window time.Duration) (dto.MonitorDeployment, error) {
	m.gotWindow = window
	return m.answer, nil
}

func (m *recordingWindowMonitor) At(time.Time) MonitorService { return m }

func TestMonitorDeploymentWindowParamAndNullRoleFields(t *testing.T) {
	waiting := 4.5
	ttft := 850.0
	asOf := int64(1735620000000)
	mon := &recordingWindowMonitor{
		answer: dto.MonitorDeployment{
			PD: &dto.MonitorPD{
				Roles: []dto.MonitorPDRole{
					{
						Role:               "prefill",
						Waiting:            &waiting,
						TTFTP95Ms:          &ttft,
						AsOf:               &asOf,
						ReportingInstances: 2,
					},
					{
						Role:               "decode",
						ReportingInstances: 0,
					},
				},
			},
		},
	}
	rig := newTokenRig(t, func(d *Deps) { d.Monitor = mon })

	// Invalid window -> 400 MONITOR_RANGE_INVALID.
	rec := rig.do(rig.session, http.MethodGet, "/api/v1/monitor/deployments/7?window=30s", "")
	assertResponseCode(t, rec, http.StatusBadRequest, ErrorMonitorRangeInvalid)

	// Valid window=60s -> forwarded to DeploymentWithWindow and absent fields serialize as JSON null (not 0).
	rec = rig.do(rig.session, http.MethodGet, "/api/v1/monitor/deployments/7?window=60s", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if mon.gotWindow != 60*time.Second {
		t.Fatalf("window = %s, want 60s", mon.gotWindow)
	}
	var wire struct {
		PD struct {
			Roles []map[string]any `json:"roles"`
		} `json:"pd"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.PD.Roles) != 2 {
		t.Fatalf("roles len = %d, want 2", len(wire.PD.Roles))
	}
	// Prefill has ttft_p95_ms=850 and prefill_p95_ms=null (explicitly present as null).
	if wire.PD.Roles[0]["ttft_p95_ms"] != 850.0 {
		t.Fatalf("prefill ttft_p95_ms = %v, want 850", wire.PD.Roles[0]["ttft_p95_ms"])
	}
	if v, exists := wire.PD.Roles[0]["prefill_p95_ms"]; !exists || v != nil {
		t.Fatalf("prefill prefill_p95_ms = (%v, exists=%v), want explicit null", v, exists)
	}
	if v, exists := wire.PD.Roles[1]["as_of"]; !exists || v != nil {
		t.Fatalf("decode as_of = (%v, exists=%v), want explicit null", v, exists)
	}
	if v, exists := wire.PD.Roles[1]["kv_usage"]; !exists || v != nil {
		t.Fatalf("decode kv_usage = (%v, exists=%v), want explicit null", v, exists)
	}
}
