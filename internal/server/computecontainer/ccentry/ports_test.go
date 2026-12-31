package ccentry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
	"gpuworks.ai/gpuworks/internal/server/sshgateway"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/server/tunnelerr"
)

// webNode is node whose containers run a web server on port 8888.
type webNode struct {
	node
	web string
}

// refusal is how the hub says that a node refused.
type refusal string

func (r refusal) Error() string      { return string(r) }
func (r refusal) TunnelCode() string { return string(r) }

func (n webNode) OpenComputeContainerTunnel(_ context.Context, _, _ string, port int) (net.Conn, error) {
	switch port {
	case 8888:
		return net.Dial("tcp", n.web)
	case 7000:
		return nil, fmt.Errorf("open: %w", tunnelerr.ErrDataLaneUnavailable)
	}
	return nil, fmt.Errorf("open: %w", refusal(proto.ErrorComputeContainerPortRefused))
}

// A private port from the console's ticket to the program, over a real store,
// and what ends it.
func TestAPrivatePortFollowsTheConsoleLogin(t *testing.T) {
	s := newSite(t)
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "jupyter") }))
	defer web.Close()
	none := func() []int { return nil }
	doors := NewDoors(Config{File: serverconfig.ComputeContainers{HTTPAddress: "http://*.apps.example.com"}, ServerPorts: none, Master: "master",
		Accounts: s.st, Bus: s.st.Bus, Topics: []string{store.AccountStateTopic}, SettingsTopic: "setting", Log: slog.Default()})
	svc := computecontainer.New(computecontainer.Config{Store: s.st, InTenant: computecontainer.InTenant(s.st.InTenant), Nodes: webNode{web: web.Listener.Addr().String()},
		Metrics: noMetrics{}, Entry: doors, ServerPorts: none, HostKey: func(string) (string, error) { return "", nil }})
	doors.Open(svc)
	front := httptest.NewServer(doors.Wrap(http.NotFoundHandler()))
	defer front.Close()
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() { defer close(served); doors.Serve(ctx) }()
	defer func() { cancel(); <-served }()

	for _, p := range []int{8888, 7000, 9999} {
		if _, err := s.writes().AddComputeContainerPort(s.container, ccrow.Port{Port: p, Name: fmt.Sprint(p), Protocol: ccrow.PortHTTP, Visibility: ccrow.VisibilityPrivate}); err != nil {
			t.Fatal(err)
		}
	}
	user, err := s.st.UserByID(s.alice)
	if err != nil {
		t.Fatal(err)
	}
	_, sess, err := s.st.CreateManagementSession(ctx, store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), user, time.Hour, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	do := func(port int, method, path, cookie, body string) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequest(method, front.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = fmt.Sprintf("%d-%s.apps.example.com", port, s.container)
		req.Header.Set("Cookie", cookie)
		if body != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := http.DefaultTransport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp, string(b)
	}
	enter := func(port int) string {
		t.Helper()
		_, open, err := svc.OpenPort(computecontainer.CallerOf(must(s.st.ConsoleLoginAcrossTenants(ctx, sess.TokenHash))), sess.TokenHash, s.container, port)
		if err != nil {
			t.Fatal(err)
		}
		to, err := url.Parse(open.URL)
		if err != nil || to.Path != portgateway.EnterPath {
			t.Fatalf("opened %+v", open)
		}
		resp, _ := do(port, "POST", to.Path, "", url.Values{portgateway.TicketField: {open.Ticket}}.Encode())
		cookie, _, _ := strings.Cut(resp.Header.Get("Set-Cookie"), ";")
		if resp.StatusCode != http.StatusSeeOther || cookie == "" {
			t.Fatalf("entering %d: %d", port, resp.StatusCode)
		}
		return cookie
	}
	cookie := enter(8888)
	if resp, body := do(8888, "GET", "/", cookie, ""); resp.StatusCode != 200 || body != "jupyter" {
		t.Fatalf("signed in: %d %s", resp.StatusCode, body)
	}
	if resp, body := do(9999, "GET", "/", enter(9999), ""); resp.StatusCode != 502 || !strings.Contains(body, "nothing listens") {
		t.Errorf("a port without a program: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(7000, "GET", "/", enter(7000), ""); resp.StatusCode != 503 {
		t.Errorf("while the node reconnects: %d", resp.StatusCode)
	}
	if resp, _ := do(22, "GET", "/", cookie, ""); resp.StatusCode != 404 {
		t.Errorf("a port that is not declared: %d", resp.StatusCode)
	}
	if _, err := s.st.DisableUser(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"), s.alice); err != nil {
		t.Fatal(err)
	}
	if resp, _ := do(8888, "GET", "/", cookie, ""); resp.StatusCode != 403 {
		t.Errorf("a disabled account: %d", resp.StatusCode)
	}
	s.report(t, proto.ComputeContainerStopped)
}

func must[T any](v T, ok bool, err error) T {
	if err != nil || !ok {
		panic(errors.Join(err, errors.New("not signed in")))
	}
	return v
}

func TestAddressesOfPorts(t *testing.T) {
	run := ccrow.ComputeContainer{ID: "cc-0123456789ab", State: proto.ComputeContainerRunning}
	pool := serverconfig.HTTPEntry{Scheme: "https", PortPool: serverconfig.PortPool{Host: "fd00::5", First: 30000, Last: 30009}}
	http := ccrow.Port{Port: 8888, Protocol: ccrow.PortHTTP}
	held := http
	held.EntryPort = 30003
	for name, tc := range map[string]struct {
		entry         serverconfig.HTTPEntry
		cc            ccrow.ComputeContainer
		port          ccrow.Port
		address, code string
	}{
		"no entry":           {cc: run, port: http, code: "COMPUTE_CONTAINER_ENTRY_OFF"},
		"wildcard":           {serverconfig.HTTPEntry{Scheme: "https", Domain: "a.example", Port: "8443"}, run, http, "https://8888-cc-0123456789ab.a.example:8443/", ""},
		"pool":               {pool, run, held, "https://[fd00::5]:30003/", ""},
		"pool, none free":    {pool, run, http, "", "COMPUTE_CONTAINER_ENTRY_WAITING"},
		"stopped":            {pool, ccrow.ComputeContainer{State: proto.ComputeContainerStopped}, held, "", ""},
		"a port that is TCP": {pool, run, ccrow.Port{Port: 5432, Protocol: ccrow.PortTCP}, "", "COMPUTE_CONTAINER_ENTRY_OFF"},
	} {
		if address, code := (Addresses{HTTP: tc.entry}).Port(tc.cc, tc.port); address != tc.address || code != tc.code {
			t.Errorf("%s: %q %q, want %q %q", name, address, code, tc.address, tc.code)
		}
	}
}

func TestAddressesOfTCPPorts(t *testing.T) {
	run := ccrow.ComputeContainer{ID: "cc-0123456789ab", State: proto.ComputeContainerRunning}
	a := Addresses{TCP: serverconfig.PortPool{Host: "fd00::5", First: 21000, Last: 21009}}
	for name, tc := range map[string]struct {
		cc            ccrow.ComputeContainer
		entry         int
		address, code string
	}{
		"held":      {run, 21003, "[fd00::5]:21003", ""},
		"none free": {run, 0, "", "COMPUTE_CONTAINER_ENTRY_WAITING"},
		"stopped":   {ccrow.ComputeContainer{State: proto.ComputeContainerStopped}, 21003, "", ""},
	} {
		if address, code := a.Port(tc.cc, ccrow.Port{Port: 5432, Protocol: ccrow.PortTCP, EntryPort: tc.entry}); address != tc.address || code != tc.code {
			t.Errorf("%s: %q %q, want %q %q", name, address, code, tc.address, tc.code)
		}
	}
}

// A TCP port from the site's pool to the program, over a real store, and what
// ends it.
func TestATCPPortIsReachedThroughThePool(t *testing.T) {
	s := newSite(t)
	program, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer program.Close()
	go func() {
		for {
			c, err := program.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	none := func() []int { return nil }
	entry := freePort(t)
	doors := NewDoors(Config{File: serverconfig.ComputeContainers{TCPListen: fmt.Sprintf("127.0.0.1:%d", entry)}, ServerPorts: none, Master: "master",
		Accounts: s.st, Bus: s.st.Bus, Topics: []string{store.AccountStateTopic}, SettingsTopic: "setting", Log: slog.New(slog.DiscardHandler)})
	svc := computecontainer.New(computecontainer.Config{Store: s.st, InTenant: computecontainer.InTenant(s.st.InTenant), Nodes: webNode{web: program.Addr().String()},
		Metrics: noMetrics{}, Entry: doors, ServerPorts: none, HostKey: func(string) (string, error) { return "", nil }})
	doors.Open(svc)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() { defer close(served); doors.Serve(ctx) }()
	defer func() { cancel(); <-served }()
	if _, err := s.writes().AddComputeContainerPort(s.container, ccrow.Port{Port: 8888, Name: "db", Protocol: ccrow.PortTCP, Visibility: ccrow.VisibilityPublic}); err != nil {
		t.Fatal(err)
	}
	pools := doors.Pools()
	if len(pools) != 1 || pools[0].Protocol != ccrow.PortTCP {
		t.Fatalf("pools = %+v", pools)
	}
	if err := s.st.AssignComputeContainerEntryPortsAcrossTenants(pools[0]); err != nil {
		t.Fatal(err)
	}
	address := func() (string, string) {
		t.Helper()
		cc, err := s.st.GetComputeContainerAcrossTenants(s.container)
		if err != nil {
			t.Fatal(err)
		}
		shown, err := svc.Show(computecontainer.Caller{PlatformAdmin: true}, cc)
		if err != nil || len(shown) != 1 || len(shown[0].Ports) != 1 {
			t.Fatalf("shown %+v %v", shown, err)
		}
		return shown[0].Ports[0].Address, shown[0].Ports[0].Unavailable
	}
	at, _ := address()
	if at != fmt.Sprintf("127.0.0.1:%d", entry) {
		t.Fatalf("shown at %q", at)
	}
	answers := func(c net.Conn) bool {
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		_, _ = io.WriteString(c, "ping")
		got := make([]byte, 4)
		_, err := io.ReadFull(c, got)
		return err == nil && string(got) == "ping"
	}
	var conn net.Conn
	eventually(t, "it answers", func() bool {
		c, err := net.Dial("tcp", at)
		if err != nil {
			return false
		}
		conn = c
		return answers(c)
	})
	defer conn.Close()

	// A site that opens nothing without a login has no TCP ports outside.
	p := s.st.ComputeContainerPolicy()
	p.PublicPorts = false
	if err := s.st.AuditedComputeContainers(store.SystemAudit(store.AuditSourceSeed, "tests.prepare")).SetComputeContainerPolicy(p); err != nil {
		t.Fatal(err)
	}
	if at, code := address(); at != "" || code != "COMPUTE_CONTAINER_PUBLIC_PORTS_OFF" {
		t.Errorf("without public ports: %q %q", at, code)
	}
	if c, err := net.Dial("tcp", at); err == nil {
		if answers(c) {
			t.Error("without public ports it still answers")
		}
		_ = c.Close()
	}
	p.PublicPorts = true
	if err := s.st.AuditedComputeContainers(store.SystemAudit(store.AuditSourceSeed, "tests.prepare")).SetComputeContainerPolicy(p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.writes().RemoveComputeContainerPort(s.container, 8888); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the connection ends with the port", func() bool { return !answers(conn) })
}

// An SSH connection is recorded, with its audit event, for the account whose
// key it came with.
func TestAnSSHConnectionIsRecorded(t *testing.T) {
	s := newSite(t)
	fingerprint := sshkeys.Fingerprint(s.login(t, s.alice).PublicKey())
	access := SSHAccess{Accounts: s.st, Record: func(ctx context.Context, login auth.Claims, sess sshgateway.Session) (func(in, out int64), error) {
		return s.st.RecordSSHSession(ctx, store.SSHLogin{Account: login, Fingerprint: sess.Fingerprint, ClientAddr: sess.RemoteAddr}, sess.Container)
	}}
	sess := sshgateway.Session{Container: s.container, UserID: s.alice, Fingerprint: fingerprint, RemoteAddr: "10.0.0.9:5022"}
	ended, err := access.begin(t.Context(), sess)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := s.st.TerminalSessions(10)
	if err != nil || len(rows) != 1 || rows[0].Target != store.TerminalTargetSSH || rows[0].Ref != s.container || rows[0].Username != "alice" || rows[0].ClientIP != "10.0.0.9" || rows[0].EndedAt != nil {
		t.Fatalf("recorded %+v %v", rows, err)
	}
	var event struct{ Action, ActorName, ObjectKind, ObjectID, ClientAddr, CredentialRef string }
	if err := s.st.DB().Table("audit_events").Where("credential_ref = ?", fingerprint).Take(&event).Error; err != nil {
		t.Fatal(err)
	}
	if event.Action != "compute_containers.connect" || event.ActorName != "alice" || event.ObjectKind != "compute_container" || event.ObjectID != s.container || event.ClientAddr != "10.0.0.9" {
		t.Fatalf("event %+v", event)
	}
	ended(3, 4)
	if rows, _ = s.st.TerminalSessions(10); rows[0].EndedAt == nil || rows[0].BytesIn != 3 || rows[0].BytesOut != 4 {
		t.Fatalf("closed %+v", rows[0])
	}
	sess.UserID++
	if _, err := access.begin(t.Context(), sess); err == nil {
		t.Fatal("recorded for an account without the key")
	}
}
