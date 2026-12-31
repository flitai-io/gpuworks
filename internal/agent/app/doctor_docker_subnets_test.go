package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

// dockerSubnetsAnswer is a node whose own network is lan, with Docker's
// default pools and no networks.
func dockerSubnetsAnswer(lan string, failing string) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		command := name + " " + strings.Join(args, " ")
		switch {
		case failing != "" && strings.HasPrefix(command, failing):
			return nil, errors.New("exit status 1")
		case strings.HasPrefix(command, "docker info"):
			return []byte("null\n"), nil
		case name == "ip":
			return []byte(lan + " dev eth0 proto kernel scope link\n"), nil
		}
		return nil, nil
	}
}

func TestDoctorWarnsWhereDockerWouldTakeTheNodesAddresses(t *testing.T) {
	found := func(string) (string, error) { return "/usr/bin/docker", nil }
	missing := func(string) (string, error) { return "", errors.New("not found") }
	for name, c := range map[string]struct {
		look         func(string) (string, error)
		lan, failing string
		status, code string
	}{
		"overlap":        {look: found, lan: "172.20.0.0/16", status: proto.CheckWarn, code: proto.DoctorDockerSubnetsOverlap},
		"apart":          {look: found, lan: "10.0.0.0/16"},
		"no Docker":      {look: missing, lan: "172.20.0.0/16"},
		"routes unknown": {look: found, lan: "172.20.0.0/16", failing: "ip", status: proto.CheckSkip, code: proto.DoctorSkipToolFailed},
	} {
		t.Run(name, func(t *testing.T) {
			withDoctorExecSeams(t, c.look, dockerSubnetsAnswer(c.lan, c.failing))
			var r proto.DoctorReport
			doctorDockerSubnets(context.Background(), &r)
			if c.code == "" {
				if len(r.Findings) != 0 {
					t.Fatalf("findings = %+v", r.Findings)
				}
				return
			}
			if len(r.Findings) != 1 || r.Findings[0].ID != proto.DoctorCheckDockerSubnets || r.Findings[0].Status != c.status || r.Findings[0].Code != c.code {
				t.Fatalf("findings = %+v", r.Findings)
			}
			if c.status != proto.CheckWarn {
				return
			}
			text := renderDoctorText(r)
			for _, want := range []string{"172.20.0.0/14", "172.20.0.0/16", `{"default-address-pools": [{"base": "100.64.0.0/18", "size": 24}]}`} {
				if !strings.Contains(text, want) {
					t.Errorf("the report lacks %s:\n%s", want, text)
				}
			}
		})
	}
}
