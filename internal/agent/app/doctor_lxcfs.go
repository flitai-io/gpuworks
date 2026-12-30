package app

import "gpuworks.ai/gpuworks/internal/proto"

// doctorLXCFS warns when the node's lxcfs shows compute containers the CPUs of
// the machine. A node without lxcfs has no finding: using it is a choice.
func doctorLXCFS(r *proto.DoctorReport, hidesCPU func() bool) {
	if !hidesCPU() {
		return
	}
	r.Findings = append(r.Findings, proto.DoctorFinding{
		ID: proto.DoctorCheckLXCFS, Status: proto.CheckWarn, Code: proto.DoctorLXCFSHidesCPU,
		Probe: "ps -o args= -C lxcfs", Recheck: "ps -o args= -C lxcfs",
		Evidence: []proto.DoctorField{
			{Name: "path", Value: "/etc/systemd/system/lxcfs.service.d/enable-cfs.conf"},
			{Name: "drop_in", Value: "[Service]\nExecStart=\nExecStart=/usr/bin/lxcfs --enable-cfs -l /var/lib/lxcfs"},
		},
	})
}
