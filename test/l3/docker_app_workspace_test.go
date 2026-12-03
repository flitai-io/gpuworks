//go:build docker

package l3

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// workspaceRig is the real apps.Manager running one workspace on the real
// docker runtime, with a recorder of the statuses it reports.
type workspaceRig struct {
	t       *testing.T
	m       *apps.Manager
	cfg     apps.Config
	id      string
	name    string
	storage string

	mu       sync.Mutex
	statuses []proto.AppWorkspaceStatus
}

func (r *workspaceRig) record(st proto.AppWorkspaceStatus) {
	r.mu.Lock()
	r.statuses = append(r.statuses, st)
	r.mu.Unlock()
}

func (r *workspaceRig) wait(what string, match func(proto.AppWorkspaceStatus) bool) proto.AppWorkspaceStatus {
	r.t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		for _, st := range r.statuses {
			if match(st) {
				r.mu.Unlock()
				return st
			}
		}
		r.mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.t.Fatalf("no workspace status %s; got %+v", what, r.statuses)
	return proto.AppWorkspaceStatus{}
}

func (r *workspaceRig) reset() {
	r.mu.Lock()
	r.statuses = nil
	r.mu.Unlock()
}

func (r *workspaceRig) apply(spec proto.AppWorkspace) {
	r.m.ApplyWorkspacesUpdate([]proto.AppWorkspace{spec})
}

func (r *workspaceRig) state(state string, binding int64) proto.AppWorkspaceStatus {
	r.t.Helper()
	return r.wait(state, func(st proto.AppWorkspaceStatus) bool {
		return st.State == state && (binding == 0 || st.Binding == binding)
	})
}

// exec runs a shell line in the workspace's container.
func (r *workspaceRig) exec(line string) string {
	r.t.Helper()
	out, err := exec.Command("docker", "exec", r.name, "sh", "-c", line).CombinedOutput()
	if err != nil {
		r.t.Fatalf("docker exec %q: %v: %s", line, err, out)
	}
	return strings.TrimSpace(string(out))
}

// A workspace on real docker: its file survives a stop and a start, and a
// rebind to other cards (here: none); its published port answers on the
// loopback and is bound to the loopback only; a snapshot contains its file
// and not a bind-mounted path; a snapshot over the size cap is refused and
// leaves no image; exclude paths are left out where the daemon exposes the
// writable layer (overlay2) and refused with a code otherwise; a recreate
// loses the file; a delete removes the container and the binding images.
//
//	go test -tags=docker ./test/l3/ -run TestDockerWorkspaceLifecycle -v
func TestDockerWorkspaceLifecycle(t *testing.T) {
	requireDocker(t)
	if err := exec.Command("docker", "image", "inspect", jobImage).Run(); err != nil {
		if out, err := exec.Command("docker", "pull", jobImage).CombinedOutput(); err != nil {
			skipDocker(t, &pullError{out: string(out), err: err})
		}
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	r := &workspaceRig{t: t, id: "ws-" + hex.EncodeToString(b[:]), storage: t.TempDir()}
	r.name = apps.WorkspaceContainerName(r.id)
	images := []string{proto.WorkspaceSnapshotRef(r.id, 1), proto.WorkspaceSnapshotRef(r.id, 2), proto.WorkspaceSnapshotRef(r.id, 3)}
	for b := int64(1); b <= 3; b++ {
		images = append(images, proto.WorkspaceBindingImage(r.id, b))
	}
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-f", r.name).Run()
		for _, image := range images {
			_ = exec.Command("docker", "rmi", "-f", image).Run()
		}
	})
	driver := dockerdrv.New()
	r.cfg = apps.Config{
		Log:    slog.Default(),
		Driver: func() runtime.Driver { return driver },
		StorageRoot: func(uint) (storagefiles.Root, error) {
			return storagefiles.Root{Dir: r.storage, Ready: true, Writable: true}, nil
		},
		StateDir: t.TempDir(),
		JobPoll:  300 * time.Millisecond,
		GrantDevices: func(*runtime.WorkloadSpec, []int) error {
			t.Error("a workspace without cards was granted devices")
			return nil
		},
		ReportWorkspace: r.record,
	}
	r.m = apps.New(r.cfg)
	t.Cleanup(func() { r.m.Close() })

	hostPort := freePort(t)
	dataRel := ".gpuworks/apps/devbox/app-0123456789ab"
	spec := proto.AppWorkspace{
		ID: r.id, Instance: "app-0123456789ab", App: "devbox", Name: "l3",
		Desired: proto.WorkspaceDesiredRunning, Generation: 1, Binding: 1,
		Image:      jobImage,
		Entrypoint: []string{"sh"},
		Command:    []string{"-c", "mkdir -p /www && echo workspace-$GPUWORKS_WORKSPACE_NAME > /www/index.html && exec httpd -f -p 8080 -h /www"},
		Mounts:     []proto.AppMount{{StorageID: 1, Rel: dataRel, Target: "/data"}},
		Ports:      []proto.AppWorkspacePort{{Name: "web", Port: 8080, HostPort: hostPort}},
	}
	r.apply(spec)
	r.state(proto.WorkspaceRunning, 1)
	if err := os.WriteFile(filepath.Join(r.storage, filepath.FromSlash(dataRel), "inmount.txt"), []byte("mounted"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.exec("mkdir -p /root && echo hello > /root/notes.txt")
	if got := r.exec("echo $GPUWORKS_PORT_WEB $GPUWORKS_WORKSPACE_ID"); got != strconv.Itoa(hostPort)+" "+r.id {
		t.Fatalf("env = %q", got)
	}

	// The port answers on the loopback, and is bound to nothing else.
	body := httpGetRetry(t, "http://127.0.0.1:"+strconv.Itoa(hostPort)+"/")
	if body != "workspace-l3" {
		t.Fatalf("page = %q", body)
	}
	out, err := exec.Command("docker", "port", r.name, "8080/tcp").CombinedOutput()
	if err != nil {
		t.Fatalf("docker port: %v: %s", err, out)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "127.0.0.1:") {
			t.Fatalf("port published beyond the loopback: %q", out)
		}
	}

	// Stop keeps the container; start brings the file back.
	spec.Desired = proto.WorkspaceDesiredStopped
	r.apply(spec)
	r.state(proto.WorkspaceStopped, 0)
	if err := exec.Command("docker", "container", "inspect", r.name).Run(); err != nil {
		t.Fatal("stop removed the container")
	}
	r.reset()
	spec.Desired = proto.WorkspaceDesiredRunning
	r.apply(spec)
	r.state(proto.WorkspaceRunning, 1)
	if got := r.exec("cat /root/notes.txt"); got != "hello" {
		t.Fatalf("file after stop/start = %q", got)
	}

	// Rebind (started again on other cards: none) keeps the file.
	spec.Desired = proto.WorkspaceDesiredStopped
	r.apply(spec)
	r.state(proto.WorkspaceStopped, 0)
	r.reset()
	spec.Desired, spec.Binding = proto.WorkspaceDesiredRunning, 2
	r.apply(spec)
	r.state(proto.WorkspaceRunning, 2)
	if got := r.exec("cat /root/notes.txt"); got != "hello" {
		t.Fatalf("file after rebind = %q", got)
	}

	// Snapshot of the stopped workspace: the file, not the mount.
	spec.Desired = proto.WorkspaceDesiredStopped
	r.apply(spec)
	r.state(proto.WorkspaceStopped, 0)
	spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 1, Ref: images[0], MaxBytes: 1 << 30}
	r.apply(spec)
	st := r.wait("snapshot 1", snapshotEnded(1))
	if st.Snapshot.State != proto.WorkspaceSnapshotSucceeded || st.Snapshot.SizeBytes <= 0 {
		t.Fatalf("snapshot = %+v", st.Snapshot)
	}
	got, err := exec.Command("docker", "run", "--rm", "--entrypoint", "sh", images[0], "-c", "cat /root/notes.txt; ls -A /data").CombinedOutput()
	if err != nil || strings.TrimSpace(string(got)) != "hello" {
		t.Fatalf("snapshot content = %q, %v (the mounted file must not be in it)", got, err)
	}

	// A layer over the cap: refused, no image left.
	r.reset()
	spec.Desired = proto.WorkspaceDesiredRunning
	r.apply(spec)
	r.state(proto.WorkspaceRunning, 2)
	r.exec("dd if=/dev/urandom of=/root/big bs=1M count=24 2>/dev/null")
	spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 2, Ref: images[1], MaxBytes: 16 << 20}
	r.apply(spec)
	st = r.wait("snapshot 2", snapshotEnded(2))
	if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotTooLarge {
		t.Fatalf("snapshot over the cap = %+v", st.Snapshot)
	}
	if exec.Command("docker", "image", "inspect", images[1]).Run() == nil {
		t.Fatal("an image over the cap was kept")
	}

	// Exclude paths: honoured on overlay2, refused with a code otherwise.
	r.exec("mkdir -p /root/.cache && echo junk > /root/.cache/junk && rm -f /root/big")
	spec.Desired = proto.WorkspaceDesiredStopped
	r.apply(spec)
	r.state(proto.WorkspaceStopped, 0)
	spec.Snapshot = &proto.AppWorkspaceSnapshot{Seq: 3, Ref: images[2], MaxBytes: 1 << 30, Exclude: []string{"/root/.cache"}}
	r.apply(spec)
	st = r.wait("snapshot 3", snapshotEnded(3))
	switch st.Snapshot.State {
	case proto.WorkspaceSnapshotSucceeded:
		got, err := exec.Command("docker", "run", "--rm", "--entrypoint", "sh", images[2], "-c", "cat /root/notes.txt; ls -A /root/.cache 2>&1 || true").CombinedOutput()
		if err != nil || strings.Contains(string(got), "junk") || !strings.Contains(string(got), "hello") {
			t.Fatalf("excluded snapshot content = %q, %v", got, err)
		}
	default:
		if st.Snapshot.Code != proto.ErrorWorkspaceSnapshotExcludeUnsupported {
			t.Fatalf("exclude snapshot = %+v", st.Snapshot)
		}
		t.Logf("exclude paths refused on this daemon: %s", st.Snapshot.Message)
	}
	r.reset()
	spec.Desired = proto.WorkspaceDesiredRunning
	r.apply(spec)
	r.state(proto.WorkspaceRunning, 2)
	if got := r.exec("cat /root/.cache/junk"); got != "junk" {
		t.Fatalf("an excluded path was not moved back: %q", got)
	}

	// A recreate loses the file.
	r.reset()
	spec.Generation, spec.Binding = 2, 3
	r.apply(spec)
	r.wait("running gen 2", func(st proto.AppWorkspaceStatus) bool {
		return st.State == proto.WorkspaceRunning && st.Generation == 2
	})
	if out, err := exec.Command("docker", "exec", r.name, "cat", "/root/notes.txt").CombinedOutput(); err == nil {
		t.Fatalf("the file survived a recreate: %q", out)
	}

	// Delete: the container and the binding images go.
	spec.Desired = proto.WorkspaceDesiredDeleted
	r.apply(spec)
	r.wait("removed", func(st proto.AppWorkspaceStatus) bool { return st.Removed })
	if exec.Command("docker", "container", "inspect", r.name).Run() == nil {
		t.Fatal("delete kept the container")
	}
	if exec.Command("docker", "image", "inspect", proto.WorkspaceBindingImage(r.id, 2)).Run() == nil {
		t.Fatal("delete kept a binding image")
	}
}

func snapshotEnded(seq int64) func(proto.AppWorkspaceStatus) bool {
	return func(st proto.AppWorkspaceStatus) bool {
		return st.Snapshot != nil && st.Snapshot.Seq == seq && st.Snapshot.State != proto.WorkspaceSnapshotRunning
	}
}

func httpGetRetry(t *testing.T, url string) string {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	client := &http.Client{Timeout: 2 * time.Second}
	for {
		resp, err := client.Get(url)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return strings.TrimSpace(string(body))
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("GET %s: %v", url, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
