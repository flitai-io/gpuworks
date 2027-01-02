package ccentry

import (
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

func TestSSHCommands(t *testing.T) {
	cc := ccrow.ComputeContainer{ID: "cc-0123456789ab", State: proto.ComputeContainerRunning}
	command, config, _ := Addresses{SSHHost: "gpu.example.com", SSHPort: "2222"}.SSH(cc)
	if command != "ssh -J gw@gpu.example.com:2222 root@cc-0123456789ab" {
		t.Errorf("command = %q", command)
	}
	if want := "Host cc-0123456789ab\n  HostName cc-0123456789ab\n  User root\n  ProxyJump gw@gpu.example.com:2222\n"; config != want {
		t.Errorf("config = %q", config)
	}
	if command, _, _ := (Addresses{SSHHost: "fd00::5", SSHPort: "2222"}).SSH(cc); command != "ssh -J gw@[fd00::5]:2222 root@cc-0123456789ab" {
		t.Errorf("IPv6 command = %q", command)
	}
	if command, config, offered := (Addresses{}).SSH(cc); command != "" || config != "" || offered {
		t.Errorf("without a gateway: %q %q %v", command, config, offered)
	}
	for _, state := range []string{proto.ComputeContainerWaiting, proto.ComputeContainerPulling, proto.ComputeContainerStarting, proto.ComputeContainerStopped} {
		cc.State = state
		if command, config, offered := (Addresses{SSHHost: "gpu.example.com", SSHPort: "2222"}).SSH(cc); command != "" || config != "" || !offered {
			t.Errorf("%s: %q %q %v", state, command, config, offered)
		}
	}
}
