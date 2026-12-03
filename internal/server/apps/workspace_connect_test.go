package apps

import (
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// The connection commands reach the tcp ports through the tunnel CLI with
// the server's address and never carry a token (the CLI reads it from
// $GPUWORKS_TOKEN): ssh for the port named ssh, a forward for each tcp port
// on its own port number (a privileged one on its host port), none for an
// http port; without a recorded address the server is a placeholder.
func TestWorkspaceConnectCommands(t *testing.T) {
	ws := approw.Workspace{ID: "ws-0123456789ab", Ports: []approw.WorkspacePort{
		{Name: "lab", Port: 8888, Protocol: approw.PortHTTP, HostPort: 28201},
		{Name: "ssh", Port: 22, Protocol: approw.PortTCP, HostPort: 28202},
		{Name: "db", Port: 5432, Protocol: approw.PortTCP, HostPort: 28203},
	}}
	got := workspaceConnect(ws, "https://gw.example.com:8800/")
	if got.SSHCommand != "ssh -o ProxyCommand='gpuworks workspace proxy --server https://gw.example.com:8800 ws-0123456789ab ssh' root@ws-0123456789ab" {
		t.Fatalf("ssh = %q", got.SSHCommand)
	}
	if len(got.ForwardCommands) != 2 || got.ForwardCommands[0].Port != "ssh" ||
		got.ForwardCommands[0].Command != "gpuworks workspace forward --server https://gw.example.com:8800 ws-0123456789ab ssh 28202" ||
		got.ForwardCommands[1].Command != "gpuworks workspace forward --server https://gw.example.com:8800 ws-0123456789ab db 5432" {
		t.Fatalf("forwards = %+v", got.ForwardCommands)
	}
	for _, line := range []string{got.SSHCommand, got.ForwardCommands[0].Command, got.ForwardCommands[1].Command} {
		if strings.Contains(line, "--token") || strings.Contains(line, "GPUWORKS_TOKEN") {
			t.Fatalf("a command carries the token: %q", line)
		}
	}
	if got := workspaceConnect(ws, ""); !strings.Contains(got.SSHCommand, "--server $GPUWORKS_SERVER ") {
		t.Fatalf("without an address: %q", got.SSHCommand)
	}
}
