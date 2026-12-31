package ccentry

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshgateway"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// node is a connected node whose containers echo what their port 22 gets.
type node struct{}

func (node) HasCap(string, string) bool                 { return true }
func (node) PushToNode(string, proto.StateUpdate) error { return nil }
func (node) CallNode(context.Context, string, string, any) (json.RawMessage, error) {
	return nil, errors.New("not expected")
}
func (node) ImagePullPlan(uint, string, []string) ([]proto.ImagePullCandidate, error) {
	return nil, nil
}
func (node) OpenComputeContainerTunnel(_ context.Context, nodeUUID, id string, port int) (net.Conn, error) {
	if nodeUUID != "node-uuid" || !proto.ValidComputeContainerID(id) || port != proto.ComputeContainerSSHPort {
		return nil, errors.New("wrong target")
	}
	near, far := net.Pipe()
	go func() { defer far.Close(); _, _ = io.Copy(far, far) }()
	return near, nil
}

type noMetrics struct{}

func (noMetrics) GPUPercent(context.Context, time.Time) (map[string]map[int]float64, error) {
	return nil, nil
}

// site is a gateway in front of a real store and service with one running
// container of alice.
type site struct {
	st        *store.Store
	g         *sshgateway.Gateway
	addr      string
	cc        ccrow.ComputeContainer
	alice     uint
	hostKey   ssh.PublicKey
	container string
}

func newSite(t *testing.T) *site {
	t.Helper()
	st, err := store.OpenWith(filepath.Join(t.TempDir(), "s.db"), bus.New(), store.OpenOptions{Audit: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	n, err := st.RegisterNode("node-uuid", store.HashToken("t"), "host")
	if err != nil {
		t.Fatal(err)
	}
	s := &site{st: st}
	s.alice = s.account(t, "alice", "user")
	s.cc, err = s.writes().CreateComputeContainer(
		ccrow.ComputeContainer{UserID: s.alice, Name: "dev", Image: "ubuntu:24.04"}, nil,
		ccrow.Claim{Candidates: []ccrow.Candidate{{NodeID: n.ID, CPUMillis: 1000, MemoryBytes: 1 << 30, ShmBytes: 1 << 26, NodeMemoryBytes: 1 << 40}}})
	if err != nil {
		t.Fatal(err)
	}
	s.container = s.cc.ID
	s.report(t, proto.ComputeContainerRunning)
	svc := computecontainer.New(computecontainer.Config{Store: st, InTenant: computecontainer.InTenant(st.InTenant), Nodes: node{}, Metrics: noMetrics{},
		ServerPorts: func() []int { return nil }, HostKey: func(string) (string, error) { return "", nil }})
	key, err := HostKey("master")
	if err != nil {
		t.Fatal(err)
	}
	s.hostKey = key.PublicKey()
	if s.g, err = sshgateway.New(sshgateway.Config{HostKey: key, Access: SSHAccess{Containers: svc, Accounts: st}}); err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.addr = l.Addr().String()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.g.Serve(ctx, l) }()
	t.Cleanup(func() { cancel(); <-done })
	return s
}

func (s *site) writes() computecontainer.TenantWrites {
	return s.st.AuditedComputeContainers(store.SystemAudit(store.AuditSourceSeed, "tests.prepare")).InTenant(store.DefaultTenantID)
}

func (s *site) report(t *testing.T, state string) {
	t.Helper()
	cc, err := s.st.GetComputeContainerAcrossTenants(s.container)
	if err == nil {
		err = s.st.ApplyComputeContainerReportAcrossTenants(ccrow.Report{NodeID: cc.NodeID, ID: cc.ID, State: state,
			Generation: cc.Generation, Binding: cc.Binding, Start: cc.Start, Container: true})
	}
	if err != nil {
		t.Fatal(err)
	}
}

func (s *site) account(t *testing.T, name, role string) uint {
	t.Helper()
	u := store.User{TenantID: store.DefaultTenantID, Username: name, PasswordHash: "x", Role: role}
	if err := s.st.DB().Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	return u.ID
}

// login registers a new key with the accounts, each of which gives it to the
// container, and returns it.
func (s *site) login(t *testing.T, users ...uint) ssh.Signer {
	t.Helper()
	signer, ids := s.register(t, users...)
	cc, err := s.st.GetComputeContainerAcrossTenants(s.container)
	if err != nil {
		t.Fatal(err)
	}
	for i, user := range users {
		own := ids[i : i+1 : i+1]
		for _, k := range cc.Keys {
			if k.UserID == user {
				own = append(own, k.ID)
			}
		}
		if _, err := s.writes().SetComputeContainerSSHKeys(s.container, user, own); err != nil {
			t.Fatal(err)
		}
	}
	return signer
}

func (s *site) register(t *testing.T, users ...uint) (ssh.Signer, []uint) {
	t.Helper()
	var ids []uint
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	for _, user := range users {
		key, err := sshkeys.Parse(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
		if err != nil {
			t.Fatal(err)
		}
		key.UserID, key.Name = user, "k"
		added, err := s.writes().AddSSHKey(key)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, added.ID)
	}
	return signer, ids
}

func (s *site) dial(key ssh.Signer) (*ssh.Client, error) {
	return ssh.Dial("tcp", s.addr, &ssh.ClientConfig{User: "gw", Auth: []ssh.AuthMethod{ssh.PublicKeys(key)},
		HostKeyCallback: ssh.FixedHostKey(s.hostKey), Timeout: 10 * time.Second})
}

// reach goes to the container's port 22 with key, as ssh -J does.
func (s *site) reach(key ssh.Signer) (net.Conn, func(), error) {
	c, err := s.dial(key)
	if err != nil {
		return nil, func() {}, err
	}
	conn, err := c.Dial("tcp", s.container+":22")
	return conn, func() { _ = c.Close() }, err
}

func TestSSHReachesAContainerForItsOwnerAndAdministrators(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	other, admin := s.account(t, "bob", "user"), s.account(t, "root", auth.RoleAdmin)
	spare, _ := s.register(t, s.alice)
	admins, _ := s.register(t, admin)
	// The gateway tells the owner, who may know, why the key does not do.
	for name, tc := range map[string]struct {
		key  ssh.Signer
		want string // part of the refusal, "" for none
	}{
		"owner":                       {s.login(t, s.alice), ""},
		"administrator":               {s.login(t, admin), ""},
		"the owner's other key":       {spare, sshgateway.ErrKeyNotGiven.Error()},
		"an administrator's unadded":  {admins, sshgateway.ErrKeyNotGiven.Error()},
		"another account":             {s.login(t, other), sshgateway.ErrDenied.Error()},
		"a key shared with the owner": {s.login(t, other, s.alice), ""},
		"an unregistered key":         {s.login(t), "unable to authenticate"},
	} {
		t.Run(name, func(t *testing.T) {
			conn, done, err := s.reach(tc.key)
			defer done()
			if tc.want != "" {
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("err = %v, want %q", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.Write([]byte("hello")); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, 5)
			if _, err := io.ReadFull(conn, got); err != nil || string(got) != "hello" {
				t.Fatalf("read %q, %v", got, err)
			}
		})
	}
	if _, err := s.writes().StopComputeContainer(s.container, "", ""); err != nil {
		t.Fatal(err)
	}
	s.report(t, proto.ComputeContainerStopped)
	if _, done, err := s.reach(s.login(t, s.alice)); err == nil || !strings.Contains(err.Error(), sshgateway.ErrNotRunning.Error()) {
		t.Fatalf("a stopped container: %v", err)
	} else {
		done()
	}
}

// Disabling the account ends the session it has open.
func TestDisablingAnAccountCutsItsSSHSession(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	conn, done, err := s.reach(s.login(t, s.alice))
	defer done()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.st.DB().Model(&store.User{}).Where("id = ?", s.alice).Update("disabled_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	s.g.Recheck()
	ended(t, conn)
}

// Taking the key from the container ends the session it has open.
func TestTakingAKeyBackCutsItsSSHSession(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	conn, done, err := s.reach(s.login(t, s.alice))
	defer done()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.writes().SetComputeContainerSSHKeys(s.container, s.alice, nil); err != nil {
		t.Fatal(err)
	}
	s.g.Recheck()
	ended(t, conn)
}

// ended waits for the other end to close conn.
func ended(t *testing.T, conn net.Conn) {
	t.Helper()
	done := make(chan error, 1)
	go func() { _, err := conn.Read(make([]byte, 1)); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the session went on")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the session is still open")
	}
}

// The grant names the owner when the key is the owner's and an
// administrator's, whoever registered it first.
func TestASharedKeyActsForTheOwner(t *testing.T) {
	t.Parallel()
	s := newSite(t)
	root := s.account(t, "root", auth.RoleAdmin)
	key := s.login(t, root, s.alice)
	svc := computecontainer.New(computecontainer.Config{Store: s.st, InTenant: computecontainer.InTenant(s.st.InTenant), Nodes: node{}, Metrics: noMetrics{}, ServerPorts: func() []int { return nil }, HostKey: func(string) (string, error) { return "", nil }})
	grant, err := SSHAccess{Containers: svc, Accounts: s.st}.Authorize(t.Context(), sshkeys.Fingerprint(key.PublicKey()), s.container)
	if err != nil || grant.UserID != s.alice {
		t.Fatalf("grant = %+v, %v, want alice", grant, err)
	}
}

func TestHostKeyFollowsTheMasterSecret(t *testing.T) {
	of := func(master string) []byte {
		key, err := HostKey(master)
		if err != nil {
			t.Fatal(err)
		}
		return key.PublicKey().Marshal()
	}
	if !bytes.Equal(of("a"), of("a")) || bytes.Equal(of("a"), of("b")) {
		t.Fatal("the host key is not a function of the master secret")
	}
}

// A container's own host key is one the server in it can read, the same every
// time, and nobody else's.
func TestAContainerKeepsItsHostKey(t *testing.T) {
	of := func(master, id string) string {
		key, err := ContainerHostKey(master, id)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ssh.ParsePrivateKey([]byte(key)); err != nil {
			t.Fatal(err)
		}
		return key
	}
	key := of("a", "cc-1")
	if key != of("a", "cc-1") || key == of("a", "cc-2") || key == of("b", "cc-1") {
		t.Fatal("the host key is not a function of the master secret and the container")
	}
}

// The members of a set log in to each other with OpenSSH's client, which reads
// fewer formats than the library does.
func TestOpenSSHReadsAContainersKey(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		if os.Getenv("GPUWORKS_TEST_STRICT") == "1" {
			t.Fatal(err)
		}
		t.Skip("needs ssh-keygen")
	}
	for _, id := range []string{"cc-1", "set cg-0f3a9c21d7be"} {
		key, err := ContainerHostKey("master", id)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.ParsePrivateKey([]byte(key))
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(t.TempDir(), "key")
		if err := os.WriteFile(file, []byte(key), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := exec.Command(keygen, "-y", "-P", "", "-f", file).CombinedOutput()
		if want := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))); err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("ssh-keygen: %s (%v), want %s", out, err, want)
		}
	}
}
