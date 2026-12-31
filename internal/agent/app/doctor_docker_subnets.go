package app

import (
	"context"
	"fmt"
	"net/netip"
	"strings"

	"gpuworks.ai/gpuworks/internal/agent/ccnet"
	"gpuworks.ai/gpuworks/internal/proto"
)

// doctorDockerSubnets warns when Docker would give a new network addresses
// this node uses. Docker's setting is the operator's: the finding carries what
// to write, and nothing is changed.
func doctorDockerSubnets(ctx context.Context, r *proto.DoctorReport) {
	const probe = "docker info --format '{{json .DefaultAddressPools}}'"
	if _, err := checkDoctorCmdLookPath("docker"); err != nil {
		return
	}
	finding := proto.DoctorFinding{ID: proto.DoctorCheckDockerSubnets, Probe: probe, Recheck: probe + "; ip -4 route"}
	overlap, err := ccnet.CheckDockerSubnets(ctx, func(ctx context.Context, _, name string, args ...string) (string, error) {
		out, err := checkDoctorCmdRun(ctx, name, args...)
		return string(out), err
	})
	switch {
	case err != nil:
		finding.Status, finding.Code = proto.CheckSkip, proto.DoctorSkipToolFailed
		finding.Evidence = []proto.DoctorField{{Name: "error", Value: err.Error()}}
	case overlap == nil:
		return
	default:
		finding.Status, finding.Code = proto.CheckWarn, proto.DoctorDockerSubnetsOverlap
		for _, field := range []proto.DoctorField{
			{Name: "pools", Value: joined(overlap.Pools)},
			{Name: "used", Value: joined(overlap.Used)},
			{Name: "networks", Value: strings.Join(overlap.Networks, ", ")},
			{Name: "daemon_json", Value: overlap.DaemonJSON()},
		} {
			if field.Value != "" {
				finding.Evidence = append(finding.Evidence, field)
			}
		}
	}
	r.Findings = append(r.Findings, finding)
}

// joined lists the first of prefixes: a busy node has hundreds of peers.
func joined(prefixes []netip.Prefix) string {
	const most = 8
	var list []string
	for _, p := range prefixes[:min(most, len(prefixes))] {
		list = append(list, p.String())
	}
	if more := len(prefixes) - most; more > 0 {
		list = append(list, fmt.Sprintf("+%d", more))
	}
	return strings.Join(list, ", ")
}
