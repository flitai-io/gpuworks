//go:build docker

package l3

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/computecontainers"
	"gpuworks.ai/gpuworks/internal/agent/runtime"
	dockerdrv "gpuworks.ai/gpuworks/internal/agent/runtime/docker"
	"gpuworks.ai/gpuworks/internal/agent/runtime/nerdctl"
	"gpuworks.ai/gpuworks/internal/agent/storagefiles"
	"gpuworks.ai/gpuworks/internal/proto"
)

// computeBaseImage must already be in the daemon.
const computeBaseImage = "busybox:1.36"

// computePool is where the server has nodes take the containers' subnet from.
const computePool = "100.96.0.0/16"

// The node's compute container manager against a real Docker daemon: limits,
// the writable layer across stop, start and a rebind (also a flattened one),
// access files, the tunnel, isolation, OOM, snapshot, adoption and delete.
//
// It adds packet filter rules and a network, so it runs only as root INSIDE a
// throwaway daemon's container, never against this machine's:
//
//	docker run -d --privileged --name gw-l3-dind --memory 3g --cpus 3 docker:29-dind
//	docker save busybox:1.36 | docker exec -i gw-l3-dind docker load
//	CGO_ENABLED=0 go test -tags=docker -c -o /tmp/l3.test ./test/l3
//	docker exec gw-l3-dind sh -c "apk add iproute2 busybox-extras util-linux e2fsprogs e2fsprogs-extra; echo l3 > /etc/machine-id;
//	  for i in \$(seq 0 63); do [ -e /dev/loop\$i ] || mknod /dev/loop\$i b 7 \$i; done"
//	docker cp /tmp/l3.test gw-l3-dind:/l3.test
//	docker exec -e GPUWORKS_L3_IN_DISPOSABLE_DAEMON=1 gw-l3-dind /l3.test -test.v \
//	  -test.run TestDockerComputeContainersInADisposableDaemon
//	docker rm -fv gw-l3-dind
//
// Its containers stay behind: use a new daemon for the next run, or it adopts them.
//
// GPUWORKS_L3_COMPUTE_RUNTIME=nerdctl runs it on the nerdctl driver instead,
// in a throwaway privileged container running containerd and buildkitd from
// nerdctl-full (and GNU tar, which nerdctl cp needs).
func TestDockerComputeContainersInADisposableDaemon(t *testing.T) {
	if os.Getenv("GPUWORKS_L3_IN_DISPOSABLE_DAEMON") != "1" {
		t.Skip("changes the daemon's networks and the firewall; runs only inside a throwaway docker:dind container")
	}
	if _, err := os.Stat("/.dockerenv"); err != nil || os.Geteuid() != 0 {
		t.Fatal("GPUWORKS_L3_IN_DISPOSABLE_DAEMON is set outside a container or without root")
	}
	n := newComputeNode(t)
	dev := n.build(t, "gwl3/dev:1", "FROM "+computeBaseImage+"\nRUN adduser -D -u 1234 dev\nUSER dev\n")

	a := computeSpec("cc-00000000000a", "alpha", dev)
	b := computeSpec("cc-00000000000b", "beta", dev)
	nameA, nameB := computecontainers.ContainerName(a.ID), computecontainers.ContainerName(b.ID)
	n.apply(a)
	n.apply(b)
	n.running(t, a)
	n.running(t, b)

	t.Run("limits and identity from inside", func(t *testing.T) {
		for command, want := range map[string]string{
			"cat /sys/fs/cgroup/memory.max":               "134217728",
			"cat /sys/fs/cgroup/cpu.max":                  "50000 100000",
			"cat /sys/fs/cgroup/pids.max":                 "100",
			"df -k /dev/shm | tail -1 | awk '{print $2}'": "32768",
			"hostname": "alpha",
			"id -u":    "1234",
			"cat " + proto.ComputeContainerAccessDir + "/authorized_keys":                   "ssh-ed25519 AAAA first",
			"touch /workspace/mine && stat -c %u /workspace":                                "1234",
			"touch " + proto.ComputeContainerAccessDir + "/x 2>/dev/null || echo read-only": "read-only",
		} {
			if got := n.exec(t, nameA, command); got != want {
				t.Errorf("%s = %q, want %q", command, got, want)
			}
		}
	})

	t.Run("access changes without a restart", func(t *testing.T) {
		started := n.inspect(t, nameA, "{{.State.StartedAt}}")
		a.Access.AuthorizedKeys = []string{"ssh-ed25519 AAAA second"}
		n.apply(a)
		n.until(t, "the new key inside", func() bool {
			return n.exec(t, nameA, "cat "+proto.ComputeContainerAccessDir+"/authorized_keys") == "ssh-ed25519 AAAA second"
		})
		if got := n.inspect(t, nameA, "{{.State.StartedAt}}"); got != started {
			t.Fatalf("restarted: %s -> %s", started, got)
		}
	})

	t.Run("tunnel to the container's loopback", func(t *testing.T) {
		conn, reply := n.m.DialTunnel(t.Context(), a.ID, 8000)
		if reply.Code != "" {
			t.Fatalf("reply = %+v", reply)
		}
		defer conn.Close()
		if _, err := io.WriteString(conn, "GET / HTTP/1.0\r\n\r\n"); err != nil {
			t.Fatal(err)
		}
		if body, err := io.ReadAll(conn); err != nil || !strings.Contains(string(body), "loopback-ok") {
			t.Fatalf("answer %q, %v", body, err)
		}
		if _, reply := n.m.DialTunnel(t.Context(), a.ID, 9); reply.Code != proto.ErrorComputeContainerPortRefused {
			t.Fatalf("a closed port = %+v", reply)
		}
	})

	t.Run("isolation", func(t *testing.T) {
		const ipOf = "ip -4 addr show eth0 | awk '/inet /{print $2}' | cut -d/ -f1"
		gateway := netip.MustParseAddr(n.exec(t, nameA, "ip route | awk '/^default/{print $3}'"))
		peer := "http://" + n.exec(t, nameB, ipOf) + ":8001/"
		if body, err := get(peer); err != nil || !strings.Contains(body, "loopback-ok") {
			t.Fatalf("control: the node reaches the peer: %q %v", body, err)
		}
		if n.reaches(nameA, peer) {
			t.Error("one container reaches another")
		}
		listener, err := net.Listen("tcp", ":0")
		if err != nil {
			t.Fatal(err)
		}
		defer listener.Close()
		go func() {
			_ = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("node")) }))
		}()
		port := listener.Addr().(*net.TCPAddr).Port
		url := "http://" + netip.AddrPortFrom(gateway, uint16(port)).String() + "/"
		if n.reaches(nameA, url) {
			t.Error("a container reaches a port of the node")
		}
		// Nor over IPv6 link-local addresses, which no IPv4 rule covers.
		ping6 := func(address string) bool {
			return n.command("exec", "--user", "0", nameA, "ping", "-6", "-c", "1", "-W", "2", address).Run() == nil
		}
		linkLocal := n.exec(t, nameB, "ip -6 addr show dev eth0 | awk '/fe80/{print $2}' | cut -d/ -f1")
		if linkLocal != "" && !ping6("::1") {
			t.Fatal("control: ping does not work in the container")
		}
		if linkLocal != "" && ping6(linkLocal+"%eth0") {
			t.Error("one container reaches another over IPv6")
		}
		bridge := n.sh(t, "ip -6 addr show dev gwcc0 | awk '/fe80/{print $2}' | cut -d/ -f1")
		// A ping answers exactly when the node's packet filter lets the
		// container's IPv6 packets in; every listener on [::] is then open.
		if linkLocal != "" && bridge != "" && ping6(bridge+"%eth0") {
			t.Error("a container reaches the node over IPv6")
		}
		t.Logf("link-local: peer %q, node %q", linkLocal, bridge)
		// Control: the port the policy allows is reached.
		n.m.ApplyUpdate(t.Context(), nil, &proto.ComputeContainerNetwork{Pool: computePool, NodePorts: []int{port}})
		n.until(t, "the allowed port", func() bool { return n.reaches(nameA, url) })
		n.m.ApplyUpdate(t.Context(), nil, &proto.ComputeContainerNetwork{Pool: computePool})
		n.until(t, "the port closed again", func() bool { return !n.reaches(nameA, url) })
		if st := n.last(a.ID); st.Unisolated != "" {
			t.Errorf("unisolated = %q", st.Unisolated)
		}
	})

	t.Run("a network of one container's own", func(t *testing.T) {
		// A host of the site, behind the node.
		n.sh(t, `ip netns add site; ip link add gwsite type veth peer name eth0 netns site
			ip addr add 192.0.2.1/24 dev gwsite; ip link set gwsite up
			ip -n site addr add 192.0.2.2/24 dev eth0; ip -n site link set eth0 up; ip -n site route add default via 192.0.2.1
			mkdir -p /tmp/site && echo site > /tmp/site/index.html
			ip netns exec site busybox-extras httpd -h /tmp/site -p 8002`)
		const host = "http://192.0.2.2:8002/"
		deny := proto.ComputeContainerReach{Deny: []string{"0.0.0.0/0"}}
		site := func(r proto.ComputeContainerReach) {
			n.m.ApplyUpdate(t.Context(), nil, &proto.ComputeContainerNetwork{Pool: computePool, ComputeContainerReach: r})
		}
		both := func(what string, wantA, wantB bool) {
			t.Helper()
			n.until(t, what, func() bool { return n.reaches(nameA, host) == wantA && n.reaches(nameB, host) == wantB })
		}
		both("the site's host from both", true, true)
		a.Reach = &deny
		n.apply(a)
		both("one closed off", false, true)
		site(deny)
		both("the site closed", false, false)
		a.Reach = &proto.ComputeContainerReach{Deny: deny.Deny, Allow: []string{"192.0.2.2/32"}}
		n.apply(a)
		both("one opened where the site is closed", true, false)
		if peer := "http://" + n.exec(t, nameB, "ip -4 addr show eth0 | awk '/inet /{print $2}' | cut -d/ -f1") + ":8001/"; n.reaches(nameA, peer) {
			t.Error("one with a network of its own reaches another container")
		}
		n.stop(t, &a)
		n.start(t, &a)
		both("the same after a start", true, false)
		a.Reach = nil
		n.apply(a)
		both("the site's rules again", false, false)
		site(proto.ComputeContainerReach{})
		both("the site open again", true, true)
		if st := n.last(a.ID); st.Unisolated != "" {
			t.Errorf("unisolated = %q", st.Unisolated)
		}
	})

	const write = "head -c 1048576 /dev/urandom > /home/dev/data && sha256sum /home/dev/data"
	sum := n.exec(t, nameA, write)
	same := func(t *testing.T, name, want string) {
		t.Helper()
		if got := n.exec(t, name, "sha256sum /home/dev/data"); got != want {
			t.Fatalf("file = %q, want %q", got, want)
		}
	}

	t.Run("stop and start keep the files", func(t *testing.T) {
		id := n.inspect(t, nameA, "{{.Id}}")
		n.stop(t, &a)
		n.start(t, &a)
		same(t, nameA, sum)
		if got := n.inspect(t, nameA, "{{.Id}}"); got != id {
			t.Fatal("the container was replaced")
		}
	})

	t.Run("rebind", func(t *testing.T) {
		n.stop(t, &a)
		a.Binding = 2
		n.start(t, &a)
		same(t, nameA, sum)
		image := proto.ComputeContainerBindingImage(a.ID, 2)
		if got := n.madeFrom(t, nameA); got != image {
			t.Fatalf("image = %s", got)
		}
		if got, want := n.launches(t, image), n.launches(t, dev); got != want {
			t.Errorf("the committed image launches %s, the original %s", got, want)
		}
	})

	t.Run("snapshot and disk use", func(t *testing.T) {
		a.Snapshot = &proto.ComputeContainerSnapshot{Seq: 1, Ref: proto.ComputeContainerSnapshotRef(a.ID, 1), MaxBytes: 1 << 30}
		n.apply(a)
		n.until(t, "the snapshot", func() bool {
			s := n.last(a.ID).Snapshot
			return s != nil && s.State != proto.ComputeContainerSnapshotRunning
		})
		if s := n.last(a.ID).Snapshot; s.State != proto.ComputeContainerSnapshotSucceeded || s.SizeBytes < 1<<20 || s.ImageID == "" {
			t.Fatalf("snapshot = %+v", s)
		}
		out := n.sh(t, n.cli+" run --rm --network none --entrypoint sha256sum "+a.Snapshot.Ref+" /home/dev/data")
		if out != sum {
			t.Fatalf("snapshot file = %q", out)
		}
		n.until(t, "disk use", func() bool {
			st := n.last(a.ID)
			return st.SystemDiskBytes != nil && *st.SystemDiskBytes > 0 && st.VolumeBytes != nil
		})
	})

	t.Run("adoption by a new manager", func(t *testing.T) {
		before := n.inspect(t, nameA, "{{.Id}} {{.State.StartedAt}}")
		n.restart()
		a.Created, b.Created = true, true
		n.m.ApplySync(t.Context(), []proto.ComputeContainer{a, b}, &proto.ComputeContainerNetwork{Pool: computePool})
		n.running(t, a)
		n.running(t, b)
		if got := n.inspect(t, nameA, "{{.Id}} {{.State.StartedAt}}"); got != before {
			t.Fatalf("adoption changed the container: %s -> %s", before, got)
		}
		if dirs := n.m.BoundDirs(true); len(dirs) != 2 {
			t.Fatalf("bound = %v", dirs)
		}
	})

	t.Run("memory limit", func(t *testing.T) {
		c := computeSpec("cc-00000000000c", "gamma", dev)
		c.MemoryBytes = 96 << 20
		n.apply(c)
		n.running(t, c)
		n.exec(t, computecontainers.ContainerName(c.ID), "touch /tmp/oom")
		// Its program is killed; the container stays to look into it.
		n.until(t, "the program's end", func() bool {
			st := n.last(c.ID)
			return st.State == proto.ComputeContainerRunning && st.ProgramExitCode != nil && *st.ProgramExitCode == 137
		})
		// So is one of a terminal or of SSH, and never the platform's.
		name := computecontainers.ContainerName(c.ID)
		const outgrow = "echo 0 >/proc/self/oom_score_adj; x=xxxxxxxxxxxxxxxx; while :; do x=$x$x; done"
		if err := n.command("exec", name, "sh", "-c", outgrow).Run(); err == nil {
			t.Error("a process outgrew the memory limit")
		}
		if got := n.exec(t, name, "cat /proc/1/oom_score_adj; cat /proc/1/comm"); got != "-900\ngw-ended:137" || n.last(c.ID).State != proto.ComputeContainerRunning {
			t.Errorf("after two kills: %q, %+v", got, n.last(c.ID))
		}
		c.Desired = proto.ComputeContainerDesiredDeleted
		n.apply(c)
		n.until(t, "removed", func() bool { return n.last(c.ID).Removed })
	})

	t.Run("SSH in an image without sshd", func(t *testing.T) { n.sshCase(t, dev) })

	t.Run("flatten a deep image", func(t *testing.T) {
		dockerfile := "FROM " + computeBaseImage + "\nRUN adduser -D -u 1234 dev\n"
		for i := range 100 {
			dockerfile += fmt.Sprintf("RUN echo %d > /layer%d\n", i, i)
		}
		dockerfile += `ENV QUOTED="a \"b\" \$HOME c"
LABEL gwl3.label="kept value"
EXPOSE 8000
WORKDIR /home/dev
USER dev
HEALTHCHECK --interval=1h --retries=2 CMD test -f /layer0 || exit 1
ENTRYPOINT ["/usr/bin/env"]
CMD ["true"]
`
		deep := n.build(t, "gwl3/deep:1", dockerfile)
		d := computeSpec("cc-00000000000d", "delta", deep)
		name := computecontainers.ContainerName(d.ID)
		n.apply(d)
		n.running(t, d)
		want := n.exec(t, name, write)
		if !n.flattens {
			n.stop(t, &d)
			d.Binding, d.Desired = 2, proto.ComputeContainerDesiredRunning
			n.apply(d)
			n.until(t, "the refusal", func() bool { return n.last(d.ID).Code == proto.ErrorComputeContainerRebind })
			if msg := n.last(d.ID).Message; !strings.Contains(msg, "cannot flatten") {
				t.Errorf("message = %q", msg)
			}
			if got := n.madeFrom(t, name); !strings.Contains(got, deep) {
				t.Errorf("the container was replaced: %s", got)
			}
			d.Desired = proto.ComputeContainerDesiredDeleted
			n.apply(d)
			n.until(t, "removed", func() bool { return n.last(d.ID).Removed })
			return
		}
		const config = "{{json .Config.Env}} {{json .Config.Entrypoint}} {{json .Config.Cmd}} {{.Config.User}} " +
			"{{.Config.WorkingDir}} {{json .Config.ExposedPorts}} {{json .Config.Healthcheck}} {{index .Config.Labels \"gwl3.label\"}}"
		before := n.sh(t, n.cli+" image inspect --format '"+config+"' "+deep)
		n.stop(t, &d)
		d.Binding = 2
		n.start(t, &d)
		same(t, name, want)
		image := proto.ComputeContainerBindingImage(d.ID, 2)
		if layers := n.sh(t, n.cli+" image inspect --format '{{len .RootFS.Layers}}' "+image); layers != "1" {
			t.Fatalf("layers = %s", layers)
		}
		if after := n.sh(t, n.cli+" image inspect --format '"+config+"' "+image); after != before {
			t.Errorf("configuration\nbefore %s\nafter  %s", before, after)
		}
		if got := n.exec(t, name, "cat /layer99 && echo $QUOTED && id -u && stat -c %U:%a /home/dev"); !strings.HasPrefix(got, "99\na \"b\" $HOME c\n1234\ndev:") {
			t.Errorf("inside = %q", got)
		}
		d.Desired = proto.ComputeContainerDesiredDeleted
		n.apply(d)
		n.until(t, "removed", func() bool { return n.last(d.ID).Removed })
	})

	t.Run("a volume that is a disk", func(t *testing.T) {
		d := computeSpec("cc-00000000000d", "disk", dev)
		const volume = "vol-00000000000d"
		mount := &d.Mounts[0]
		mount.Rel, mount.Format, mount.LimitBytes = proto.ComputeContainerVolumeRel(volume), proto.ComputeContainerVolumeDisk, 128<<20
		d.MemoryBytes = 512 << 20 // more than is written: the case is about the disk, not about memory
		name := computecontainers.ContainerName(d.ID)
		image := filepath.Join(n.storage, mount.Rel, "disk.img")
		const fill = "dd if=/dev/zero of=/workspace/big bs=1M count=200 2>&1 | grep -c 'No space left' || true"
		attached := func() string { return n.sh(t, "grep -l "+image+" /sys/block/loop*/loop/backing_file || true") }
		n.apply(d)
		n.running(t, d)
		if got := n.exec(t, name, "ls -A /workspace; stat -c %u /workspace; echo mine > /workspace/notes; "+fill); got != "1234\n1" {
			t.Fatalf("over the limit = %q", got)
		}
		n.until(t, "the measured size", func() bool {
			st := n.last(d.ID)
			return st.VolumeQuota && st.VolumeBytes != nil && *st.VolumeBytes > 64<<20 && *st.VolumeBytes <= 128<<20
		})
		d.Mounts = slices.Clone(d.Mounts) // the manager holds the applied body
		d.Mounts[0].LimitBytes = 512 << 20
		n.apply(d)
		n.until(t, "room in the running container", func() bool { return n.exec(t, name, fill) == "0" })
		n.restart() // the agent, while the container runs
		n.apply(d)
		n.running(t, d)
		n.stop(t, &d)
		if got := attached(); got != "" {
			t.Fatalf("attached after the stop: %s", got)
		}
		n.start(t, &d)
		if got := n.exec(t, name, "cat /workspace/notes; rm /workspace/big"); got != "mine" {
			t.Fatalf("after a stop and a start: %q", got)
		}
		d.Desired = proto.ComputeContainerDesiredDeleted
		n.apply(d)
		n.until(t, "removed", func() bool { return n.last(d.ID).Removed })
		if got := attached(); got != "" {
			t.Fatalf("attached after the delete: %s", got)
		}
		n.until(t, "the volume to be erased", func() bool {
			out, err := n.m.VolumeFiles(proto.ComputeContainerVolumeFilesParams{StorageID: 1, VolumeID: volume, Want: proto.ComputeContainerVolumeErased})
			if err != nil {
				t.Fatal(err)
			}
			return out.Done
		})
	})

	t.Run("delete", func(t *testing.T) {
		volume := filepath.Join(n.storage, "volumes", a.ID)
		a.Desired = proto.ComputeContainerDesiredDeleted
		n.apply(a)
		n.until(t, "removed", func() bool { return n.last(a.ID).Removed })
		if out := n.sh(t, n.cli+" ps -a --format '{{.Names}}'"); slices.Contains(strings.Fields(out), nameA) {
			t.Fatalf("containers = %q", out)
		}
		if out := n.sh(t, n.cli+" images --format '{{.Repository}}:{{.Tag}}'"); strings.Contains(out, a.ID+"-b") {
			t.Errorf("binding images left: %q", out)
		}
		if _, err := os.Stat(filepath.Join(volume, "mine")); err != nil {
			t.Errorf("the data volume: %v", err)
		}
	})
}

// computeSpec is a running compute container serving a page on its loopback (8000)
// and on its address (8001); touching /tmp/oom makes it outgrow its memory.
func computeSpec(id, name, image string) proto.ComputeContainer {
	const script = `trap 'exit 0' TERM; mkdir -p /tmp/www; echo loopback-ok > /tmp/www/index.html
httpd -p 127.0.0.1:8000 -h /tmp/www; httpd -p 0.0.0.0:8001 -h /tmp/www
while [ ! -e /tmp/oom ]; do sleep 0.2; done; x=xxxxxxxxxxxxxxxx; while :; do x=$x$x; done`
	return proto.ComputeContainer{
		ID: id, Name: name, Desired: proto.ComputeContainerDesiredRunning, Generation: 1, Binding: 1,
		Image: image, RunProgram: true, Entrypoint: []string{"/bin/sh"}, Command: []string{"-c", script},
		Mounts:    []proto.ComputeContainerMount{{StorageID: 1, Rel: "volumes/" + id, Target: "/workspace", Volume: true, Format: proto.ComputeContainerVolumeDirectory, LimitBytes: 1 << 30}},
		CPUMillis: 500, MemoryBytes: 128 << 20, PidsLimit: 100, ShmBytes: 32 << 20,
		Access: proto.ComputeContainerAccess{AuthorizedKeys: []string{"ssh-ed25519 AAAA first"}},
	}
}

// computeRuntime is what differs between the runtimes the case runs on.
type computeRuntime struct {
	driver func() runtime.Driver
	cli    string
	// imageName are the inspect flags naming a container's image.
	imageName string
	flattens  bool
}

func computeRuntimeUnderTest() computeRuntime {
	if os.Getenv("GPUWORKS_L3_COMPUTE_RUNTIME") == "nerdctl" {
		driver := nerdctl.New()
		return computeRuntime{driver: func() runtime.Driver { return driver }, cli: "nerdctl -n " + nerdctl.Namespace,
			imageName: "--mode=native --format '{{.Image}}'"}
	}
	driver := dockerdrv.New()
	return computeRuntime{driver: func() runtime.Driver { return driver }, cli: "docker", flattens: true,
		imageName: "--format '{{.Config.Image}}'"}
}

type computeNode struct {
	computeRuntime
	cfg     computecontainers.Config
	m       *computecontainers.Manager
	storage string

	mu   sync.Mutex
	seen map[string]proto.ComputeContainerStatus
}

func newComputeNode(t *testing.T) *computeNode {
	n := &computeNode{storage: t.TempDir(), seen: map[string]proto.ComputeContainerStatus{}}
	n.computeRuntime = computeRuntimeUnderTest()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	n.cfg = computecontainers.Config{
		Executable: executable, // see TestMain
		Driver:     n.driver,
		Report: func(st proto.ComputeContainerStatus) {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.seen[st.ID] = st
			t.Logf("status %s %s %s %s", st.ID, st.State, st.Code, st.Message)
		},
		StateDir: t.TempDir(),
		StorageRoot: func(uint) (storagefiles.Root, error) {
			return storagefiles.Root{Dir: n.storage, Ready: true, Writable: true}, nil
		},
		GrantDevices: func(*runtime.WorkloadSpec, []int) error { return nil },
		Poll:         200 * time.Millisecond, Backoff: time.Second, FilterEvery: 2 * time.Second,
		MeasureTick: 200 * time.Millisecond, MeasureEvery: time.Second,
	}
	n.connect()
	t.Cleanup(func() { n.m.Close() })
	return n
}

func (n *computeNode) restart() {
	n.m.Close()
	n.mu.Lock()
	n.seen = map[string]proto.ComputeContainerStatus{}
	n.mu.Unlock()
	n.connect()
}

// connect is the agent starting and hearing the network of the containers.
func (n *computeNode) connect() {
	n.m = computecontainers.New(n.cfg)
	n.m.ApplyUpdate(context.Background(), nil, &proto.ComputeContainerNetwork{Pool: computePool})
}

func (n *computeNode) apply(spec proto.ComputeContainer) {
	n.m.ApplyUpdate(context.Background(), []proto.ComputeContainer{spec}, nil)
}

func (n *computeNode) last(id string) proto.ComputeContainerStatus {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.seen[id]
}

func (n *computeNode) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			n.mu.Lock()
			defer n.mu.Unlock()
			t.Fatalf("never saw %s: %+v", what, n.seen)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (n *computeNode) running(t *testing.T, spec proto.ComputeContainer) {
	t.Helper()
	n.until(t, spec.ID+" running", func() bool {
		st := n.last(spec.ID)
		if st.State == proto.ComputeContainerFailed {
			t.Fatalf("failed: %+v", st)
		}
		return st.State == proto.ComputeContainerRunning && st.Binding == spec.Binding && st.Start == spec.Start
	})
	// The script's servers start just after the container.
	n.until(t, "the server inside", func() bool {
		return n.command("exec", computecontainers.ContainerName(spec.ID), "test", "-f", "/tmp/www/index.html").Run() == nil ||
			spec.Command[1] == ""
	})
}

func (n *computeNode) stop(t *testing.T, spec *proto.ComputeContainer) {
	t.Helper()
	spec.Desired = proto.ComputeContainerDesiredStopped
	n.apply(*spec)
	n.until(t, "stopped", func() bool { return n.last(spec.ID).State == proto.ComputeContainerStopped })
}

func (n *computeNode) start(t *testing.T, spec *proto.ComputeContainer) {
	t.Helper()
	spec.Desired = proto.ComputeContainerDesiredRunning
	spec.Start++
	n.apply(*spec)
	n.running(t, *spec)
}

// command is one call of the runtime's CLI.
func (n *computeNode) command(args ...string) *exec.Cmd {
	words := strings.Fields(n.cli)
	return exec.Command(words[0], append(words[1:], args...)...)
}

func (n *computeNode) sh(t *testing.T, command string) string {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command("sh", "-c", command)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v: %s", command, err, stderr.String())
	}
	return strings.TrimSpace(string(out))
}

func (n *computeNode) exec(t *testing.T, name, command string) string {
	t.Helper()
	out, err := n.command("exec", name, "sh", "-c", command).Output()
	if err != nil {
		t.Fatalf("in %s, %s: %v: %s", name, command, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (n *computeNode) reaches(name, url string) bool {
	return n.command("exec", name, "wget", "-q", "-T", "2", "-O", "/dev/null", url).Run() == nil
}

func (n *computeNode) inspect(t *testing.T, name, format string) string {
	t.Helper()
	return n.sh(t, n.cli+" inspect --format '"+format+"' "+name)
}

// madeFrom is the name of the image the container was made from.
func (n *computeNode) madeFrom(t *testing.T, name string) string {
	t.Helper()
	return n.sh(t, n.cli+" inspect "+n.imageName+" "+name)
}

func (n *computeNode) build(t *testing.T, tag, dockerfile string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := n.command("build", "-t", tag, dir).CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v: %s", tag, err, out)
	}
	return tag
}

func get(url string) (string, error) {
	client := http.Client{Timeout: 3 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return string(body), err
}
