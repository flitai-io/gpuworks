//go:build docker

package l3

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/appspec"
	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/testenv"
)

// tunnelAppCompose is a resident app (the fake-app image) granted the
// workspaces part of the platform API; the case drives that API with the
// instance's platform token, as the app would.
const tunnelAppCompose = `name: l3ws
x-gpuworks:
  schema: 2
  title: {en: L3 workspaces, zh: L3 工作空间}
  description: {en: Creates workspaces for the L3 case, zh: 为 L3 用例创建工作空间}
services:
  web:
    image: %s
    command: ["--port", "${GPUWORKS_WEB_PORT:-8080}"]
    environment:
      PLATFORM_URL: ${GPUWORKS_PLATFORM_URL:-}
      PLATFORM_TOKEN: ${GPUWORKS_PLATFORM_TOKEN:-}
    x-gpuworks:
      web: {}
      platform: [workspaces]
`

// echoPort is the port busybox's nc echoes on inside the workspace.
const echoPort = 7000

// A tcp port of a workspace on a real docker node is reached end to end the
// way `gpuworks workspace proxy` (an SSH ProxyCommand) and `gpuworks
// workspace forward` reach it: a real server and an in-process agent on the
// real docker runtime, a resident app that creates a busybox workspace
// running a tcp echo service (nc -lk -e cat) with a tcp port through the
// platform API, then the built gpuworks binary with an administrator's
// platform token: proxy carries a line and 256 KiB of random bytes from
// its stdin to the port and back to its stdout; forward listens on a local
// port and carries a connection to the same service; the workspace records
// the tunnel's activity. The tunnel route refuses a request without
// credentials (401) and with a wrong token (the CLI exits 1 naming the
// refusal), and a port the workspace does not have (WORKSPACE_PORT_NOT_FOUND).
// That the host port is published on the loopback only is
// TestDockerWorkspaceLifecycle's.
//
//	go test -tags=docker ./test/l3/ -run TestDockerWorkspaceTCPTunnelThroughTheCLI -v -timeout 20m
func TestDockerWorkspaceTCPTunnelThroughTheCLI(t *testing.T) {
	requireDocker(t)
	if err := exec.Command("docker", "image", "inspect", jobImage).Run(); err != nil {
		if out, err := exec.Command("docker", "pull", jobImage).CombinedOutput(); err != nil {
			skipDocker(t, &pullError{out: string(out), err: err})
		}
	}
	image := buildFakeAppImage(t)
	bin := buildGPUWorksCLI(t)

	env := testenv.New(t)
	env.UseAppPorts()
	// The agent shares the daemon; its sweeps see only this server's app
	// and workspace containers.
	owned := func(name string) bool {
		if id, ok := strings.CutPrefix(name, proto.AppContainerPrefix); ok {
			_, err := env.Store().AppInstanceByID(id)
			return err == nil
		}
		if id, ok := strings.CutPrefix(name, proto.AppWorkspaceContainerPrefix); ok {
			_, err := env.Store().AppWorkspaceByID(id)
			return err == nil
		}
		return false
	}
	node := env.AddNode("ws-docker", testenv.WithDriver(&ownedDocker{Driver: dockerdrv.New(), owned: owned}))
	env.WaitNodeOnline(t, "ws-docker")
	env.Eventually(t, 15*time.Second, func() bool {
		caps := env.Hub().NodeCaps(node.UUID)
		return slices.Contains(caps, proto.CapApps) && slices.Contains(caps, proto.CapAppWorkspaces)
	})
	api := env.API(t)
	var containers []string
	t.Cleanup(func() {
		if keepOnFailure(t) {
			t.Logf("GPUWORKS_KEEP_ON_FAILURE=1: keeping containers %v", containers)
			return
		}
		for _, name := range containers {
			removeContainer(name)
		}
	})

	// The app, granted what it asks for, and its instance on the node.
	compose := fmt.Sprintf(tunnelAppCompose, image)
	spec, problems := appspec.Parse([]byte(compose))
	if len(problems) > 0 {
		t.Fatalf("app file: %v", problems)
	}
	grants := []string{}
	for _, c := range spec.RiskyCapabilities() {
		if c != appspec.CapConsoleOrigin {
			grants = append(grants, c)
		}
	}
	body, _ := json.Marshal(dto.AppImportRequest{Compose: compose, Grants: grants})
	resp, err := api.PostJSON("/api/v1/app-catalog", body)
	if err != nil {
		t.Fatal(err)
	}
	decodeAs[dto.AppImportResult](t, resp, http.StatusCreated)
	resp, err = api.PostJSON("/api/v1/app-instances", []byte(`{"app":"l3ws","node_uuid":"`+node.UUID+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	inst := decodeAs[dto.AppInstance](t, resp, http.StatusCreated)
	containers = append(containers, proto.AppContainerPrefix+inst.ID)
	var last dto.AppInstanceDetail
	if !env.EventuallyNoFail(90*time.Second, func() bool {
		resp, err := api.Get("/api/v1/app-instances/" + inst.ID)
		if err != nil {
			return false
		}
		last = decodeAs[dto.AppInstanceDetail](t, resp, http.StatusOK)
		return last.State == proto.AppRunning
	}) {
		t.Fatalf("the app did not start: %+v", last.AppInstance)
	}
	resident := inspectContainer(t, proto.AppContainerPrefix+inst.ID)
	platformURL, platformToken := resident.env("PLATFORM_URL"), resident.env("PLATFORM_TOKEN")
	if platformURL == "" || platformToken == "" {
		t.Fatalf("the resident container has no platform address or token: %v", resident.Config.Env)
	}
	platform := func(method, path, payload string) (int, []byte) {
		t.Helper()
		req, _ := http.NewRequest(method, platformURL+path, strings.NewReader(payload))
		req.Header.Set("Authorization", "Bearer "+platformToken)
		client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: nil}}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, raw
	}

	// The workspace: busybox echoing every connection on a tcp port.
	status, raw := platform(http.MethodPost, "/v1/workspaces", fmt.Sprintf(`{"name":"echo","image":%q,"command":["nc"],`+
		`"args":["-lk","-p","%d","-e","cat"],"ports":[{"name":"echo","port":%d,"protocol":"tcp"}]}`, jobImage, echoPort, echoPort))
	var ws dto.AppWorkspace
	if status != http.StatusCreated || json.Unmarshal(raw, &ws) != nil || ws.ID == "" {
		t.Fatalf("create workspace: %d %s", status, raw)
	}
	containers = append(containers, proto.AppWorkspaceContainerPrefix+ws.ID)
	get := func() dto.AppWorkspace {
		t.Helper()
		status, raw := platform(http.MethodGet, "/v1/workspaces/"+ws.ID, "")
		var got dto.AppWorkspace
		if status != http.StatusOK || json.Unmarshal(raw, &got) != nil {
			t.Fatalf("get workspace: %d %s", status, raw)
		}
		return got
	}
	if !env.EventuallyNoFail(90*time.Second, func() bool { ws = get(); return ws.State == proto.WorkspaceRunning }) {
		t.Fatalf("the workspace did not start: %+v", ws)
	}
	if ws.Activity.LastTunnelAt != nil {
		t.Fatalf("a tunnel was recorded before any: %+v", ws.Activity)
	}
	forward := ""
	for _, c := range ws.Connect.ForwardCommands {
		if c.Port == "echo" {
			forward = c.Command
		}
	}
	// The commands carry no token value: the CLI reads $GPUWORKS_TOKEN.
	if !strings.Contains(forward, "gpuworks workspace forward") || !strings.Contains(forward, ws.ID+" echo") ||
		strings.Contains(forward+ws.Connect.SSHCommand, "gwp_") {
		t.Fatalf("connect = %+v", ws.Connect)
	}

	// An administrator's platform token, as the CLI's help asks for.
	resp, err = api.PostJSON("/api/v1/platform-tokens", []byte(`{"name":"l3-tunnel","scope":"write"}`))
	if err != nil {
		t.Fatal(err)
	}
	token := decodeAs[dto.PlatformTokenCreated](t, resp, http.StatusCreated).Token
	cli := func(ctx context.Context, args ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, bin, append([]string{"workspace"}, args...)...)
		cmd.Env = append(os.Environ(), "GPUWORKS_SERVER="+env.URL(), "GPUWORKS_TOKEN="+token)
		return cmd
	}

	// Refusals before any byte reaches the node.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	tunnelWS := "ws" + strings.TrimPrefix(env.URL(), "http") + "/api/v1/app-workspaces/" + ws.ID + "/tunnel/echo"
	if c, resp, err := websocket.Dial(ctx, tunnelWS, nil); err == nil {
		c.CloseNow()
		t.Fatal("the tunnel opened without credentials")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tunnel without credentials: %v %v", statusOf(resp), err)
	}
	// A read-only platform token is refused: the tunnel acts inside the
	// container.
	resp, err = api.PostJSON("/api/v1/platform-tokens", []byte(`{"name":"l3-tunnel-read","scope":"read"}`))
	if err != nil {
		t.Fatal(err)
	}
	readToken := decodeAs[dto.PlatformTokenCreated](t, resp, http.StatusCreated).Token
	if c, resp, err := websocket.Dial(ctx, tunnelWS, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + readToken}}}); err == nil {
		c.CloseNow()
		t.Fatal("a read-only platform token opened the tunnel")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("tunnel with a read-only platform token: %v %v", statusOf(resp), err)
	}
	refused := func(wantCode string, args ...string) {
		t.Helper()
		cmd := cli(ctx, args...)
		cmd.Stdin = strings.NewReader("never sent\n")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if !asExit(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr.String(), "refused the tunnel") ||
			!strings.Contains(stderr.String(), wantCode) || stdout.Len() != 0 {
			t.Fatalf("proxy %v: err %v, stdout %q, stderr %q (want exit 1 refused with %s)", args, err, stdout.String(), stderr.String(), wantCode)
		}
	}
	refused("401", "proxy", "--token", "gwp_not-a-token", ws.ID, "echo")
	refused(messages.ErrorWorkspacePortNotFound, "proxy", ws.ID, "nope")

	// proxy: stdin to the port, the port to stdout.
	proxy := cli(ctx, "proxy", ws.ID, "echo")
	stdin, err := proxy.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := proxy.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var proxyErr bytes.Buffer
	proxy.Stderr = &proxyErr
	proxyExited, stopProxy := startCLI(t, proxy)
	reader := bufio.NewReader(stdout)
	readFull := func(n int) []byte {
		t.Helper()
		got := make([]byte, n)
		done := make(chan error, 1)
		go func() { _, err := io.ReadFull(reader, got); done <- err }()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("read %d bytes from the proxy: %v; stderr %q", n, err, proxyErr.String())
			}
		case <-time.After(60 * time.Second):
			t.Fatalf("the proxy did not answer %d bytes in a minute; stderr %q", n, proxyErr.String())
		}
		return got
	}
	line := []byte("SSH-2.0-OpenSSH_9.6 through the tunnel\r\n")
	if _, err := stdin.Write(line); err != nil {
		t.Fatal(err)
	}
	if got := readFull(len(line)); !bytes.Equal(got, line) {
		t.Fatalf("echoed line = %q", got)
	}
	payload := make([]byte, 256<<10)
	_, _ = rand.Read(payload)
	go func() { _, _ = stdin.Write(payload) }()
	if got := readFull(len(payload)); !bytes.Equal(got, payload) {
		t.Fatal("the echoed payload differs from what was sent")
	}
	if proxyExited() {
		t.Fatalf("the proxy ended while its port was open; stderr %q", proxyErr.String())
	}
	stopProxy()
	env.Eventually(t, 30*time.Second, func() bool { return get().Activity.LastTunnelAt != nil })

	// forward: a local port carrying a connection to the same service.
	fwd := cli(ctx, "forward", ws.ID, "echo")
	fwdOut, err := fwd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var fwdErr bytes.Buffer
	fwd.Stderr = &fwdErr
	_, stopForward := startCLI(t, fwd)
	banner, err := bufio.NewReader(fwdOut).ReadString('\n')
	if err != nil {
		t.Fatalf("forward printed no address: %v; stderr %q", err, fwdErr.String())
	}
	addr, _, ok := strings.Cut(strings.TrimPrefix(banner, "forwarding "), " ")
	if !ok || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("forward banner = %q", banner)
	}
	local, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	_ = local.SetDeadline(time.Now().Add(60 * time.Second))
	if _, err := local.Write([]byte("through forward\n")); err != nil {
		t.Fatal(err)
	}
	if got, err := bufio.NewReader(local).ReadString('\n'); err != nil || got != "through forward\n" {
		t.Fatalf("forwarded echo = %q, %v; stderr %q", got, err, fwdErr.String())
	}
	_ = local.Close()
	stopForward()

	// Delete: the node removes the container.
	if status, raw := platform(http.MethodDelete, "/v1/workspaces/"+ws.ID, ""); status != http.StatusNoContent {
		t.Fatalf("delete workspace: %d %s", status, raw)
	}
	eventuallyTrue(t, 60*time.Second, "the workspace container removed", func() (bool, string) {
		name := proto.AppWorkspaceContainerPrefix + ws.ID
		return !containerExists(name), name
	})
}

// startCLI starts cmd; exited reports whether it has ended, and stop (also
// run on cleanup) kills it, by its own PID, and waits for it.
func startCLI(t *testing.T, cmd *exec.Cmd) (exited func() bool, stop func()) {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	exited = func() bool {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			if !exited() {
				_ = cmd.Process.Kill()
			}
			<-done
		})
	}
	t.Cleanup(stop)
	return exited, stop
}

// buildGPUWorksCLI builds cmd/gpuworks into the case's temporary directory.
func buildGPUWorksCLI(t *testing.T) string {
	t.Helper()
	_, file, _, _ := goruntime.Caller(0)
	root := filepath.Clean(filepath.Join(filepath.Dir(file), "../.."))
	bin := filepath.Join(t.TempDir(), "gpuworks")
	build := exec.Command("go", "build", "-o", bin, "./cmd/gpuworks")
	build.Dir = root
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build gpuworks: %v: %s", err, out)
	}
	return bin
}

func statusOf(resp *http.Response) string {
	if resp == nil {
		return "no response"
	}
	return resp.Status
}

func asExit(err error, exit **exec.ExitError) bool {
	e, ok := err.(*exec.ExitError)
	*exit = e
	return ok
}
