package ccentry

import (
	"crypto/tls"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// freePort is a port of the loopback nothing listens on.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("never: %s", what)
		}
	}
}

// The doors follow the settings while the server runs, and a change of one
// leaves the connections of the other alone.
func TestTheDoorsFollowTheSettings(t *testing.T) {
	var settings atomic.Pointer[serverconfig.ComputeContainers]
	settings.Store(&serverconfig.ComputeContainers{})
	b := bus.New()
	d := NewDoors(Config{Settings: func() serverconfig.ComputeContainers { return *settings.Load() }, ServerPorts: func() []int { return []int{8800} },
		Master: "secret", TLS: func() (*tls.Config, error) { return nil, nil }, Bus: b, SettingsTopic: "setting", Log: slog.New(slog.DiscardHandler)})
	d.Open(nil)
	go d.Serve(t.Context())
	set := func(s serverconfig.ComputeContainers) {
		settings.Store(&s)
		b.PublishChange("setting", "compute_containers", "updated")
	}
	if st := d.State(); st.SSH != nil || st.HTTP != nil || st.FromFile || st.SuggestedSSHListen == "" {
		t.Fatalf("shut doors: %+v", st)
	}

	loop := func(port int) string { return net.JoinHostPort("127.0.0.1", strconv.Itoa(port)) }
	sshPort, first, second := freePort(t), freePort(t), freePort(t)
	set(serverconfig.ComputeContainers{SSHListen: []string{loop(sshPort)}, HTTPListen: loop(first)})
	eventually(t, "both listen", func() bool {
		st := d.State()
		return st.SSH != nil && st.SSH.Listening && st.HTTP != nil && st.HTTP.Listening
	})
	if command, _, _ := d.SSH(ccrow.ComputeContainer{ID: "cc-1", State: proto.ComputeContainerRunning}); command != "ssh -J gw@127.0.0.1:"+strconv.Itoa(sshPort)+" root@cc-1" {
		t.Fatalf("command = %q", command)
	}
	if command, config, _ := d.SSH(ccrow.ComputeContainer{ID: "cc-1", State: proto.ComputeContainerRunning, SSHUser: "ubuntu"}); !strings.HasSuffix(command, " ubuntu@cc-1") || !strings.Contains(config, "User ubuntu\n") {
		t.Fatalf("another user: %q, %q", command, config)
	}
	conn, err := net.Dial("tcp", loop(sshPort))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := io.ReadFull(conn, make([]byte, 4)); err != nil {
		t.Fatalf("no SSH greeting: %v", err)
	}

	set(serverconfig.ComputeContainers{SSHListen: []string{loop(sshPort)}, HTTPListen: loop(second)})
	eventually(t, "the pool moves", func() bool {
		pools := d.Pools()
		c, err := net.Dial("tcp", loop(second))
		if err != nil {
			return false
		}
		c.Close()
		return len(pools) == 1 && pools[0].First == second
	})
	if l, err := net.Listen("tcp", loop(first)); err != nil {
		t.Fatalf("the old port is still taken: %v", err)
	} else {
		l.Close()
	}
	_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
	rest := make([]byte, 256)
	for {
		if _, err := conn.Read(rest); err != nil {
			if nerr, ok := err.(net.Error); !ok || !nerr.Timeout() {
				t.Fatalf("the SSH connection ended with a change of the pool: %v", err)
			}
			break
		}
	}

	// Without the bus: who asks right after a change is told of the change.
	settings.Store(&serverconfig.ComputeContainers{SSHListen: []string{loop(sshPort)}, SSHAddress: "gpu.example.com:2200", HTTPListen: loop(second)})
	if st := d.State(); st.SSH == nil || st.SSH.Host != "gpu.example.com" || st.SSH.Port != "2200" || !st.SSH.Listening {
		t.Fatalf("after the public address changed: %+v", st.SSH)
	}

	set(serverconfig.ComputeContainers{})
	eventually(t, "the doors shut", func() bool {
		c, err := net.DialTimeout("tcp", loop(sshPort), time.Second)
		if err == nil {
			c.Close()
		}
		return err != nil && d.State().SSH == nil
	})
	if err := d.Check(serverconfig.ComputeContainers{SSHListen: []string{"0.0.0.0:8800"}}); err == nil {
		t.Fatal("the server's own port was accepted")
	}
}

func TestADoorTellsWhichPortsItCouldNotTake(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	d := NewDoors(Config{File: serverconfig.ComputeContainers{HTTPListen: busy.Addr().String()}, ServerPorts: func() []int { return nil },
		Master: "secret", TLS: func() (*tls.Config, error) { return nil, nil }, Bus: bus.New(), SettingsTopic: "setting", Log: slog.New(slog.DiscardHandler)})
	d.Open(nil)
	go d.Serve(t.Context())
	eventually(t, "the port is reported", func() bool { p := d.Pools(); return len(p) == 1 && slices.Equal(p[0].Unserved, []int{port}) })
	st := d.State()
	if !st.FromFile || st.HTTP.Listening || len(st.HTTP.Failures) != 1 || st.HTTP.Failures[0].Reason != dto.ListenInUse || st.HTTP.Failures[0].Address != busy.Addr().String() {
		t.Fatalf("state = %+v", st.HTTP)
	}
}
