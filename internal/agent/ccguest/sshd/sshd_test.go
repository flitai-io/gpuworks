//go:build linux

package sshd

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

const (
	sftpArgument = "serve-sftp-for-the-test"
	scpArgument  = "serve-scp-for-the-test"
)

// TestMain makes this binary the sftp server and scp too, as the agent's is.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == sftpArgument {
		if err := ServeSFTP(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == scpArgument {
		if ServeSCP(os.Args[2:]) != nil {
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

type server struct {
	address string
	keys    string // the authorized_keys file
	hostKey ssh.PublicKey
	login   ssh.Signer
	private ed25519.PrivateKey
	// peer logs in at peerAddress, where the container's peers do.
	peer        ssh.Signer
	peerAddress string
}

func newSigner(t *testing.T) (ssh.Signer, ed25519.PrivateKey) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer, private
}

func newServer(t *testing.T) *server {
	t.Helper()
	dir := t.TempDir()
	host, private := newSigner(t)
	hostFile, peerFile := filepath.Join(dir, "host"), filepath.Join(dir, "peer")
	if err := os.WriteFile(hostFile, pemKey(t, private), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &server{keys: filepath.Join(dir, "keys"), hostKey: host.PublicKey()}
	s.login, s.private = newSigner(t)
	other, _ := newSigner(t)
	s.authorize(t, other, s.login)
	s.peer, private = newSigner(t)
	if err := os.WriteFile(peerFile, pemKey(t, private), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{AuthorizedKeys: s.keys, HostKey: hostFile, PeerKey: peerFile, SFTP: []string{os.Args[0], sftpArgument},
		SCP: []string{os.Args[0], scpArgument}, Log: slog.New(slog.DiscardHandler)}
	s.address, s.peerAddress = serveHere(t, cfg, cfg.user), serveHere(t, cfg, cfg.peer)
	return s
}

func serveHere(t *testing.T, cfg Config, allowed func(ssh.PublicKey) error) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = serve(l, cfg, allowed) }()
	t.Cleanup(func() { _ = l.Close(); <-done })
	return l.Addr().String()
}

func pemKey(t *testing.T, key ed25519.PrivateKey) []byte {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func (s *server) authorize(t *testing.T, keys ...ssh.Signer) {
	t.Helper()
	var out bytes.Buffer
	for _, k := range keys {
		out.Write(ssh.MarshalAuthorizedKey(k.PublicKey()))
	}
	if err := os.WriteFile(s.keys, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (s *server) dial(key ssh.Signer) (*ssh.Client, error) { return s.dialAt(s.address, key) }

func (s *server) dialAt(address string, key ssh.Signer) (*ssh.Client, error) {
	return ssh.Dial("tcp", address, &ssh.ClientConfig{User: "root", Auth: []ssh.AuthMethod{ssh.PublicKeys(key)},
		HostKeyCallback: ssh.FixedHostKey(s.hostKey), Timeout: 10 * time.Second})
}

func (s *server) client(t *testing.T) *ssh.Client {
	t.Helper()
	c, err := s.dial(s.login)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func newSession(t *testing.T, c *ssh.Client) *ssh.Session {
	t.Helper()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestPeersAndUsersLogInAtTheirOwnAddresses(t *testing.T) {
	s := newServer(t)
	for _, tc := range []struct {
		who, address string
		key          ssh.Signer
		in           bool
	}{{"a peer among peers", s.peerAddress, s.peer, true}, {"a user among peers", s.peerAddress, s.login, false},
		{"a user", s.address, s.login, true}, {"a peer where the gateway comes in", s.address, s.peer, false}} {
		c, err := s.dialAt(tc.address, tc.key)
		if (err == nil) != tc.in {
			t.Errorf("%s: %v", tc.who, err)
		}
		if err == nil {
			_ = c.Close()
		}
	}
}

func TestOnlyTheKeysOfTheFileLogInAsItIsNow(t *testing.T) {
	s := newServer(t)
	stranger, _ := newSigner(t)
	if _, err := s.dial(stranger); err == nil {
		t.Fatal("a key that is not in the file logged in")
	}
	s.client(t)
	s.authorize(t, stranger)
	if _, err := s.dial(s.login); err == nil {
		t.Fatal("a key taken out of the file still logs in")
	}
	c, err := s.dial(stranger)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	if err := os.Remove(s.keys); err != nil {
		t.Fatal(err)
	}
	if _, err := s.dial(stranger); err == nil {
		t.Fatal("logged in without a file of keys")
	}
}

func TestACommandHasItsInputOutputAndStatus(t *testing.T) {
	s := newServer(t)
	c := s.client(t)
	t.Setenv("FROM_THE_IMAGE", "kept")

	var stdout, stderr bytes.Buffer
	sess := newSession(t, c)
	sess.Stdin, sess.Stdout, sess.Stderr = strings.NewReader("typed"), &stdout, &stderr
	err := sess.Run(`cat; echo " $FROM_THE_IMAGE $HOME"; echo bad >&2; exit 7`)
	var exit *ssh.ExitError
	if !errors.As(err, &exit) || exit.ExitStatus() != 7 {
		t.Fatalf("err = %v, want status 7", err)
	}
	if got := stdout.String(); !strings.HasPrefix(got, "typed kept /") || stderr.String() != "bad\n" {
		t.Fatalf("stdout %q, stderr %q", got, stderr.String())
	}

	if err := newSession(t, c).Run("kill -TERM $$"); !errors.As(err, &exit) || exit.Signal() != "TERM" {
		t.Fatalf("err = %v, want the signal TERM", err)
	}
}

// All output arrives, also far more than a channel's window, although the
// command ended long before it was read.
func TestALotOfOutputArrivesWhole(t *testing.T) {
	c := newServer(t).client(t)
	const size = 20 << 20
	out, err := newSession(t, c).Output(fmt.Sprintf("head -c %d /dev/zero", size))
	if err != nil || len(out) != size {
		t.Fatalf("%d bytes, %v", len(out), err)
	}
}

func TestWhatACommandLeavesBehindGoesOn(t *testing.T) {
	c := newServer(t).client(t)
	file := filepath.Join(t.TempDir(), "later")
	if err := newSession(t, c).Run("(sleep 0.5; echo done > " + file + ") > /dev/null 2>&1 < /dev/null &"); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, _ := os.ReadFile(file); string(b) == "done\n" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the background process ended with the connection")
		}
	}
}

func TestATerminal(t *testing.T) {
	c := newServer(t).client(t)
	sess := newSession(t, c)
	if err := sess.RequestPty("xterm-256color", 40, 100, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	sess.Stdout = &out
	in, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Shell(); err != nil {
		t.Fatal(err)
	}
	if err := sess.WindowChange(50, 120); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // the change has no answer
	// What stays in the background keeps the terminal open, not the session.
	if _, err := io.WriteString(in, "echo \"$TERM $(stty size) $(test -t 0 && echo tty)\"\nsleep 60 &\necho last-word; exit 3\n"); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- sess.Wait() }()
	select {
	case err = <-ended:
	case <-time.After(10 * time.Second):
		t.Fatalf("the session did not end with its shell: %q", out.String())
	}
	var exit *ssh.ExitError
	if !errors.As(err, &exit) || exit.ExitStatus() != 3 {
		t.Fatalf("err = %v, want status 3", err)
	}
	for _, want := range []string{"xterm-256color 50 120 tty", "last-word\r\nexit"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q: %q", want, out.String())
		}
	}
}

func TestALostTerminalHangsUpItsShell(t *testing.T) {
	c := newServer(t).client(t)
	file := filepath.Join(t.TempDir(), "hangup")
	sess := newSession(t, c)
	if err := sess.RequestPty("xterm", 40, 100, ssh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	if err := sess.Start("trap 'echo hup > " + file + "; exit' HUP; echo ready > " + file + "; while :; do sleep 0.1; done"); err != nil {
		t.Fatal(err)
	}
	wait := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if b, _ := os.ReadFile(file); string(b) == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("never saw %q", want)
			}
		}
	}
	wait("ready\n")
	_ = c.Close()
	wait("hup\n")
}

func TestFilesOverSFTP(t *testing.T) {
	c := newServer(t).client(t)
	files, err := sftp.NewClient(c)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	content := bytes.Repeat([]byte("0123456789abcdef"), 1<<16)
	name := filepath.Join(t.TempDir(), "model.bin")
	f, err := files.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(name); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("%d bytes arrived, %v", len(got), err)
	}
	if home, err := files.Getwd(); err != nil || home != own(passwdFile, os.Geteuid()).dir() {
		t.Fatalf("starts in %q, %v", home, err)
	}
}

func TestForwardsBothWays(t *testing.T) {
	c := newServer(t).client(t)
	hello := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "hello") })
	fetch := func(t *testing.T, dial func() (net.Conn, error)) {
		t.Helper()
		web := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{Dial: func(string, string) (net.Conn, error) { return dial() }, DisableKeepAlives: true}}
		res, err := web.Get("http://container/")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if body, err := io.ReadAll(res.Body); err != nil || string(body) != "hello" {
			t.Fatalf("body = %q, %v", body, err)
		}
	}
	socket := filepath.Join(t.TempDir(), "s")
	unix, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	inside := httptest.NewServer(hello)
	defer inside.Close()
	go func() { _ = http.Serve(unix, hello) }()
	defer unix.Close()

	t.Run("to a port", func(t *testing.T) {
		fetch(t, func() (net.Conn, error) { return c.Dial("tcp", inside.Listener.Addr().String()) })
	})
	t.Run("to a socket", func(t *testing.T) {
		fetch(t, func() (net.Conn, error) { return c.Dial("unix", socket) })
	})
	t.Run("to nothing", func(t *testing.T) {
		if conn, err := c.Dial("tcp", "127.0.0.1:1"); err == nil {
			_ = conn.Close()
			t.Fatal("connected to a closed port")
		}
	})
	for name, listen := range map[string]func() (net.Listener, error){
		"from a port":   func() (net.Listener, error) { return c.Listen("tcp", "127.0.0.1:0") },
		"from a socket": func() (net.Listener, error) { return c.ListenUnix(filepath.Join(t.TempDir(), "r")) },
	} {
		t.Run(name, func(t *testing.T) {
			l, err := listen()
			if err != nil {
				t.Fatal(err)
			}
			go func() { _ = http.Serve(l, hello) }()
			network, address := l.Addr().Network(), l.Addr().String()
			fetch(t, func() (net.Conn, error) { return net.Dial(network, address) })
			if err := l.Close(); err != nil {
				t.Fatal(err)
			}
			if conn, err := net.Dial(network, address); err == nil {
				_ = conn.Close()
				t.Fatal("still listening after the client cancelled it")
			}
		})
	}
}

func TestTheClientsAgentIsForwarded(t *testing.T) {
	s := newServer(t)
	c := s.client(t)
	keys := agent.NewKeyring()
	if err := keys.Add(agent.AddedKey{PrivateKey: s.private, Comment: "from-home"}); err != nil {
		t.Fatal(err)
	}
	if err := agent.ForwardToAgent(c, keys); err != nil {
		t.Fatal(err)
	}
	sess := newSession(t, c)
	if err := agent.RequestAgentForwarding(sess); err != nil {
		t.Fatal(err)
	}
	socket, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Start("echo $SSH_AUTH_SOCK; sleep 60"); err != nil {
		t.Fatal(err)
	}
	line := make([]byte, 256)
	n, err := socket.Read(line)
	if err != nil {
		t.Fatal(err)
	}
	path := strings.TrimSpace(string(line[:n]))
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	list, err := agent.NewClient(conn).List()
	if err != nil || len(list) != 1 || list[0].Comment != "from-home" {
		t.Fatalf("keys = %v, %v", list, err)
	}
	_ = c.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the socket outlived the connection")
		}
	}
}

func TestAccounts(t *testing.T) {
	file := filepath.Join(t.TempDir(), "passwd")
	if err := os.WriteFile(file, []byte("root:x:0:0:root:/root:/no/such/shell\nbad line\ndev:x:1234:100::/home/dev:/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if a := own(file, 1234); a.name != "dev" || a.gid != 100 || a.home != "/home/dev" || a.shell != "/bin/sh" {
		t.Errorf("dev = %+v", a)
	}
	if a := own(file, 0); a.name != "root" || (a.shell != "/bin/bash" && a.shell != "/bin/sh") {
		t.Errorf("root, whose shell the image lacks, = %+v", a)
	}
	t.Setenv("HOME", "")
	if a := own(file, 77); a.name != "77" || a.home != "/" || a.uid != 77 {
		t.Errorf("a user the image does not list = %+v", a)
	}
}
