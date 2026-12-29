package runtime

import (
	"slices"
	"testing"
)

func TestContainerArgs(t *testing.T) {
	spec := WorkloadSpec{Network: "gpuworks-compute-containers", Hostname: "dev"}
	want := []string{"--network", "gpuworks-compute-containers", "--hostname", "dev"}
	if got := spec.ContainerArgs(); !slices.Equal(got, want) {
		t.Fatalf("args = %v", got)
	}
	// The host's network takes no other one.
	spec = WorkloadSpec{HostNetwork: true, Network: "x"}
	if got := spec.ContainerArgs(); len(got) != 0 {
		t.Fatalf("args = %v", got)
	}
	limits := ResourceLimits{PidsLimit: 64}
	if got := limits.DockerArgs(); !slices.Contains(got, "--pids-limit") || !slices.Contains(got, "64") {
		t.Fatalf("limit args = %v", got)
	}
}

func TestParseStatsLine(t *testing.T) {
	cpu, mem, err := ParseStatsLine("12.50%|1.5GiB / 8GiB\n")
	if err != nil || cpu != 12.5 || mem != 3<<29 {
		t.Fatalf("stats = %v %v %v", cpu, mem, err)
	}
	for _, bad := range []string{"", "--|--", "x%|1MiB / 2MiB"} {
		if _, _, err := ParseStatsLine(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
