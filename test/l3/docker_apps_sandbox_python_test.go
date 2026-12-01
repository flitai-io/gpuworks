//go:build docker

package l3

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/sandboxapi"
	"gpuworks.ai/gpuworks/internal/proto"
)

// tagPuller stands in for the node's puller without a registry: a pull of ref
// tags a local image as ref, reporting progress lines the way the runtime does.
type tagPuller struct {
	source string
	mu     sync.Mutex
	pulled []string
}

func (p *tagPuller) Pull(ctx context.Context, ref string, progress func(string)) error {
	progress("Pulling from " + ref)
	if out, err := exec.CommandContext(ctx, "docker", "tag", p.source, ref).CombinedOutput(); err != nil {
		return fmt.Errorf("docker tag: %v: %s", err, out)
	}
	progress("Digest: sha256:0000")
	p.mu.Lock()
	p.pulled = append(p.pulled, ref)
	p.mu.Unlock()
	return nil
}

// l3SandboxPythonImage is a local python image to run both the client (the
// app) and the sandbox; HumanEval's sandbox image first. Never pulled here.
func l3SandboxPythonImage(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("docker"); err != nil {
		skipDocker(t, err)
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		skipDocker(t, err)
	}
	candidates := []string{"python:3.11-slim", "python:3.12-slim", "python:3.12"}
	if env := os.Getenv("GPUWORKS_L3_SANDBOX_PYTHON_IMAGE"); env != "" {
		candidates = []string{env}
	}
	for _, c := range candidates {
		if exec.Command("docker", "image", "inspect", c).Run() == nil {
			return c
		}
	}
	skipDocker(t, fmt.Errorf("no local python image among %v (docker pull python:3.11-slim)", candidates))
	return ""
}

type clientStep struct {
	Step    string   `json:"step"`
	Name    string   `json:"name"`
	Path    string   `json:"path"`
	Status  int      `json:"status"`
	Message string   `json:"message"`
	ID      string   `json:"id"`
	IDs     []string `json:"ids"`
	Upgrade string   `json:"upgrade"`
	Exit    int      `json:"exit"`
	Stdout  string   `json:"stdout"`
	Stderr  string   `json:"stderr"`
	Seconds float64  `json:"seconds"`
	Last    *struct {
		Status string `json:"status"`
	} `json:"last"`
	Errors []any             `json:"errors"`
	Host   map[string]any    `json:"host"`
	Labels map[string]string `json:"labels"`
}

// TestDockerAppSandboxRunsPythonForAnAppContainer runs, from a container bound
// to the endpoint's directory exactly as an app is, the call sequence the
// evaluation sandbox (ms-enclave) makes for one HumanEval sample: hostile
// creates are refused, the missing image is pulled through the node's puller,
// a Python script is uploaded and executed over a hijacked exec, its output
// and exit code come back, and stop is quick (the endpoint adds an init
// process) before the container is deleted. Stop then leaves nothing behind.
//
//	go test -tags=docker -run TestDockerAppSandboxRunsPythonForAnAppContainer -v ./test/l3/
func TestDockerAppSandboxRunsPythonForAnAppContainer(t *testing.T) {
	image := l3SandboxPythonImage(t)
	socket, ok := dockerdrv.LocalSocket()
	if !ok {
		skipDocker(t, errNoLocalSocket)
	}
	state := scratchDir(t, "gwsbx-l3py-", false)
	id := newAppID(t)
	target := fmt.Sprintf("gwsbx-l3/python:%d", time.Now().UnixNano()%1e9)
	puller := &tagPuller{source: image}
	p := sandboxapi.New(state, socket, puller, slog.Default())
	dir, err := p.Start(id, &proto.SandboxLimits{MemoryBytes: 512 << 20, NanoCPUs: 1e9, PidsLimit: 128, MaxContainers: 2})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.Stop(id)
		out, _ := exec.Command("docker", "ps", "-aq", "--filter", "label="+proto.SandboxLabel+"="+id).Output()
		for _, c := range strings.Fields(string(out)) {
			_ = exec.Command("docker", "rm", "-f", c).Run()
		}
		_ = exec.Command("docker", "rmi", target).Run()
	})

	_, self, _, _ := runtime.Caller(0)
	script := filepath.Join(filepath.Dir(self), "testdata", "sandbox_client.py")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm",
		"-v", dir+":"+proto.SandboxSocketDir,
		"-v", script+":/client.py:ro",
		"-e", "DOCKER_HOST=unix://"+proto.SandboxSocketDir+"/"+sandboxapi.SocketName,
		image, "python", "/client.py", target)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("client: %v\nstdout:\n%s\nstderr:\n%s", err, out, stderr.String())
	}
	steps := map[string][]clientStep{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		var s clientStep
		if err := json.Unmarshal(sc.Bytes(), &s); err != nil {
			t.Fatalf("client line %q: %v", sc.Text(), err)
		}
		steps[s.Step] = append(steps[s.Step], s)
	}
	one := func(name string) clientStep {
		t.Helper()
		if len(steps[name]) != 1 {
			t.Fatalf("step %s: %+v\nall output:\n%s", name, steps[name], out)
		}
		return steps[name][0]
	}

	if len(steps["hostile"]) != 5 {
		t.Fatalf("hostile steps = %+v", steps["hostile"])
	}
	for _, s := range steps["hostile"] {
		if s.Status != 403 || !strings.HasPrefix(s.Message, "gpuworks sandbox: ") {
			t.Errorf("hostile %s = %d %q, want 403 from the endpoint", s.Name, s.Status, s.Message)
		}
	}
	for _, s := range steps["denied"] {
		want := 403
		if strings.HasPrefix(s.Path, "/containers/") {
			want = 404 // someone else's container does not exist for the app
		}
		if s.Status != want {
			t.Errorf("GET %s = %d, want %d", s.Path, s.Status, want)
		}
	}
	if s := one("image_inspect_before"); s.Status != 404 {
		t.Fatalf("image inspect before the pull = %d", s.Status)
	}
	if s := one("pull"); s.Status != 200 || len(s.Errors) != 0 || s.Last == nil || s.Last.Status != "Status: Downloaded newer image for "+target {
		t.Fatalf("pull = %+v", s)
	}
	if len(puller.pulled) != 1 || puller.pulled[0] != target {
		t.Fatalf("node puller saw %v", puller.pulled)
	}
	if s := one("image_inspect_after"); s.Status != 200 {
		t.Fatalf("image inspect after the pull = %d", s.Status)
	}
	created := one("create")
	if created.Status != 201 || created.ID == "" {
		t.Fatalf("create = %+v", created)
	}
	// The daemon's own inspect, as the app reads it: the request (4 GiB, 2
	// CPUs) capped at the instance's limits, an init process, the label.
	ins := one("inspect")
	wantHost := map[string]any{"Memory": float64(512 << 20), "MemorySwap": float64(512 << 20), "NanoCpus": float64(1e9),
		"CpuQuota": float64(0), "PidsLimit": float64(128), "Init": true, "Privileged": false, "NetworkMode": "bridge"}
	if ins.Status != 200 || fmt.Sprint(ins.Host) != fmt.Sprint(wantHost) || ins.Labels[proto.SandboxLabel] != id {
		t.Fatalf("inspect = %+v, want host %v", ins, wantHost)
	}
	if s := one("start"); s.Status != 204 {
		t.Fatalf("start = %+v", s)
	}
	if s := one("exec_mkdir"); s.Upgrade != "101" || s.Exit != 0 {
		t.Fatalf("exec mkdir = %+v", s)
	}
	if s := one("archive_put"); s.Status != 200 {
		t.Fatalf("archive upload = %+v", s)
	}
	if s := one("exec_python"); s.Upgrade != "101" || s.Exit != 0 || s.Stdout != "sandbox-python-ok 42\n" || s.Stderr != "" {
		t.Fatalf("python run = %+v", s)
	}
	if s := one("exec_python_failing"); s.Exit != 1 || !strings.Contains(s.Stderr, "AssertionError") {
		t.Fatalf("failing python run = %+v", s)
	}
	if s := one("list"); s.Status != 200 || len(s.IDs) != 1 || s.IDs[0] != created.ID {
		t.Fatalf("list = %+v", s)
	}
	// A python REPL on a TTY as PID 1 ignores SIGTERM; without the init process
	// the endpoint adds, stop would wait out the full 10 s.
	if s := one("stop"); s.Status != 204 || s.Seconds > 5 {
		t.Fatalf("stop = %+v", s)
	}
	if s := one("delete"); s.Status != 204 {
		t.Fatalf("delete = %+v", s)
	}
	if err := p.Stop(id); err != nil {
		t.Fatal(err)
	}
	left, _ := exec.Command("docker", "ps", "-aq", "--filter", "label="+proto.SandboxLabel+"="+id).Output()
	if strings.TrimSpace(string(left)) != "" {
		t.Fatalf("containers left: %s", left)
	}
}
