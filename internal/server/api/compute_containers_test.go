package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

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
	const want = `{"id":"ID","name":"train","owner_id":N,"owner":"ann","state":"pending","node_uuid":"cc-node","node":"cc-node","image":"ubuntu:24.04","template":"","privileged":false,"gpu":{"vendor":"nvidia","model":"H100","count":1,"indexes":[0]},"cpu_millis":8000,"memory_bytes":85899345920,"volume":null,"mounts":[],"ports":[{"port":8888,"name":"jupyter","protocol":"http","visibility":"public","url":"","address":""}],"snapshot":null,"pull":null,"move":null,"ssh_keys":[],"network":{"mode":"site","allow_networks":[],"deny_networks":[]},"ssh_gateway":false,"ssh_command":"","ssh_config":"","system_disk_bytes":null,"unisolated":false,"program_exit_code":null,"limits_hidden":"","queue_ahead":null,"wait_deadline":null,"idle_since":null,"idle_stop_at":null,"idle_stop_soon":false,"actions":["delete","edit_ports","edit_ssh_keys","stop"],"created_at":"TIME","started_at":null,"stopped_at":null}`
	if got != want {
		t.Fatalf("wire =\n%s\nwant\n%s", got, want)
	}
	var back dto.ComputeContainer
	if err := json.Unmarshal(rec.Body.Bytes(), &back); err != nil {
		t.Fatal(err)
	}
}

// A container runs a program only for whoever asks for the image's or names one.
func TestAProgramRunsOnlyWhenAsked(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	for name, body := range map[string]string{"image": `"run_program":true`, "command": `"command":["serve"]`, "entrypoint": `"entrypoint":["/bin/sh","-c","serve"]`} {
		site.decode(site.do(ann, "POST", "/api/v1/compute-containers", `{"name":"`+name+`","image":"ubuntu:24.04",`+body+`,"gpu":{"count":0}}`), http.StatusCreated)
	}
	specs, _, err := computeContainersOn(site.st).NodeState(site.node)
	if err != nil || len(specs) != 3 {
		t.Fatalf("the node is told %d containers (%v)", len(specs), err)
	}
	for _, spec := range specs {
		if !spec.RunProgram {
			t.Errorf("%s does not run its program", spec.Name)
		}
	}
}

// Of the official images those with a web interface run it unless told not to,
// and a client that does not know them needs no rule of its own.
func TestAnOfficialImageRunsItsWebInterfaceUnlessToldNotTo(t *testing.T) {
	site := newComputeContainerSite(t)
	ann, bob := site.signIn(store.DefaultTenantID, "ann", "user"), site.signIn(store.DefaultTenantID, "bob", "user")
	var offers dto.ComputeContainerOffers
	if err := json.Unmarshal(site.do(ann, "GET", "/api/v1/compute-containers/offers", "").Body.Bytes(), &offers); err != nil || len(offers.Images) == 0 {
		t.Fatalf("%d official images (%v)", len(offers.Images), err)
	}
	want := map[string]bool{}
	for _, image := range offers.Images {
		byDefault, told := image.ID+"-default", image.ID+"-told"
		want[byDefault], want[told] = image.WebPort != 0, false
		site.decode(site.do(ann, "POST", "/api/v1/compute-containers", `{"name":"`+byDefault+`","image":"`+image.Image+`","gpu":{"count":0}}`), http.StatusCreated)
		site.decode(site.do(bob, "POST", "/api/v1/compute-containers", `{"name":"`+told+`","image":"`+image.Image+`","run_program":false,"gpu":{"count":0}}`), http.StatusCreated)
	}
	specs, _, err := computeContainersOn(site.st).NodeState(site.node)
	if err != nil || len(specs) != len(want) {
		t.Fatalf("the node is told %d containers of %d (%v)", len(specs), len(want), err)
	}
	for _, spec := range specs {
		if spec.RunProgram != want[spec.Name] {
			t.Errorf("%s runs its program: %v", spec.Name, spec.RunProgram)
		}
	}
}

// What the owner chose is what the node is told.
func TestTheNodeIsToldWhatTheOwnerChose(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	rec := site.do(ann, "POST", "/api/v1/ssh-keys", `{"public_key":"`+testPublicKey+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("register a key: %d %s", rec.Code, rec.Body)
	}
	site.decode(site.do(ann, "POST", "/api/v1/compute-containers", `{"name":"train","image":"ubuntu:24.04","env":{"TOKEN":"abc"},"ssh_key_ids":[`+answeredID(t, rec)+`],"gpu":{"model":"H100","count":1}}`), http.StatusCreated)
	specs, network, err := computeContainersOn(site.st).NodeState(site.node)
	if err != nil || len(specs) != 1 || network == nil {
		t.Fatalf("the node is told %d containers, network %v (%v)", len(specs), network, err)
	}
	spec := specs[0]
	if spec.Image != "ubuntu:24.04" || spec.Env["TOKEN"] != "abc" || len(spec.GPUIndexes) != 1 || spec.CPUMillis <= 0 || spec.MemoryBytes <= 0 {
		t.Errorf("the node is told %+v", spec)
	}
	if spec.RunProgram {
		t.Error("the image's program runs although nobody asked for it")
	}
	if _, err := ssh.ParsePrivateKey([]byte(spec.Access.SSHHostKey)); err != nil {
		t.Errorf("the container's host key: %v", err)
	}
	if !strings.Contains(strings.Join(spec.Access.AuthorizedKeys, "\n"), strings.Fields(testPublicKey)[1]) {
		t.Errorf("the owner's key is not among %v", spec.Access.AuthorizedKeys)
	}
}

func TestAnImageSaysWhatItRuns(t *testing.T) {
	site := newComputeContainerSite(t)
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	const route = "/api/v1/compute-containers/image-program"
	if rec := site.do(ann, "POST", route, `{"image":"ubuntu:24.04"}`); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"command":"/entry serve --port=80"}` {
		t.Fatalf("answered %d %s", rec.Code, rec.Body)
	}
	site.want(site.do(ann, "POST", route, `{"image":""}`), http.StatusBadRequest, "COMPUTE_CONTAINER_REQUEST_INVALID")
}

func TestAnImageIsNotReadWithoutAnOpenNode(t *testing.T) {
	site := newComputeContainerSite(t, func(p *ccrow.Policy) { p.Open = ccrow.OpenNone })
	rec := site.do(site.signIn(store.DefaultTenantID, "ann", "user"), "POST", "/api/v1/compute-containers/image-program", `{"image":"ubuntu:24.04"}`)
	site.want(rec, http.StatusConflict, "COMPUTE_CONTAINER_IMAGE_UNREAD")
}

func TestOffersSayWhatTheSiteAllows(t *testing.T) {
	site := newComputeContainerSite(t, func(p *ccrow.Policy) {
		p.PublicPorts, p.MaxKeepHours, p.CPUOnlyMillis, p.CPUOnlyMemoryBytes = false, 12, 4000, 16<<30
	})
	ann := site.signIn(store.DefaultTenantID, "ann", "user")
	rec := site.do(ann, "GET", "/api/v1/compute-containers/offers", "")
	const want = `"usable_nodes":1,"privileged":null,"cpu_only":{"cpu_millis":4000,"memory_bytes":17179869184},"max_cpu_only":{"cpu_millis":8000,"memory_bytes":34359738368},"public_ports":false,"max_keep_hours":12,"volume_limit_bytes":214748364800,"volume_hard_limit":true,"images":[{"id":"torch","image":"gpuworks/gpuworks-compute-container:torch2.13.0-cuda12.9-r1","web_port":8888,"run_program":true,"vendor":"nvidia"},`
	if body := rec.Body.String(); rec.Code != http.StatusOK || !strings.HasPrefix(body, `{"items":[{"vendor":"nvidia","model":"H100"`) || !strings.Contains(body, want) {
		t.Fatalf("offers = %d %s", rec.Code, body)
	}
}

func TestOffersCountTheNodesThatCanTakeAContainer(t *testing.T) {
	for open, want := range map[string]int{ccrow.OpenAll: 1, ccrow.OpenNone: 0} {
		t.Run(open, func(t *testing.T) {
			site := newComputeContainerSite(t, func(p *ccrow.Policy) { p.Open = open })
			rec := site.do(site.signIn(store.DefaultTenantID, "ann", "user"), "GET", "/api/v1/compute-containers/offers", "")
			var got struct {
				UsableNodes *int `json:"usable_nodes"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.UsableNodes == nil || *got.UsableNodes != want {
				t.Errorf("offers = %d %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestTheListTakesTextAndStates(t *testing.T) {
	site := newComputeContainerSite(t)
	ann, bob := site.signIn(store.DefaultTenantID, "ann", "user"), site.signIn(store.DefaultTenantID, "bob", "user")
	train := site.create(ann, "train", 0, false)
	site.create(ann, "eval", 0, false)
	site.create(bob, "train", 0, false)
	for query, total := range map[string]int64{"q=TRAI": 1, "q=train&state=pending,running": 1, "state=pending,running": 2, "q=none": 0} {
		rec := site.do(ann, "GET", "/api/v1/compute-containers?"+query, "")
		var page dto.ComputeContainerPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || rec.Code != http.StatusOK || page.Total != total {
			t.Errorf("%s: %d, total %d, want %d (%v)", query, rec.Code, page.Total, total, err)
		} else if strings.HasPrefix(query, "q=TRAI") && page.Items[0].ID != train.ID {
			t.Errorf("%s found %s", query, page.Items[0].ID)
		}
	}
	site.want(site.do(ann, "GET", "/api/v1/compute-containers?state=gone", ""), http.StatusBadRequest, "LIST_FILTER_INVALID")
}

// A change of the policy names only its fields. The variables it names replace
// the stored ones, and the answer says what became of the entry.
func TestAPolicyChangeNamesOnlyItsFields(t *testing.T) {
	site := newComputeContainerSite(t)
	admin := site.signIn(store.DefaultTenantID, "root", "admin")
	put := func(body string, status int) map[string]json.RawMessage {
		t.Helper()
		rec := site.do(admin, "PUT", "/api/v1/compute-container-policy", body)
		out := map[string]json.RawMessage{}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); rec.Code != status || err != nil {
			t.Fatalf("PUT %s = %d %s", body, rec.Code, rec.Body)
		}
		return out
	}
	put(`{"env":{"A":"1","B":"2"}}`, http.StatusOK)
	got := put(`{"env":{"B":"3"}}`, http.StatusOK)
	if string(got["env"]) != `{"B":"3"}` {
		t.Fatalf("env = %s", got["env"])
	}
	got = put(`{"entry":{"ssh_listen":["0.0.0.0:2222"],"ssh_address":"","http_listen":"","http_address":""}}`, http.StatusOK)
	if string(got["env"]) != `{"B":"3"}` || string(got["entry"]) != `{"ssh_listen":["0.0.0.0:2222"],"ssh_address":"","http_address":"","http_listen":"","tcp_listen":"","tcp_address":""}` {
		t.Fatalf("policy = env %s, entry %s", got["env"], got["entry"])
	}
	const state = `{"from_file":true,"ssh":null,"http":{"host":"*.apps.example.com","port":"","listening":true,"failures":[]},"tcp":null,"http_on_console_host":false,"suggested_ssh_listen":"0.0.0.0:2222","suggested_http_listen":"0.0.0.0:20000-20099","suggested_tcp_listen":"0.0.0.0:21000-21099"}`
	if string(got["entry_state"]) != state {
		t.Fatalf("entry_state = %s, want %s", got["entry_state"], state)
	}
	for repository, host := range map[string]string{
		"registry.example.com:5000/team/saved": "registry.example.com:5000",
		"index.docker.io/team/saved":           "docker.io", // as logins are keyed
		"":                                     "",
	} {
		got := put(fmt.Sprintf(`{"image_repository":%q}`, repository), http.StatusOK)
		if string(got["image_repository_login_host"]) != strconv.Quote(host) {
			t.Errorf("the login host of %q = %s, want %q", repository, got["image_repository_login_host"], host)
		}
	}
	if got := put(`{"entry":{"ssh_listen":["nonsense"]}}`, http.StatusBadRequest); string(got["code"]) != `"COMPUTE_CONTAINER_POLICY_INVALID"` {
		t.Fatalf("refusal = %v", got)
	}
}
