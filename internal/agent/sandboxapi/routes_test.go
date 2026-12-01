package sandboxapi

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

func TestCallsOutsideTheAllowlistAreRefusedInDockerShape(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := c.create("", nil)
	cases := []struct{ method, path string }{
		{http.MethodGet, "/info"},
		{http.MethodGet, "/v1.55/info"},
		{http.MethodGet, "/events"},
		{http.MethodGet, "/images/json"},
		{http.MethodDelete, "/images/python:3.11-slim"},
		{http.MethodPost, "/build"},
		{http.MethodPost, "/volumes/create"},
		{http.MethodGet, "/volumes"},
		{http.MethodPost, "/networks/create"},
		{http.MethodPost, "/v1.55/containers/" + id + "/kill"},
		{http.MethodPost, "/v1.55/containers/" + id + "/restart"},
		{http.MethodPost, "/v1.55/containers/" + id + "/attach"},
		{http.MethodPost, "/v1.55/containers/" + id + "/update"},
		{http.MethodPost, "/v1.55/containers/" + id + "/commit"},
		{http.MethodGet, "/v1.55/containers/" + id + "/export"},
		{http.MethodPost, "/v1.55/containers/" + id + "/json"},
		{http.MethodGet, "/v1.55/containers/" + id + "/start"},
		{http.MethodPost, "/v1.55/containers/prune"},
		{http.MethodPost, "/v1.55/exec/abc/kill"},
		{http.MethodPost, "/swarm/init"},
		{http.MethodGet, "/system/df"},
		{http.MethodPost, "/_ping"},
		{http.MethodGet, "/"},
		{http.MethodGet, "/v1.55"},
		{http.MethodGet, "/vX.1/version"},
	}
	before := len(h.docker.callLog())
	for _, tc := range cases {
		status, raw := c.call(tc.method, tc.path, nil)
		if status != http.StatusForbidden {
			t.Errorf("%s %s = %d %s, want 403", tc.method, tc.path, status, raw)
			continue
		}
		if msg := errorMessage(t, raw); !strings.Contains(msg, "not allowed") {
			t.Errorf("%s %s message %q", tc.method, tc.path, msg)
		}
	}
	if got := h.docker.callLog()[before:]; len(got) != 0 {
		t.Fatalf("refused calls reached the daemon: %v", got)
	}
}

func TestVersionPrefixIsAcceptedAndKept(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	if raw := c.mustCall(http.MethodGet, "/_ping", nil, 200); string(raw) != "OK" {
		t.Fatalf("ping = %q", raw)
	}
	c.mustCall(http.MethodHead, "/v1.55/_ping", nil, 200)
	raw := c.mustCall(http.MethodGet, "/version", nil, 200)
	var v struct{ ApiVersion string }
	if json.Unmarshal(raw, &v); v.ApiVersion != "1.55" {
		t.Fatalf("version = %s", raw)
	}
	c.mustCall(http.MethodGet, "/v1.41/version", nil, 200)
	raw = c.mustCall(http.MethodGet, "/v1.55/images/python:3.12/json", nil, 404)
	if msg := errorMessage(t, raw); msg != "No such image: python:3.12" {
		t.Fatalf("image 404 message %q", msg)
	}
	c.mustCall(http.MethodGet, "/v1.55/images/python:3.11-slim/json", nil, 200)
	c.mustCall(http.MethodGet, "/v1.55/images/..%2Fcontainers/json", nil, 400)
	for _, want := range []string{"HEAD /v1.55/_ping", "GET /v1.41/version", "GET /v1.55/images/python:3.12/json"} {
		if !h.docker.called(want) {
			t.Errorf("daemon never saw %q: %v", want, h.docker.callLog())
		}
	}
}

func TestContainerLifecycleThroughTheEndpoint(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := c.create("sandbox-x1", nil)
	c.mustCall(http.MethodGet, "/v1.55/containers/sandbox-x1/json", nil, 200)
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id[:12]+"/start", nil, 204)
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/start", nil, 304)
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/resize?h=24&w=80", nil, 200)
	logs := c.mustCall(http.MethodGet, "/v1.55/containers/"+id+"/logs?stdout=1", nil, 200)
	if !bytes.Contains(logs, []byte("hello from sandbox-x1")) {
		t.Fatalf("logs = %q", logs)
	}
	status, raw := c.call(http.MethodDelete, "/v1.55/containers/"+id, nil)
	if status != http.StatusConflict || !strings.Contains(errorMessage(t, raw), "container is running") {
		t.Fatalf("delete running = %d %s", status, raw)
	}
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/stop?t=10", nil, 204)
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/wait", nil, 200)
	c.mustCall(http.MethodDelete, "/v1.55/containers/"+id+"?v=False&link=False&force=True", nil, 204)
	raw = c.mustCall(http.MethodGet, "/v1.55/containers/"+id+"/json", nil, 404)
	if msg := errorMessage(t, raw); msg != "No such container: "+id {
		t.Fatalf("gone message %q", msg)
	}
	// The endpoint addressed the daemon by full ID whatever the app used.
	if !h.docker.called("POST /v1.55/containers/" + id + "/start") {
		t.Fatalf("start was not forwarded by full ID: %v", h.docker.callLog())
	}
}

func TestArchiveUploadDownloadAndStat(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	id := c.create("", nil)
	c.mustCall(http.MethodPost, "/v1.55/containers/"+id+"/start", nil, 204)
	var tb bytes.Buffer
	tw := tar.NewWriter(&tb)
	script := []byte("print('hi')\n")
	_ = tw.WriteHeader(&tar.Header{Name: "exec_script.py", Mode: 0o644, Size: int64(len(script))})
	_, _ = tw.Write(script)
	_ = tw.Close()
	c.mustCall(http.MethodPut, "/v1.55/containers/"+id+"/archive?path=/tmp", tb.Bytes(), 200)
	raw := c.mustCall(http.MethodPut, "/v1.55/containers/"+id+"/archive?path=/nope", tb.Bytes(), 404)
	if !strings.Contains(errorMessage(t, raw), "Could not find the file /nope") {
		t.Fatalf("missing dir message %s", raw)
	}

	req, _ := http.NewRequest(http.MethodHead, "http://docker/v1.55/containers/"+id+"/archive?path=/tmp/exec_script.py", nil)
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	stat, _ := base64.StdEncoding.DecodeString(resp.Header.Get("X-Docker-Container-Path-Stat"))
	if resp.StatusCode != 200 || !strings.Contains(string(stat), `"size":12`) {
		t.Fatalf("HEAD archive = %d stat %s", resp.StatusCode, stat)
	}

	raw = c.mustCall(http.MethodGet, "/v1.55/containers/"+id+"/archive?path=/tmp/exec_script.py", nil, 200)
	tr := tar.NewReader(bytes.NewReader(raw))
	hdr, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(tr)
	if hdr.Name != "exec_script.py" || !bytes.Equal(got, script) {
		t.Fatalf("archive round trip = %s %q", hdr.Name, got)
	}
}

func TestOtherContainersAreInvisible(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	other := h.docker.addContainer("sandbox-b", map[string]string{proto.SandboxLabel: appB}, true)
	plain := h.docker.addContainer("gpuworks-qwen", nil, true)
	h.docker.addContainer("gwapp-"+appA, map[string]string{"ai.gpuworks.app-instance-owner": appA}, true)
	for _, ref := range []string{other.ID, other.ID[:12], "sandbox-b", plain.ID, "gpuworks-qwen", "gwapp-" + appA} {
		for _, call := range []struct{ method, action string }{
			{http.MethodGet, "/json"}, {http.MethodPost, "/start"}, {http.MethodPost, "/stop"},
			{http.MethodPost, "/wait"}, {http.MethodGet, "/logs"}, {http.MethodGet, "/archive?path=/tmp"},
			{http.MethodPut, "/archive?path=/tmp"}, {http.MethodPost, "/exec"}, {http.MethodDelete, ""},
			{http.MethodPost, "/resize"},
		} {
			path := "/v1.55/containers/" + ref + call.action
			body := any(nil)
			if call.action == "/exec" {
				body = map[string]any{"Cmd": []string{"id"}}
			}
			status, raw := c.call(call.method, path, body)
			if status != http.StatusNotFound || errorMessage(t, raw) != "No such container: "+ref {
				t.Fatalf("%s %s = %d %s, want 404 No such container", call.method, path, status, raw)
			}
		}
	}
	for _, bad := range []string{"..", "-x"} {
		c.mustCall(http.MethodGet, "/v1.55/containers/"+bad+"/json", nil, 404)
	}
	c.mustCall(http.MethodGet, "/v1.55/containers/a%2Fb/json", nil, 403)
	if h.docker.containerCount() != 3 {
		t.Fatalf("a foreign container was removed")
	}
	for _, call := range h.docker.callLog() {
		if strings.HasPrefix(call, "GET ") && strings.Contains(call, "/json") {
			continue
		}
		if strings.Contains(call, other.ID) || strings.Contains(call, plain.ID) {
			t.Fatalf("a call on a foreign container reached the daemon: %s", call)
		}
	}
}

func TestContainerListHoldsOnlyTheInstancesContainers(t *testing.T) {
	h := newHarness(t)
	a := h.start(appA, nil)
	b := h.start(appB, nil)
	idA := a.create("", map[string]any{"Image": "python:3.11-slim", "Labels": map[string]string{"role": "judge"}})
	a.create("", nil)
	idB := b.create("", nil)
	h.docker.addContainer("unlabelled", nil, true)

	list := func(c *client, query string) []string {
		raw := c.mustCall(http.MethodGet, "/v1.55/containers/json"+query, nil, 200)
		var out []struct{ Id string }
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("list %s: %v", raw, err)
		}
		var ids []string
		for _, o := range out {
			ids = append(ids, o.Id)
		}
		return ids
	}
	if got := list(a, "?all=1"); len(got) != 2 {
		t.Fatalf("app A sees %v", got)
	}
	if got := list(a, "?all=1&filters="+url.QueryEscape(`{"label":["role=judge"]}`)); len(got) != 1 || got[0] != idA {
		t.Fatalf("app A filtered = %v", got)
	}
	if got := list(a, "?all=1&filters="+url.QueryEscape(`{"label":{"role=judge":true}}`)); len(got) != 1 || got[0] != idA {
		t.Fatalf("legacy filter = %v", got)
	}
	// Asking for another instance's label still ANDs with our own.
	if got := list(a, "?all=1&filters="+url.QueryEscape(`{"label":["`+proto.SandboxLabel+`=`+appB+`"]}`)); len(got) != 0 {
		t.Fatalf("app A reached app B's containers: %v", got)
	}
	if got := list(b, "?all=true"); len(got) != 1 || got[0] != idB {
		t.Fatalf("app B sees %v", got)
	}
	if got := list(a, ""); len(got) != 0 {
		t.Fatalf("running-only list = %v", got)
	}
	status, raw := a.call(http.MethodGet, "/v1.55/containers/json?filters=notjson", nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad filters = %d %s", status, raw)
	}
	errorMessage(t, raw)
	status, _ = a.call(http.MethodGet, "/v1.55/containers/json?filters="+url.QueryEscape(`{"label":42}`), nil)
	if status != http.StatusBadRequest {
		t.Fatalf("bad filter value = %d", status)
	}
}

func TestImagesCreateIsPulledByTheNode(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	h.puller.lines = []string{"3.11-slim: Pulling from library/python", "Pull complete", ""}
	raw := c.mustCall(http.MethodPost, "/v1.55/images/create?tag=3.11-slim&fromImage=python", nil, 200)
	dec := json.NewDecoder(bytes.NewReader(raw))
	var msgs []map[string]any
	for {
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			break
		}
		msgs = append(msgs, m)
	}
	if len(msgs) != 3 || msgs[0]["status"] != "3.11-slim: Pulling from library/python" || msgs[2]["status"] != "Status: Downloaded newer image for python:3.11-slim" {
		t.Fatalf("progress stream = %s", raw)
	}
	if got := h.puller.pulled(); len(got) != 1 || got[0] != "python:3.11-slim" {
		t.Fatalf("puller got %v", got)
	}
	if h.docker.called("images/create") {
		t.Fatalf("the daemon pulled by itself")
	}

	// Failure before any progress: a plain Docker error.
	h.puller.lines, h.puller.err = nil, errPull
	raw = c.mustCall(http.MethodPost, "/v1.55/images/create?fromImage=ghcr.io/org/tool&tag=v1", nil, 500)
	if msg := errorMessage(t, raw); !strings.Contains(msg, "ghcr.io/org/tool:v1") || !strings.Contains(msg, "manifest unknown") {
		t.Fatalf("pull failure message %q", msg)
	}
	// Failure after progress: Docker's in-stream error.
	h.puller.lines = []string{"v1: Pulling from org/tool"}
	raw = c.mustCall(http.MethodPost, "/v1.55/images/create?fromImage=ghcr.io/org/tool&tag=v1", nil, 200)
	if !bytes.Contains(raw, []byte(`"errorDetail":{"message":"pull ghcr.io/org/tool:v1: manifest unknown"}`)) || !bytes.Contains(raw, []byte(`"error":"pull`)) {
		t.Fatalf("in-stream error = %s", raw)
	}

	c.mustCall(http.MethodPost, "/v1.55/images/create?fromSrc=-", nil, 403)
	c.mustCall(http.MethodPost, "/v1.55/images/create", nil, 400)
	c.mustCall(http.MethodPost, "/v1.55/images/create?fromImage=python:3.11&tag=x", nil, 400)

	h.p.Stop(appA)
	np := New(h.state, h.docker.socket, nil, nil)
	t.Cleanup(func() { _ = np.Stop(appA) })
	dir, err := np.Start(appA, nil)
	if err != nil {
		t.Fatal(err)
	}
	nc := newClient(t, dir+"/"+SocketName)
	nc.mustCall(http.MethodPost, "/v1.55/images/create?fromImage=python", nil, 503)
}

func TestPullRef(t *testing.T) {
	cases := []struct {
		from, tag, want string
		ok              bool
	}{
		{"python", "3.11-slim", "python:3.11-slim", true},
		{"python", "", "python:latest", true},
		{"python:3.11", "", "python:3.11", true},
		{"localhost:5000/org/img", "", "localhost:5000/org/img:latest", true},
		{"localhost:5000/org/img", "v2", "localhost:5000/org/img:v2", true},
		{"python", "sha256:" + strings.Repeat("a", 64), "python@sha256:" + strings.Repeat("a", 64), true},
		{"python@sha256:" + strings.Repeat("a", 64), "", "python@sha256:" + strings.Repeat("a", 64), true},
		{"python:3.11", "3.12", "", false},
		{"", "x", "", false},
		{"a/../b", "", "", false},
		{"py thon", "", "", false},
	}
	for _, tc := range cases {
		got, ok := pullRef(tc.from, tc.tag)
		if got != tc.want || ok != tc.ok {
			t.Errorf("pullRef(%q,%q) = %q,%t want %q,%t", tc.from, tc.tag, got, ok, tc.want, tc.ok)
		}
	}
}

func TestUpstreamUnavailableIsA502(t *testing.T) {
	h := newHarness(t)
	c := h.start(appA, nil)
	h.docker.srv.Close()
	for _, p := range []string{"/_ping", "/v1.55/containers/abc/json"} {
		status, raw := c.call(http.MethodGet, p, nil)
		if status != http.StatusBadGateway || !strings.Contains(errorMessage(t, raw), "docker daemon unavailable") {
			t.Fatalf("%s with daemon gone = %d %s", p, status, raw)
		}
	}
	status, _ := c.call(http.MethodPost, "/v1.55/containers/create", map[string]any{"Image": "python:3.11-slim"})
	if status != http.StatusBadGateway {
		t.Fatalf("create with daemon gone = %d", status)
	}
}
