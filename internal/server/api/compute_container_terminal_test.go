package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// shells are an agent's terminals: each echoes, and is kept to be asked what
// it was opened for.
type shells struct {
	mu   sync.Mutex
	refs []string
}

func (s *shells) open(node, target, ref string, rows, cols uint16, grace int) (net.Conn, error) {
	s.mu.Lock()
	s.refs = append(s.refs, node+" "+target+" "+ref)
	s.mu.Unlock()
	near, far := net.Pipe()
	go func() {
		defer far.Close()
		for r := proto.NewTermFrameReader(far); ; {
			f, err := r.Next()
			if err != nil {
				return
			}
			if f.Type == proto.TermData && proto.WriteTermData(far, f.Payload) != nil {
				return
			}
		}
	}()
	return near, nil
}

func dialShell(t *testing.T, srv *httptest.Server, session, id string) (*websocket.Conn, *http.Response) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/compute-containers/"+id+"/terminal?rows=40&cols=120",
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + session}}})
	if err != nil {
		return nil, resp
	}
	t.Cleanup(func() { _ = c.CloseNow() })
	return c, resp
}

func TestATerminalIntoAContainer(t *testing.T) {
	site := newComputeContainerSite(t)
	computeContainerDoors(site.tokenRig)
	agent := &shells{}
	site.deps.Terminal.Open = agent.open
	site.h = Router(site.deps)
	srv := httptest.NewServer(site.h)
	defer srv.Close()
	ann, bob := site.signIn(store.DefaultTenantID, "ann", "user"), site.signIn(store.DefaultTenantID, "bob", "user")
	cc := site.create(ann, "train", 0, false)

	refused := func(name, session string, status int, code string) {
		t.Helper()
		rec := site.do(session, "GET", "/api/v1/compute-containers/"+cc.ID+"/terminal", "")
		if rec.Code != status || !strings.Contains(rec.Body.String(), code) {
			t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body, status, code)
		}
	}
	refused("before it runs", ann, 409, "COMPUTE_CONTAINER_STATE_CONFLICT")
	site.report(cc.ID, proto.ComputeContainerRunning)
	refused("another account", bob, 404, "COMPUTE_CONTAINER_NOT_FOUND")
	refused("an account of another tenant", site.signIn(site.lab(), "eve", "user"), 404, "COMPUTE_CONTAINER_NOT_FOUND")
	refused("a platform token", site.mint(store.PlatformTokenWrite), 403, "PLATFORM_TOKEN_NOT_ALLOWED")
	if len(agent.refs) != 0 {
		t.Fatalf("a refused request reached the node: %v", agent.refs)
	}

	// A plain GET says that one can be opened, and opens none.
	if rec := site.do(ann, "GET", "/api/v1/compute-containers/"+cc.ID+"/terminal", ""); rec.Code != http.StatusNoContent || len(agent.refs) != 0 {
		t.Fatalf("asked beforehand: %d %s, opened %v", rec.Code, rec.Body, agent.refs)
	}

	c, _ := dialShell(t, srv, ann, cc.ID)
	if c == nil {
		t.Fatal("the owner is refused")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, []byte("nvidia-smi\r")); err != nil {
		t.Fatal(err)
	}
	if typ, data, err := c.Read(ctx); err != nil || typ != websocket.MessageBinary || string(data) != "nvidia-smi\r" {
		t.Fatalf("echo %v %q %v", typ, data, err)
	}
	if agent.refs[0] != "cc-node container "+cc.ID {
		t.Fatalf("opened %q", agent.refs)
	}
	if admin, _ := dialShell(t, srv, site.session, cc.ID); admin == nil {
		t.Error("the administrator is refused")
	}

	// The command guard's cooldown covers a container as it does a node, for
	// the account it is on alone.
	tracker := site.deps.Terminal.Sessions.Guard().Tracker()
	tracker.RecordViolation(cc.OwnerID, "cc-node", false)
	refused("under cooldown", ann, 429, "WEBTERM_GUARD_COOLDOWN")
	if rec := site.do(site.session, "GET", "/api/v1/compute-containers/"+cc.ID+"/terminal", ""); rec.Code != http.StatusNoContent {
		t.Errorf("another account's cooldown stops the administrator: %d %s", rec.Code, rec.Body)
	}
	tracker.ClearCooldown(cc.OwnerID)

	// Disabling the account ends its shell, and says why.
	if _, err := site.st.DisableUser(fixtureAudit(), cc.OwnerID); err != nil {
		t.Fatal(err)
	}
	_, data, err := c.Read(ctx)
	var end termServerMsg
	if err != nil || json.Unmarshal(data, &end) != nil || end.Type != "exit" || end.Cause == nil || end.Cause.Code != ErrorTerminalAccessEnded {
		t.Fatalf("after the account was disabled: %s %v", data, err)
	}

	if err := site.st.SetSetting(store.SettingTerminalPolicy, `{"enabled":false}`); err != nil {
		t.Fatal(err)
	}
	refused("switched off", site.session, 403, "disabled")
}

func TestOpeningAPort(t *testing.T) {
	site := newComputeContainerSite(t)
	ann, bob := site.signIn(store.DefaultTenantID, "ann", "user"), site.signIn(store.DefaultTenantID, "bob", "user")
	cc := site.create(ann, "train", 0, false)
	path := "/api/v1/compute-containers/" + cc.ID
	for _, port := range []string{`{"port":8888}`, `{"port":7860,"visibility":"private"}`, `{"port":5432,"protocol":"tcp"}`} {
		site.decode(site.do(ann, "POST", path+"/ports", port), http.StatusOK)
	}
	site.want(site.do(ann, "POST", path+"/ports/8888/open", ""), 409, "COMPUTE_CONTAINER_STATE_CONFLICT")
	site.report(cc.ID, proto.ComputeContainerRunning)

	shown := map[int]dto.ComputeContainerPort{}
	for _, p := range site.decode(site.do(ann, "GET", path, ""), http.StatusOK).Ports {
		shown[p.Port] = p
	}
	if p := shown[8888]; p.URL != "https://8888-"+cc.ID+".apps.example.com/" || p.Visibility != "public" || p.Unavailable != "" {
		t.Errorf("shown %+v", p)
	}
	if p := shown[5432]; p.Address != "" || p.Unavailable != "COMPUTE_CONTAINER_ENTRY_OFF" {
		t.Errorf("shown %+v", p)
	}

	open := func(session, port string) (out dto.ComputeContainerPortOpen) {
		t.Helper()
		rec := site.do(session, "POST", path+"/ports/"+port+"/open", "")
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("open %s: %d %s", port, rec.Code, rec.Body)
		}
		return out
	}
	if got := open(ann, "8888"); got.URL != shown[8888].URL || got.Ticket != "" {
		t.Errorf("public: %+v", got)
	}
	enter := "https://7860-" + cc.ID + ".apps.example.com/.gpuworks/enter"
	for _, session := range []string{ann, site.session} {
		if got := open(session, "7860"); got.URL != enter || got.Ticket == "" {
			t.Errorf("private: %+v", got)
		}
	}
	site.want(site.do(bob, "POST", path+"/ports/7860/open", ""), 404, "COMPUTE_CONTAINER_NOT_FOUND")
	site.want(site.do(ann, "POST", path+"/ports/9999/open", ""), 404, "COMPUTE_CONTAINER_NOT_FOUND")
	site.want(site.do(ann, "POST", path+"/ports/5432/open", ""), 404, "COMPUTE_CONTAINER_NOT_FOUND")

	// One with a password: whoever is signed in to the console needs none.
	rec := site.do(ann, "PATCH", path+"/ports/7860", `{"visibility":"password","password":"open sesame"}`)
	if strings.Contains(rec.Body.String(), "sesame") || strings.Contains(rec.Body.String(), "argon2") {
		t.Errorf("the password is answered: %s", rec.Body)
	}
	for _, p := range site.decode(rec, http.StatusOK).Ports {
		if p.Port == 7860 && p.Visibility != ccrow.VisibilityPassword {
			t.Errorf("shown as %s", p.Visibility)
		}
	}
	if got := open(ann, "7860"); got.URL != enter || got.Ticket == "" {
		t.Errorf("with a password: %+v", got)
	}
	guard := func() (bool, bool) {
		t.Helper()
		public, hash, err := site.deps.ComputeContainers.(*computecontainer.Service).PortGuard(cc.ID, 7860)
		if err != nil {
			t.Fatal(err)
		}
		return public, auth.VerifyPassword("open sesame", hash)
	}
	if public, asks := guard(); public || !asks {
		t.Errorf("guarded by public=%v password=%v", public, asks)
	}
	site.want(site.do(ann, "PATCH", path+"/ports/7860", `{"visibility":"password"}`), 400, "COMPUTE_CONTAINER_REQUEST_INVALID")

	// Without public ports on the site, those declared so are private at once.
	p := site.st.ComputeContainerPolicy()
	p.PublicPorts = false
	if err := site.st.AuditedComputeContainers(fixtureAudit()).SetComputeContainerPolicy(p); err != nil {
		t.Fatal(err)
	}
	if got := open(ann, "8888"); got.Ticket == "" {
		t.Errorf("public ports are off: %+v", got)
	}
	if public, asks := guard(); public || asks {
		t.Errorf("public ports are off: public=%v password=%v", public, asks)
	}
	site.want(site.do(ann, "PATCH", path+"/ports/7860", `{"visibility":"password","password":"open sesame"}`), 403, "COMPUTE_CONTAINER_PUBLIC_PORTS_OFF")
	for _, p := range site.decode(site.do(ann, "GET", path, ""), http.StatusOK).Ports {
		if p.Protocol == ccrow.PortHTTP && p.Visibility != ccrow.VisibilityPrivate {
			t.Errorf("shown as %s", p.Visibility)
		}
	}
}
