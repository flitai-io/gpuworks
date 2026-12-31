//go:build docker

package l3

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/agent/ccguest"
	"gpuworks.ai/gpuworks/internal/proto"
)

// The containers of these tests run the test binary as their first process,
// where a node has them run the agent.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == ccguest.Subcommand {
		os.Exit(ccguest.Main(os.Args[2:]))
	}
	os.Exit(m.Run())
}

// sshCase logs in to containers of an image without sshd: one that runs
// nothing, and one whose program ends at once.
func (n *computeNode) sshCase(t *testing.T, image string) {
	client, _ := sshKey(t)
	host, hostKey := sshKey(t)
	for name, tc := range map[string]struct {
		id      string
		program []string
		ended   bool
	}{
		"environment only":     {id: "cc-0000000000e1"},
		"a program that ended": {id: "cc-0000000000e2", program: []string{"/bin/sh", "-c", "exit 3"}, ended: true},
	} {
		t.Run(name, func(t *testing.T) {
			spec := computeSpec(tc.id, "ssh", image)
			spec.RunProgram, spec.Entrypoint, spec.Command = tc.program != nil, tc.program, nil
			spec.Env = map[string]string{"FROM_CONSOLE": "yes"}
			spec.Access = proto.ComputeContainerAccess{SSHHostKey: hostKey,
				AuthorizedKeys: []string{strings.TrimSpace(string(ssh.MarshalAuthorizedKey(client.PublicKey())))}}
			n.apply(spec)
			n.until(t, "running", func() bool {
				st := n.last(spec.ID)
				return st.State == proto.ComputeContainerRunning && (st.ProgramExitCode != nil) == tc.ended
			})
			if tc.ended && *n.last(spec.ID).ProgramExitCode != 3 {
				t.Errorf("exit code = %d", *n.last(spec.ID).ProgramExitCode)
			}
			// The image's user is not root, whoever asks.
			if got := n.overSSH(t, spec.ID, client, host.PublicKey(), "id -un; echo $FROM_CONSOLE; cat /proc/self/oom_score_adj"); got != "dev\nyes\n0" {
				t.Errorf("over SSH = %q", got)
			}
			began := time.Now()
			n.stop(t, &spec)
			if took := time.Since(began); took > 5*time.Second {
				t.Errorf("a stop took %s", took)
			}
			spec.Desired = proto.ComputeContainerDesiredRunning
			spec.Start++
			n.apply(spec)
			n.until(t, "running again", func() bool {
				st := n.last(spec.ID)
				return st.State == proto.ComputeContainerRunning && st.Start == spec.Start
			})
			if got := n.overSSH(t, spec.ID, client, host.PublicKey(), "echo again"); got != "again" {
				t.Errorf("after a start = %q", got)
			}
			spec.Desired = proto.ComputeContainerDesiredDeleted
			n.apply(spec)
			n.until(t, "removed", func() bool { return n.last(spec.ID).Removed })
		})
	}
}

func (n *computeNode) overSSH(t *testing.T, id string, client ssh.Signer, host ssh.PublicKey, command string) string {
	t.Helper()
	config := &ssh.ClientConfig{User: "root", Auth: []ssh.AuthMethod{ssh.PublicKeys(client)}, HostKeyCallback: ssh.FixedHostKey(host), Timeout: 10 * time.Second}
	var out string
	n.until(t, "the SSH server", func() bool {
		raw, reply := n.m.DialTunnel(t.Context(), id, proto.ComputeContainerSSHPort)
		if reply.Code != "" {
			return false // it listens a moment after the container starts
		}
		conn, chans, reqs, err := ssh.NewClientConn(raw, id, config)
		if err != nil {
			t.Fatalf("log in: %v", err)
		}
		c := ssh.NewClient(conn, chans, reqs)
		defer c.Close()
		session, err := c.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		b, err := session.CombinedOutput(command)
		if err != nil {
			t.Fatalf("%s: %v: %s", command, err, b)
		}
		out = strings.TrimSpace(string(b))
		return true
	})
	return out
}

func sshKey(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return signer, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// launches is what an image runs by itself.
func (n *computeNode) launches(t *testing.T, image string) string {
	t.Helper()
	out := n.sh(t, n.cli+" image inspect --format '{{json .Config.Entrypoint}} {{json .Config.Cmd}}' "+image)
	return strings.ReplaceAll(out, "null", "[]")
}
