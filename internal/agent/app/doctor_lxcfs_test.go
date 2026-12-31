package app

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestDoctorWarnsOfAnLXCFSThatHidesTheCPULimit(t *testing.T) {
	var r proto.DoctorReport
	doctorLXCFS(&r, func() bool { return false })
	if len(r.Findings) != 0 {
		t.Fatalf("findings = %+v", r.Findings)
	}
	doctorLXCFS(&r, func() bool { return true })
	if len(r.Findings) != 1 || r.Findings[0].Status != proto.CheckWarn || r.Findings[0].Code != proto.DoctorLXCFSHidesCPU {
		t.Fatalf("findings = %+v", r.Findings)
	}
	if text := renderDoctorText(r); !strings.Contains(text, "--enable-cfs -l /var/lib/lxcfs") {
		t.Fatalf("text = %s", text)
	}
}
