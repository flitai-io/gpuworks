package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// computeContainerSite is a server with one open node of one card, its service
// running as on the leader, and accounts to act as.
type computeContainerSite struct {
	*tokenRig
	node uint
}

func newComputeContainerSite(t *testing.T, change ...func(*ccrow.Policy)) *computeContainerSite {
	t.Helper()
	rig := newTokenRig(t)
	site := &computeContainerSite{tokenRig: rig, node: openComputeContainerNode(t, rig.st)}
	if err := rig.st.SetNodeState("cc-node", store.NodeStateOnline); err != nil {
		t.Fatal(err)
	}
	p := ccrow.DefaultPolicy()
	p.Open = ccrow.OpenAll
	for _, f := range change {
		f(&p)
	}
	if err := rig.st.AuditedComputeContainers(fixtureAudit()).SetComputeContainerPolicy(p); err != nil {
		t.Fatal(err)
	}
	return site
}

// signIn is a session of a new account.
func (s *computeContainerSite) signIn(tenant store.TenantID, name, role string) string {
	s.t.Helper()
	u := &store.User{TenantID: tenant, Username: name, Role: role, PasswordHash: "x"}
	if err := s.st.DB().Create(u).Error; err != nil {
		s.t.Fatal(err)
	}
	token, err := managementSessionTestToken(s.t, s.st, s.signer, auth.Claims{UserID: u.ID, Username: name, Role: role, TenantID: uint(tenant)})
	if err != nil {
		s.t.Fatal(err)
	}
	return token
}

func (s *computeContainerSite) want(rec *httptest.ResponseRecorder, status int, code string) {
	s.t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != status || body.Code != code {
		s.t.Fatalf("answered %d %s, want %d %s: %s", rec.Code, body.Code, status, code, rec.Body)
	}
}

// create creates a container of cards cards, which must be accepted.
func (s *computeContainerSite) create(session, name string, cards int, wait bool) dto.ComputeContainer {
	s.t.Helper()
	rec := s.do(session, "POST", "/api/v1/compute-containers", fmt.Sprintf(`{"name":%q,"image":"ubuntu:24.04","gpu":{"model":"H100","count":%d},"wait":%v}`, name, cards, wait))
	return s.decode(rec, http.StatusCreated)
}

func (s *computeContainerSite) decode(rec *httptest.ResponseRecorder, status int) (cc dto.ComputeContainer) {
	s.t.Helper()
	if rec.Code != status {
		s.t.Fatalf("answered %d, want %d: %s", rec.Code, status, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cc); err != nil {
		s.t.Fatal(err)
	}
	return cc
}

// report has the node do what the server last asked of id.
func (s *computeContainerSite) report(id, state string) {
	s.t.Helper()
	cc, err := s.st.GetComputeContainerAcrossTenants(id)
	if err != nil {
		s.t.Fatal(err)
	}
	if cc.NodeID == 0 {
		cc.NodeID = s.node
	}
	reportComputeContainer(s.t, s.st, cc, state)
}

func TestTwoAccountsRaceForTheLastCard(t *testing.T) {
	site := newComputeContainerSite(t)
	sessions := []string{site.signIn(store.DefaultTenantID, "ann", "user"), site.signIn(store.DefaultTenantID, "bob", "user")}
	answers := make([]*httptest.ResponseRecorder, len(sessions))
	var wg sync.WaitGroup
	for i, session := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			answers[i] = site.do(session, "POST", "/api/v1/compute-containers", `{"name":"train","image":"ubuntu:24.04","gpu":{"model":"H100","count":1}}`)
		}()
	}
	wg.Wait()
	won, lost := answers[0], answers[1]
	if won.Code != http.StatusCreated {
		won, lost = lost, won
	}
	if cc := site.decode(won, http.StatusCreated); len(cc.GPU.Indexes) != 1 || cc.State != proto.ComputeContainerPending {
		t.Fatalf("the winner holds %v in state %s", cc.GPU.Indexes, cc.State)
	}
	site.want(lost, http.StatusConflict, "COMPUTE_CONTAINER_NO_FREE_CARDS")
	if _, total, err := site.st.ListComputeContainersAcrossTenants(ccrow.Filter{}); err != nil || total != 1 {
		t.Fatalf("%d containers are stored (%v), want the winner's only", total, err)
	}
}

func TestQuotaHoldsUnderConcurrentRequests(t *testing.T) {
	site := newComputeContainerSite(t, func(p *ccrow.Policy) { p.MaxComputeContainers = 2 })
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	codes := make([]int, 6)
	var wg sync.WaitGroup
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = site.do(ann, "POST", "/api/v1/compute-containers", fmt.Sprintf(`{"name":"w%d","image":"ubuntu:24.04","gpu":{"count":0}}`, i)).Code
		}()
	}
	wg.Wait()
	created := 0
	for _, code := range codes {
		if code == http.StatusCreated {
			created++
		} else if code != http.StatusConflict {
			t.Errorf("a request over the quota answered %d", code)
		}
	}
	if created != 2 {
		t.Fatalf("%d containers were created, the quota is 2", created)
	}
	site.want(site.do(ann, "POST", "/api/v1/compute-containers", `{"name":"more","image":"ubuntu:24.04","gpu":{"count":0}}`), http.StatusConflict, "COMPUTE_CONTAINER_QUOTA_EXCEEDED")
}

// A container that waits gets the card once its holder stopped, by the
// service's own loop.
func TestAWaitingContainerGetsTheCardThatComesFree(t *testing.T) {
	site := newComputeContainerSite(t)
	ann, bob := site.signIn(store.DefaultTenantID, "ann", "user"), site.signIn(store.DefaultTenantID, "bob", "user")
	holder := site.create(ann, "first", 1, false)
	waiter := site.create(bob, "second", 1, true)
	if waiter.State != proto.ComputeContainerWaiting || len(waiter.GPU.Indexes) != 0 || waiter.WaitDeadline == nil {
		t.Fatalf("the second container is %+v, want it waiting", waiter)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); computeContainersOn(site.st).Run(ctx, site.st.Bus) }()
	defer func() { cancel(); <-done }()

	site.report(holder.ID, proto.ComputeContainerRunning)
	site.decode(site.do(ann, "POST", "/api/v1/compute-containers/"+holder.ID+"/stop", ""), http.StatusOK)
	site.report(holder.ID, proto.ComputeContainerStopped)
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		cc := site.decode(site.do(bob, "GET", "/api/v1/compute-containers/"+waiter.ID, ""), http.StatusOK)
		if cc.State == proto.ComputeContainerPending && len(cc.GPU.Indexes) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the card came free and the waiting container is still %s", cc.State)
		}
	}
	site.want(site.do(ann, "POST", "/api/v1/compute-containers/"+holder.ID+"/start", `{}`), http.StatusConflict, "COMPUTE_CONTAINER_NO_FREE_CARDS")
}

func TestPublicPortsFollowThePolicy(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	cc := site.create(ann, "web", 0, false)
	ports := "/api/v1/compute-containers/" + cc.ID + "/ports"
	shown := site.decode(site.do(ann, "POST", ports, `{"port":7860}`), http.StatusOK)
	if len(shown.Ports) != 1 || shown.Ports[0].Visibility != ccrow.VisibilityPublic || shown.Ports[0].Protocol != ccrow.PortHTTP {
		t.Fatalf("a port added with defaults is %+v, want public http", shown.Ports)
	}
	p := ccrow.DefaultPolicy()
	p.Open, p.PublicPorts = ccrow.OpenAll, false
	if err := site.st.AuditedComputeContainers(fixtureAudit()).SetComputeContainerPolicy(p); err != nil {
		t.Fatal(err)
	}
	site.want(site.do(ann, "POST", ports, `{"port":7861}`), http.StatusForbidden, "COMPUTE_CONTAINER_PUBLIC_PORTS_OFF")
	shown = site.decode(site.do(ann, "POST", ports, `{"port":7861,"visibility":"private"}`), http.StatusOK)
	if len(shown.Ports) != 2 {
		t.Fatalf("ports = %+v", shown.Ports)
	}
}

// The wire of a container, key by key; its environment and passwords are not
// on it.
func TestComputeContainerWire(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	rec := site.do(ann, "POST", "/api/v1/compute-containers", `{"name":"train","image":"ubuntu:24.04","env":{"TOKEN":"s3cret-env"},"web_password":"s3cret-web","gpu":{"vendor":"nvidia","model":"H100","count":1},"ports":[{"port":8888,"name":"jupyter"}]}`)
	cc := site.decode(rec, http.StatusCreated)
	if strings.Contains(rec.Body.String(), "s3cret") {
		t.Fatalf("a secret is answered: %s", rec.Body)
	}
	if !proto.ValidComputeContainerID(cc.ID) {
		t.Fatalf("id = %q", cc.ID)
	}
	got := strings.ReplaceAll(strings.TrimSpace(rec.Body.String()), cc.ID, "ID")
	got = regexp.MustCompile(`"\d{4}-\d\d-\d\dT[^"]*"`).ReplaceAllString(got, `"TIME"`)
	got = regexp.MustCompile(`"owner_id":\d+`).ReplaceAllString(got, `"owner_id":N`)
	const want = `{"id":"ID","name":"train","owner_id":N,"owner":"ann","state":"pending","node_uuid":"cc-node","node":"cc-node","image":"ubuntu:24.04","template":"","gpu":{"vendor":"nvidia","model":"H100","count":1,"indexes":[0]},"cpu_millis":57600,"memory_bytes":247390116210,"volume":null,"mounts":[],"ports":[{"port":8888,"name":"jupyter","protocol":"http","visibility":"public","url":"","address":"","unavailable":"COMPUTE_CONTAINER_ENTRY_OFF"}],"snapshot":null,"ssh_command":"","ssh_config":"","system_disk_bytes":null,"unisolated":false,"queue_ahead":null,"wait_deadline":null,"idle_since":null,"idle_stop_at":null,"idle_stop_soon":false,"actions":["delete","edit_ports","stop"],"created_at":"TIME","started_at":null,"stopped_at":null}`
	if got != want {
		t.Fatalf("wire =\n%s\nwant\n%s", got, want)
	}
	var back dto.ComputeContainer
	if err := json.Unmarshal(rec.Body.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
}

// What the owner chose is what the node is told.
func TestTheNodeIsToldWhatTheOwnerChose(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	site.decode(site.do(ann, "POST", "/api/v1/compute-containers", `{"name":"train","image":"ubuntu:24.04","env":{"TOKEN":"abc"},"gpu":{"model":"H100","count":1}}`), http.StatusCreated)
	if rec := site.do(ann, "POST", "/api/v1/ssh-keys", `{"public_key":"`+testPublicKey+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("register a key: %d %s", rec.Code, rec.Body)
	}
	specs, network, err := computeContainersOn(site.st).NodeState(site.node)
	if err != nil || len(specs) != 1 || network == nil {
		t.Fatalf("the node is told %d containers, network %v (%v)", len(specs), network, err)
	}
	spec := specs[0]
	if spec.Image != "ubuntu:24.04" || spec.Env["TOKEN"] != "abc" || len(spec.GPUIndexes) != 1 || spec.CPUMillis <= 0 || spec.MemoryBytes <= 0 {
		t.Errorf("the node is told %+v", spec)
	}
	if !strings.Contains(strings.Join(spec.Access.AuthorizedKeys, "\n"), strings.Fields(testPublicKey)[1]) {
		t.Errorf("the owner's key is not among %v", spec.Access.AuthorizedKeys)
	}
}
