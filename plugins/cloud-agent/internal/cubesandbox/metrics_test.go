package cubesandbox

import "testing"

func TestMeasuredCPUUsesKernelCountAndOneCorePercent(t *testing.T) {
	m := Metrics{CPUCount: 128}
	if err := m.setMeasuredSample([]byte(`{"cpu":50,"cpu_count":2,"used":100,"total":2048}`)); err != nil {
		t.Fatal(err)
	}
	if m.CPUCount != 2 || m.CPUUsagePercent != 100 || !m.Available {
		t.Fatalf("measured CPU accounting: %+v", m)
	}
	invalid := Metrics{}
	if err := invalid.setMeasuredSample([]byte(`{"cpu":50,"cpu_count":0,"used":100,"total":2048}`)); err == nil || invalid.Available {
		t.Fatal("missing kernel CPU count fabricated an available sample")
	}
}
