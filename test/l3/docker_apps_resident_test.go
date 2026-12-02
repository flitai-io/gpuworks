//go:build docker

package l3

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/agent/apps"
	"gpuworks.ai/gpuworks/internal/proto"
)

// A resident app instance runs through the real agent apps manager on the real
// docker runtime: it is pulled (present locally), created in the host network
// with its storage directories bound (the read-only one created by the agent),
// probed until its web port answers and reported running; a new generation
// replaces its container; a stop removes the container and the node-local
// listeners but keeps the data; a start brings it back; removing the instance
// takes its container with it and leaves the data.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppResidentLifecycle -v
func TestDockerAppResidentLifecycle(t *testing.T) {
	rig := newAppRig(t)
	id := newAppID(t)
	spec := rig.spec(t, id)
	spec.GatewayPort = reservePort(t)
	name := apps.ContainerName(id)
	var firstContainer string

	t.Run("start_runs_the_container_and_binds_the_data_directories", func(t *testing.T) {
		rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
		running := rig.waitStatus(id, 90*time.Second, "running", runningGen(1))
		if running.Code != "" || running.Sandbox != nil {
			t.Fatalf("running status = %+v", running)
		}
		info := inspectContainer(t, name)
		firstContainer = info.ID
		if !info.State.Running || info.HostConfig.NetworkMode != "host" {
			t.Fatalf("container running=%v network=%q", info.State.Running, info.HostConfig.NetworkMode)
		}
		if info.Config.Labels[apps.LabelInstance] != id || info.Config.Labels[apps.LabelGeneration] != "1" || info.Config.Labels[apps.LabelApp] != appName {
			t.Fatalf("labels = %v", info.Config.Labels)
		}
		if info.Config.Labels[proto.SandboxLabel] != "" {
			t.Fatalf("the app container carries the sandbox label: %v", info.Config.Labels)
		}

		// Mounts: each source is the resolved directory below the app's data
		// directory, read-write except the one asked read-only.
		base := filepath.Join(rig.storage, filepath.FromSlash(proto.AppDataRel(appName)))
		real, err := filepath.EvalSymlinks(base)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]struct {
			source string
			rw     bool
		}{
			"/data/app":      {real, true},
			"/data/instance": {filepath.Join(real, id), true},
			"/data/ro":       {filepath.Join(real, "shared-ro"), false},
		}
		for _, m := range info.Mounts {
			if w, ok := want[m.Destination]; ok && m.Source == w.source && m.RW == w.rw {
				delete(want, m.Destination)
			}
		}
		if len(want) != 0 {
			t.Fatalf("missing mounts %v in %+v", want, info.Mounts)
		}
		// The agent created the read-only directory: nobody else was
		// expected to, and a bind of a missing source would have failed.
		if st, err := os.Stat(filepath.Join(base, "shared-ro")); err != nil || !st.IsDir() || st.Mode().Perm() != 0o775 {
			t.Fatalf("read-only mount directory = %v, %v", st, err)
		}

		// The environment: the server's variables, the node's proxy and
		// time zone, and the loopback kept out of the proxy.
		env := appEnv(t, spec.WebPort)
		if env["FAKE_APP_MARK"] != id || env["TZ"] != "Asia/Shanghai" || env["HTTP_PROXY"] != "http://proxy.invalid:3128" || env["http_proxy"] != "http://proxy.invalid:3128" {
			t.Fatalf("env = %v", env)
		}
		if env["NO_PROXY"] != "corp.example,127.0.0.1,localhost,::1" {
			t.Fatalf("NO_PROXY = %q", env["NO_PROXY"])
		}
		if env["DOCKER_HOST"] != "" {
			t.Fatalf("an app that asked for no sandbox got DOCKER_HOST %q", env["DOCKER_HOST"])
		}

		// The app wrote into its instance directory and can write where it
		// may; the read-only bind refuses.
		marker, err := os.ReadFile(filepath.Join(rig.instanceDir(id), "fake-app.marker"))
		if err != nil || strings.TrimSpace(string(marker)) != id {
			t.Fatalf("marker = %q, %v", marker, err)
		}
		for dir, wantOK := range map[string]bool{"/data/instance": true, "/data/app": true, "/data/ro": false} {
			got := appCall(t, spec.WebPort, "/write?dir="+q(dir))
			if got.OK == nil || *got.OK != wantOK {
				t.Fatalf("write into %s = %+v, want ok=%v", dir, got, wantOK)
			}
			if !wantOK && !strings.Contains(got.Error, "read-only") {
				t.Fatalf("write into %s failed as %q, want a read-only file system", dir, got.Error)
			}
		}

		status, body, err := appHTTP(t, spec.WebPort, "/page")
		if err != nil || status != 200 || !strings.Contains(body, "fake-app page path=/page") {
			t.Fatalf("web page = %d %q %v", status, body, err)
		}
		var logs bytes.Buffer
		if err := rig.m.StreamLogs(context.Background(), id, false, &logs); err != nil || !strings.Contains(logs.String(), "fake-app listening on 127.0.0.1:"+strconv.Itoa(spec.WebPort)) {
			t.Fatalf("logs = %q, %v", logs.String(), err)
		}
		// The gateway endpoint listens on the node's loopback.
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(spec.GatewayPort)), 3*time.Second)
		if err != nil {
			t.Fatalf("gateway endpoint: %v", err)
		}
		_ = conn.Close()
	})
	if t.Failed() {
		return
	}

	t.Run("new_generation_replaces_the_container_and_keeps_the_data", func(t *testing.T) {
		spec.Generation = 2
		spec.Env = map[string]string{"FAKE_APP_MARK": id + "-gen2"}
		mark := rig.mark()
		rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
		rig.waitAfter(mark, id, 90*time.Second, "running at generation 2", runningGen(2))
		info := inspectContainer(t, name)
		if info.ID == firstContainer || info.Config.Labels[apps.LabelGeneration] != "2" || !info.State.Running {
			t.Fatalf("container after the new generation: id %s (was %s) labels %v", info.ID, firstContainer, info.Config.Labels)
		}
		if got := appEnv(t, spec.WebPort)["FAKE_APP_MARK"]; got != id+"-gen2" {
			t.Fatalf("the new environment did not reach the app: %q", got)
		}
		// The first generation's marker was overwritten by the second's own
		// write into the same directory: the data outlives the container.
		marker, err := os.ReadFile(filepath.Join(rig.instanceDir(id), "fake-app.marker"))
		if err != nil || strings.TrimSpace(string(marker)) != id+"-gen2" {
			t.Fatalf("marker = %q, %v", marker, err)
		}
	})
	if t.Failed() {
		return
	}

	t.Run("stop_removes_the_container_and_listeners_and_keeps_the_data", func(t *testing.T) {
		spec.Running = false
		mark := rig.mark()
		rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
		rig.waitAfter(mark, id, 60*time.Second, "stopped", isState(proto.AppStopped))
		if containerExists(name) {
			t.Fatal("the stopped instance's container is still there")
		}
		for _, port := range []int{spec.WebPort, spec.GatewayPort} {
			if conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second); err == nil {
				_ = conn.Close()
				t.Fatalf("port %d still accepts connections after the stop", port)
			}
		}
		if _, err := os.Stat(filepath.Join(rig.instanceDir(id), "fake-app.marker")); err != nil {
			t.Fatalf("the instance data went with the container: %v", err)
		}
		// A stopped instance is reported once, not retried.
		time.Sleep(time.Second)
		if containerExists(name) {
			t.Fatal("the stopped instance's container came back")
		}
	})
	if t.Failed() {
		return
	}

	t.Run("start_runs_it_again_from_the_same_data", func(t *testing.T) {
		spec.Running, spec.Generation = true, 3
		spec.Env = map[string]string{"FAKE_APP_MARK": id + "-gen3"}
		mark := rig.mark()
		rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
		rig.waitAfter(mark, id, 90*time.Second, "running at generation 3", runningGen(3))
		status, _, err := appHTTP(t, spec.WebPort, "/page")
		if err != nil || status != 200 {
			t.Fatalf("web page after the restart = %d %v", status, err)
		}
		if info := inspectContainer(t, name); info.Config.Labels[apps.LabelGeneration] != "3" {
			t.Fatalf("labels = %v", info.Config.Labels)
		}
	})
	if t.Failed() {
		return
	}

	t.Run("removal_takes_the_container_and_leaves_the_data", func(t *testing.T) {
		mark := rig.mark()
		rig.m.SetDesiredFull(nil)
		rig.waitAfter(mark, id, 60*time.Second, "removing", isState(proto.AppRemoving))
		rig.waitAfter(mark, id, 60*time.Second, "stopped after the removal", isState(proto.AppStopped))
		eventuallyTrue(t, 30*time.Second, "the manager to forget the instance", func() (bool, string) {
			return len(rig.m.IDs()) == 0, strings.Join(rig.m.IDs(), ",")
		})
		if containerExists(name) {
			t.Fatal("the removed instance's container is still there")
		}
		if _, err := os.Stat(filepath.Join(rig.instanceDir(id), "fake-app.marker")); err != nil {
			t.Fatalf("the instance data was removed with the instance: %v", err)
		}
	})
}

// A restarted agent (a new manager over the same state directory) adopts the
// container that still runs the desired generation instead of recreating it,
// and recreates it when the desired generation moved while the agent was away.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppRestartedAgentAdoptsTheRunningContainer -v
func TestDockerAppRestartedAgentAdoptsTheRunningContainer(t *testing.T) {
	rig := newAppRig(t)
	id := newAppID(t)
	spec := rig.spec(t, id)
	spec.GatewayPort = reservePort(t)
	name := apps.ContainerName(id)

	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	rig.waitStatus(id, 90*time.Second, "running", runningGen(1))
	before := inspectContainer(t, name).ID
	// Closing the manager is an agent going away: the container keeps running.
	rig.m.Close()
	if !inspectContainer(t, name).State.Running {
		t.Fatal("closing the manager stopped the container")
	}

	second, _ := rig.manager()
	mark := rig.mark()
	second.SetDesiredFull([]proto.AppDesiredState{spec})
	rig.waitAfter(mark, id, 60*time.Second, "running again", runningGen(1))
	if after := inspectContainer(t, name).ID; after != before {
		t.Fatalf("the restarted agent recreated the container: %s -> %s", before, after)
	}
	// The adopted instance has its gateway endpoint back.
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(spec.GatewayPort)), 3*time.Second)
	if err != nil {
		t.Fatalf("gateway endpoint of the adopted instance: %v", err)
	}
	_ = conn.Close()

	second.Close()
	third, _ := rig.manager()
	spec.Generation = 2
	mark = rig.mark()
	third.SetDesiredFull([]proto.AppDesiredState{spec})
	rig.waitAfter(mark, id, 90*time.Second, "running at generation 2", runningGen(2))
	if after := inspectContainer(t, name); after.ID == before || after.Config.Labels[apps.LabelGeneration] != "2" {
		t.Fatalf("a new generation did not replace the container: %s labels %v", after.ID, after.Config.Labels)
	}
}

// A container that exits is reported failed with its exit code and created
// again after the backoff: the container has no restart policy of its own.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppExitedContainerIsReportedAndRecreated -v
func TestDockerAppExitedContainerIsReportedAndRecreated(t *testing.T) {
	rig := newAppRig(t)
	id := newAppID(t)
	spec := rig.spec(t, id)
	name := apps.ContainerName(id)

	rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
	rig.waitStatus(id, 90*time.Second, "running", runningGen(1))
	before := inspectContainer(t, name).ID
	mark := rig.mark()
	if status, _, err := appHTTP(t, spec.WebPort, "/exit?code=7"); err != nil || status != 200 {
		t.Fatalf("exit request = %d %v", status, err)
	}
	failed := rig.waitAfter(mark, id, 60*time.Second, "failed", isState(proto.AppFailed))
	if failed.Code != proto.ErrorAppStart || !strings.Contains(failed.Message, "code 7") {
		t.Fatalf("failed status = %+v, want %s with the exit code 7", failed, proto.ErrorAppStart)
	}
	rig.waitAfter(mark, id, 90*time.Second, "running again", runningGen(1))
	if after := inspectContainer(t, name); after.ID == before || !after.State.Running {
		t.Fatalf("the exited container was not replaced: %s -> %s", before, after.ID)
	}
	status, _, err := appHTTP(t, spec.WebPort, "/page")
	if err != nil || status != 200 {
		t.Fatalf("web page after the recreation = %d %v", status, err)
	}
}

// What cannot start is reported with its code and leaves no container: an
// image no source has, a web port someone else holds, a mount outside the
// app's data directory. A new generation that fixes it runs.
//
//	go test -tags=docker ./test/l3/ -run TestDockerAppStartFailuresAreReportedWithTheirCodes -v
func TestDockerAppStartFailuresAreReportedWithTheirCodes(t *testing.T) {
	rig := newAppRig(t)

	failing := func(t *testing.T, spec proto.AppDesiredState, code string) proto.AppStatus {
		t.Helper()
		mark := rig.mark()
		rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
		st := rig.waitAfter(mark, spec.ID, 90*time.Second, "failed", isState(proto.AppFailed))
		if st.Code != code || st.Message == "" {
			t.Fatalf("failed status = %+v, want code %s with a message", st, code)
		}
		if containerExists(apps.ContainerName(spec.ID)) {
			t.Fatal("a failed start left a container")
		}
		return st
	}

	t.Run("image_no_source_has", func(t *testing.T) {
		id := newAppID(t)
		spec := rig.spec(t, id)
		// Nothing listens on port 1: the pull fails at once, offline too.
		spec.Image = "127.0.0.1:1/gpuworks-l3/missing-app:1"
		failing(t, spec, proto.ErrorAppImagePull)
	})

	t.Run("web_port_in_use", func(t *testing.T) {
		id := newAppID(t)
		spec := rig.spec(t, id)
		ln, err := net.Listen("tcp", net.JoinHostPort("", strconv.Itoa(spec.WebPort)))
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		st := failing(t, spec, proto.ErrorAppPortInUse)
		if !strings.Contains(st.Message, strconv.Itoa(spec.WebPort)) {
			t.Fatalf("message = %q", st.Message)
		}
	})

	t.Run("mount_outside_the_apps_data_directory", func(t *testing.T) {
		id := newAppID(t)
		spec := rig.spec(t, id)
		spec.Mounts = []proto.AppMount{{StorageID: 1, Rel: proto.AppDataRel("other-app"), Target: "/data/other"}}
		failing(t, spec, proto.ErrorAppMount)
		if _, err := os.Stat(filepath.Join(rig.storage, filepath.FromSlash(proto.AppDataRel("other-app")))); err == nil {
			t.Fatal("the refused mount's directory was created")
		}
	})

	t.Run("a_new_generation_recovers", func(t *testing.T) {
		id := newAppID(t)
		spec := rig.spec(t, id)
		spec.Image = "127.0.0.1:1/gpuworks-l3/missing-app:1"
		failing(t, spec, proto.ErrorAppImagePull)
		spec.Image, spec.Generation = rig.image, 2
		mark := rig.mark()
		rig.m.SetDesiredFull([]proto.AppDesiredState{spec})
		rig.waitAfter(mark, id, 90*time.Second, "running at generation 2", runningGen(2))
		if status, _, err := appHTTP(t, spec.WebPort, "/page"); err != nil || status != 200 {
			t.Fatalf("web page = %d %v", status, err)
		}
	})
}
