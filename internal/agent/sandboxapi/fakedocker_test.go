package sandboxapi

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
)

// fakeDocker is a Docker Engine API (1.55) over a unix socket, faithful in
// what the endpoint relies on: the version prefix, error shape
// {"message":...}, name/ID-prefix resolution, label filters in both
// encodings, the NanoCpus/CpuQuota conflict, 409 on removing a running
// container, exec start's 101 hijack with Docker's raw stream framing, and
// archive's tar stream with X-Docker-Container-Path-Stat.
type fakeDocker struct {
	t      *testing.T
	socket string
	srv    *httptest.Server

	mu         sync.Mutex
	containers map[string]*fakeContainer
	execs      map[string]*fakeExec
	images     map[string]bool
	calls      []string // "METHOD path?query" as received
	creates    []map[string]any
	memory     int64
	down       bool
	// createGate, when set, holds every create until it is closed: like a
	// loaded dockerd, the create still completes after the caller gave up.
	createGate chan struct{}
}

type fakeContainer struct {
	ID         string
	Name       string
	Image      string
	Labels     map[string]string
	Running    bool
	HostConfig map[string]any
	Files      map[string][]byte
}

type fakeExec struct {
	ID          string
	ContainerID string
	Cmd         []string
	Running     bool
	ExitCode    int
}

var fakeVersionPrefix = regexp.MustCompile(`^/v[0-9]+\.[0-9]+(/.*)$`)

func newFakeDocker(t *testing.T) *fakeDocker {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "gwsbxd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	f := &fakeDocker{
		t:          t,
		socket:     filepath.Join(dir, "docker.sock"),
		containers: map[string]*fakeContainer{},
		execs:      map[string]*fakeExec{},
		images:     map[string]bool{"python:3.11-slim": true},
		memory:     100 << 20,
	}
	ln, err := net.Listen("unix", f.socket)
	if err != nil {
		t.Fatal(err)
	}
	f.srv = httptest.NewUnstartedServer(http.HandlerFunc(f.serve))
	f.srv.Listener = ln
	f.srv.Start()
	t.Cleanup(f.srv.Close)
	return f
}

func randomID() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func dockerErr(w http.ResponseWriter, status int, format string, args ...any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": fmt.Sprintf(format, args...)})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// addContainer puts a container straight into the daemon, as someone other
// than the endpoint would.
func (f *fakeDocker) addContainer(name string, labels map[string]string, running bool) *fakeContainer {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := &fakeContainer{ID: randomID(), Name: name, Image: "python:3.11-slim", Labels: labels, Running: running, Files: map[string][]byte{}}
	f.containers[c.ID] = c
	return c
}

func (f *fakeDocker) addExec(containerID string, cmd ...string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := &fakeExec{ID: randomID(), ContainerID: containerID, Cmd: cmd}
	f.execs[e.ID] = e
	return e.ID
}

func (f *fakeDocker) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeDocker) called(substr string) bool {
	for _, c := range f.callLog() {
		if strings.Contains(c, substr) {
			return true
		}
	}
	return false
}

func (f *fakeDocker) containerCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.containers)
}

func (f *fakeDocker) lastCreate() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.creates) == 0 {
		return nil
	}
	return f.creates[len(f.creates)-1]
}

// resolve finds a container by full ID, unique ID prefix or name, as the
// daemon does. Callers hold f.mu.
func (f *fakeDocker) resolve(ref string) *fakeContainer {
	if c, ok := f.containers[ref]; ok {
		return c
	}
	for _, c := range f.containers {
		if c.Name == strings.TrimPrefix(ref, "/") {
			return c
		}
	}
	var hit *fakeContainer
	for id, c := range f.containers {
		if strings.HasPrefix(id, ref) {
			if hit != nil {
				return nil
			}
			hit = c
		}
	}
	return hit
}

func (f *fakeDocker) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if m := fakeVersionPrefix.FindStringSubmatch(path); m != nil {
		path = m[1]
	}
	f.mu.Lock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	down := f.down
	f.mu.Unlock()
	if down {
		dockerErr(w, http.StatusInternalServerError, "daemon is shutting down")
		return
	}
	segs := strings.Split(strings.Trim(path, "/"), "/")
	switch {
	case path == "/_ping":
		w.Header().Set("Api-Version", "1.55")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if r.Method == http.MethodHead {
			return
		}
		_, _ = io.WriteString(w, "OK")
	case path == "/version" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"Version": "29.7.2", "ApiVersion": "1.55", "MinAPIVersion": "1.24", "Os": "linux", "Arch": "amd64"})
	case path == "/info" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"ID": "host-secret", "Containers": len(f.containers)})
	case path == "/images/create" && r.Method == http.MethodPost:
		writeJSON(w, 200, map[string]string{"status": "pulled by the daemon"})
	case len(segs) >= 3 && segs[0] == "images" && segs[len(segs)-1] == "json" && r.Method == http.MethodGet:
		name := strings.Join(segs[1:len(segs)-1], "/")
		f.mu.Lock()
		ok := f.images[name]
		f.mu.Unlock()
		if !ok {
			dockerErr(w, http.StatusNotFound, "No such image: %s", name)
			return
		}
		writeJSON(w, 200, map[string]any{"Id": "sha256:" + strings.Repeat("ab", 32), "RepoTags": []string{name}})
	case path == "/containers/create" && r.Method == http.MethodPost:
		f.create(w, r)
	case path == "/containers/json" && r.Method == http.MethodGet:
		f.list(w, r)
	case segs[0] == "containers" && len(segs) >= 2:
		f.containerOp(w, r, segs)
	case segs[0] == "exec" && len(segs) == 3:
		f.execOp(w, r, segs[1], segs[2])
	default:
		dockerErr(w, http.StatusNotFound, "page not found")
	}
}

func (f *fakeDocker) create(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		dockerErr(w, http.StatusBadRequest, "invalid JSON: %v", err)
		return
	}
	image, _ := body["Image"].(string)
	hc, _ := body["HostConfig"].(map[string]any)
	if hc != nil {
		if n, _ := asInt(hc["NanoCpus"]); n > 0 {
			if q, _ := asInt(hc["CpuQuota"]); q > 0 {
				dockerErr(w, http.StatusBadRequest, "Conflicting options: Nano CPUs and CPU Quota cannot both be set")
				return
			}
			if p, _ := asInt(hc["CpuPeriod"]); p > 0 {
				dockerErr(w, http.StatusBadRequest, "Conflicting options: Nano CPUs and CPU Period cannot both be set")
				return
			}
		}
	}
	labels := map[string]string{}
	if l, ok := body["Labels"].(map[string]any); ok {
		for k, v := range l {
			s, ok := v.(string)
			if !ok {
				dockerErr(w, http.StatusBadRequest, "json: cannot unmarshal %T into Go struct field Config.Labels of type string", v)
				return
			}
			labels[k] = s
		}
	}
	name := strings.TrimPrefix(r.URL.Query().Get("name"), "/")
	f.mu.Lock()
	gate := f.createGate
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, body)
	if !f.images[image] {
		dockerErr(w, http.StatusNotFound, "No such image: %s", image)
		return
	}
	if name == "" {
		name = "fake_" + randomID()[:8]
	}
	for _, c := range f.containers {
		if c.Name == name {
			dockerErr(w, http.StatusConflict, "Conflict. The container name \"/%s\" is already in use by container \"%s\". You have to remove (or rename) that container to be able to reuse that name.", name, c.ID)
			return
		}
	}
	c := &fakeContainer{ID: randomID(), Name: name, Image: image, Labels: labels, HostConfig: hc, Files: map[string][]byte{}}
	f.containers[c.ID] = c
	writeJSON(w, http.StatusCreated, map[string]any{"Id": c.ID, "Warnings": []string{}})
}

func (f *fakeDocker) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	all := q.Get("all") == "1" || q.Get("all") == "true"
	var labelFilters []string
	if raw := q.Get("filters"); raw != "" {
		var loose map[string]json.RawMessage
		if err := json.Unmarshal([]byte(raw), &loose); err != nil {
			dockerErr(w, http.StatusBadRequest, "invalid filter")
			return
		}
		for k, v := range loose {
			vals, err := filterValues(v)
			if err != nil {
				dockerErr(w, http.StatusBadRequest, "invalid filter '%s'", k)
				return
			}
			if k != "label" {
				dockerErr(w, http.StatusBadRequest, "invalid filter '%s'", k)
				return
			}
			labelFilters = vals
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []map[string]any{}
	ids := make([]string, 0, len(f.containers))
	for id := range f.containers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		c := f.containers[id]
		if !all && !c.Running {
			continue
		}
		match := true
		for _, lf := range labelFilters {
			k, v, hasV := strings.Cut(lf, "=")
			got, ok := c.Labels[k]
			if !ok || (hasV && got != v) {
				match = false
			}
		}
		if !match {
			continue
		}
		state := "exited"
		if c.Running {
			state = "running"
		}
		out = append(out, map[string]any{"Id": c.ID, "Names": []string{"/" + c.Name}, "Image": c.Image, "State": state, "Labels": c.Labels})
	}
	writeJSON(w, 200, out)
}

func (f *fakeDocker) containerOp(w http.ResponseWriter, r *http.Request, segs []string) {
	f.mu.Lock()
	c := f.resolve(segs[1])
	f.mu.Unlock()
	if c == nil {
		dockerErr(w, http.StatusNotFound, "No such container: %s", segs[1])
		return
	}
	action := ""
	if len(segs) > 2 {
		action = segs[2]
	}
	switch {
	case action == "" && r.Method == http.MethodDelete:
		f.mu.Lock()
		defer f.mu.Unlock()
		force := r.URL.Query().Get("force")
		if c.Running && force != "1" && !strings.EqualFold(force, "true") {
			dockerErr(w, http.StatusConflict, "cannot remove container \"/%s\": container is running: stop the container before removing or force remove", c.Name)
			return
		}
		delete(f.containers, c.ID)
		w.WriteHeader(http.StatusNoContent)
	case action == "json" && r.Method == http.MethodGet:
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, 200, map[string]any{
			"Id": c.ID, "Name": "/" + c.Name, "Image": "sha256:" + strings.Repeat("ab", 32),
			"State":      map[string]any{"Status": map[bool]string{true: "running", false: "created"}[c.Running], "Running": c.Running},
			"Config":     map[string]any{"Image": c.Image, "Labels": c.Labels},
			"HostConfig": c.HostConfig,
		})
	case action == "start" && r.Method == http.MethodPost:
		f.mu.Lock()
		defer f.mu.Unlock()
		if c.Running {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		c.Running = true
		w.WriteHeader(http.StatusNoContent)
	case action == "stop" && r.Method == http.MethodPost:
		f.mu.Lock()
		defer f.mu.Unlock()
		if !c.Running {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		c.Running = false
		w.WriteHeader(http.StatusNoContent)
	case action == "wait" && r.Method == http.MethodPost:
		writeJSON(w, 200, map[string]any{"StatusCode": 0})
	case action == "resize" && r.Method == http.MethodPost:
		w.WriteHeader(http.StatusOK)
	case action == "logs" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		w.WriteHeader(200)
		_, _ = w.Write(frame(1, []byte("hello from "+c.Name+"\n")))
	case action == "stats" && r.Method == http.MethodGet:
		f.mu.Lock()
		mem := f.memory
		f.mu.Unlock()
		writeJSON(w, 200, map[string]any{"memory_stats": map[string]any{"usage": mem + 10<<20, "stats": map[string]any{"inactive_file": 10 << 20}}})
	case action == "archive":
		f.archive(w, r, c)
	case action == "exec" && r.Method == http.MethodPost:
		var body struct{ Cmd []string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			dockerErr(w, http.StatusBadRequest, "invalid JSON: %v", err)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if !c.Running {
			dockerErr(w, http.StatusConflict, "container %s is not running", c.ID)
			return
		}
		if len(body.Cmd) == 0 {
			dockerErr(w, http.StatusBadRequest, "No exec command specified")
			return
		}
		e := &fakeExec{ID: randomID(), ContainerID: c.ID, Cmd: body.Cmd}
		f.execs[e.ID] = e
		writeJSON(w, http.StatusCreated, map[string]string{"Id": e.ID})
	default:
		dockerErr(w, http.StatusNotFound, "page not found")
	}
}

// frame is Docker's multiplexed stream framing (stdout = 1, stderr = 2).
func frame(stream byte, p []byte) []byte {
	h := make([]byte, 8)
	h[0] = stream
	binary.BigEndian.PutUint32(h[4:], uint32(len(p)))
	return append(h, p...)
}

var fakeDirs = map[string]bool{"/": true, "/tmp": true, "/sandbox": true}

func (f *fakeDocker) archive(w http.ResponseWriter, r *http.Request, c *fakeContainer) {
	p := r.URL.Query().Get("path")
	switch r.Method {
	case http.MethodPut:
		if !fakeDirs[p] {
			dockerErr(w, http.StatusNotFound, "Could not find the file %s in container %s", p, c.Name)
			return
		}
		tr := tar.NewReader(r.Body)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				dockerErr(w, http.StatusBadRequest, "Error processing tar file(exit status 1): unexpected EOF")
				return
			}
			data, _ := io.ReadAll(tr)
			f.mu.Lock()
			c.Files[filepath.Join(p, h.Name)] = data
			f.mu.Unlock()
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodGet, http.MethodHead:
		f.mu.Lock()
		data, ok := c.Files[p]
		f.mu.Unlock()
		if !ok {
			dockerErr(w, http.StatusNotFound, "Could not find the file %s in container %s", p, c.Name)
			return
		}
		stat, _ := json.Marshal(map[string]any{"name": filepath.Base(p), "size": len(data), "mode": 420})
		w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(stat))
		if r.Method == http.MethodHead {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.Header().Set("Content-Type", "application/x-tar")
		w.WriteHeader(http.StatusOK)
		tw := tar.NewWriter(w)
		_ = tw.WriteHeader(&tar.Header{Name: filepath.Base(p), Mode: 0o644, Size: int64(len(data))})
		_, _ = tw.Write(data)
		_ = tw.Close()
	default:
		dockerErr(w, http.StatusNotFound, "page not found")
	}
}

func (f *fakeDocker) execOp(w http.ResponseWriter, r *http.Request, id, action string) {
	f.mu.Lock()
	e := f.execs[id]
	var c *fakeContainer
	if e != nil {
		c = f.containers[e.ContainerID]
	}
	f.mu.Unlock()
	if e == nil {
		dockerErr(w, http.StatusNotFound, "No such exec instance: %s", id)
		return
	}
	switch {
	case action == "json" && r.Method == http.MethodGet:
		f.mu.Lock()
		defer f.mu.Unlock()
		writeJSON(w, 200, map[string]any{"ID": e.ID, "ContainerID": e.ContainerID, "Running": e.Running, "ExitCode": e.ExitCode, "Pid": 4242})
	case action == "resize" && r.Method == http.MethodPost:
		w.WriteHeader(http.StatusCreated)
	case action == "start" && r.Method == http.MethodPost:
		if c == nil || !c.Running {
			dockerErr(w, http.StatusConflict, "container %s is not running", e.ContainerID)
			return
		}
		f.execStart(w, r, e)
	default:
		dockerErr(w, http.StatusNotFound, "page not found")
	}
}

// execStart runs a scripted command. "upper" reads stdin to EOF and answers
// it upper-cased on stdout (so it only answers once the client half-closes);
// anything else echoes its arguments. With Upgrade the connection is
// hijacked and answered 101 UPGRADED, as the daemon does.
func (f *fakeDocker) execStart(w http.ResponseWriter, r *http.Request, e *fakeExec) {
	var opts struct{ Detach, Tty bool }
	_ = json.NewDecoder(r.Body).Decode(&opts)
	run := func(stdin io.Reader) []byte {
		if len(e.Cmd) > 0 && e.Cmd[0] == "upper" {
			in, _ := io.ReadAll(stdin)
			return frame(1, bytes.ToUpper(in))
		}
		return frame(1, []byte(strings.Join(e.Cmd[1:], " ")+"\n"))
	}
	finish := func() {
		f.mu.Lock()
		e.Running, e.ExitCode = false, 0
		f.mu.Unlock()
	}
	if r.Header.Get("Upgrade") == "" {
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		w.WriteHeader(200)
		_, _ = w.Write(run(bytes.NewReader(nil)))
		finish()
		return
	}
	conn, buf, err := w.(http.Hijacker).Hijack()
	if err != nil {
		return
	}
	defer conn.Close()
	_, _ = buf.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	_ = buf.Flush()
	f.mu.Lock()
	e.Running = true
	f.mu.Unlock()
	out := run(bufio.NewReader(buf))
	_, _ = conn.Write(out)
	finish()
}
