//go:build docker

package l3

import (
	"bytes"
	"context"
	"log/slog"
	"net"
	"os/exec"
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

// rankStatuses collects one manager's job run reports.
type rankStatuses struct {
	mu  sync.Mutex
	all []proto.AppJobRunStatus
}

func (s *rankStatuses) report(st proto.AppJobRunStatus) {
	s.mu.Lock()
	s.all = append(s.all, st)
	s.mu.Unlock()
}

func (s *rankStatuses) wait(t *testing.T, id string, done func(proto.AppJobRunStatus) bool) proto.AppJobRunStatus {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		for _, st := range s.all {
			if st.ID == id && done(st) {
				s.mu.Unlock()
				return st
			}
		}
		s.mu.Unlock()
		time.Sleep(100 * time.Millisecond)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("run %s: no such status; got %+v", id, s.all)
	return proto.AppJobRunStatus{}
}

// freePort is a TCP port of the host nothing listens on now.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// Two ranks of a job run over two "nodes" on one host, each through its own
// agent apps manager on the real docker runtime: rank 0 listens on
// MASTER_PORT, rank 1 connects to MASTER_ADDR:MASTER_PORT and says who it is
// from NODE_RANK and NNODES, and both exit 0. It proves the rank variables
// reach the container's environment as sent, the node's network
// (network: host) lets the ranks meet, the /dev/shm size reaches docker, and
// a rank that waits for the others pulls, reports ready and creates nothing
// until released. Each rank's container is named by its run ID, so on one
// docker daemon the two ranks carry run IDs of their own; on two hosts they
// share the run's.
//
//	go test -tags=docker ./test/l3/ -run TestDockerJobRanksMeetOverTheHostNetwork -v
func TestDockerJobRanksMeetOverTheHostNetwork(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		skipDocker(t, err)
	}
	if err := exec.Command("docker", "info").Run(); err != nil {
		skipDocker(t, err)
	}
	if err := exec.Command("docker", "image", "inspect", jobImage).Run(); err != nil {
		if out, err := exec.Command("docker", "pull", jobImage).CombinedOutput(); err != nil {
			skipDocker(t, &pullError{out: string(out), err: err})
		}
	}
	port := freePort(t)
	driver := dockerdrv.New()
	newManager := func(st *rankStatuses) *apps.Manager {
		m := apps.New(apps.Config{
			Log:    slog.Default(),
			Driver: func() runtime.Driver { return driver },
			StorageRoot: func(uint) (storagefiles.Root, error) {
				return storagefiles.Root{}, nil
			},
			StateDir:       t.TempDir(),
			JobPoll:        200 * time.Millisecond,
			JobCancelGrace: 2 * time.Second,
			GrantDevices:   func(*runtime.WorkloadSpec, []int) error { return nil },
			ReportJob:      st.report,
		})
		t.Cleanup(m.Close)
		return m
	}
	statuses := []*rankStatuses{{}, {}}
	managers := []*apps.Manager{newManager(statuses[0]), newManager(statuses[1])}
	scripts := []string{
		// Rank 0: its /dev/shm is the size asked for; it listens and
		// takes rank 1's greeting.
		`[ "$(df -k /dev/shm | awk 'NR==2{print $2}')" = 131072 ] || { echo "shm is not 128 MiB"; exit 4; }
msg=$(nc -l -p "$MASTER_PORT"); echo "rank $NODE_RANK of $NNODES at $NODE_ADDR got: $msg"; [ "$msg" = "rank 1 of 2" ]`,
		// Rank 1: connects to the master until it listens.
		`for i in $(seq 1 100); do echo "rank $NODE_RANK of $NNODES" | nc -w 2 "$MASTER_ADDR" "$MASTER_PORT" && exit 0; sleep 0.2; done; echo "rank 0 never listened"; exit 1`,
	}
	runs := make([]proto.AppJobRun, 2)
	for rank := range runs {
		id := newJobRunID(t)
		t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", apps.JobContainerName(id)).Run() })
		runs[rank] = proto.AppJobRun{
			ID: id, Instance: "app-0123456789ab", App: "comm", Job: "pair", Image: jobImage,
			Entrypoint:  []string{"sh", "-c", scripts[rank]},
			HostNetwork: true, ShmBytes: 128 << 20, Rank: rank, Ranks: 2, WaitForRanks: true,
			Env: map[string]string{
				"NNODES": "2", "NODE_RANK": strconv.Itoa(rank), "NODE_ADDR": "127.0.0.1",
				"MASTER_ADDR": "127.0.0.1", "MASTER_PORT": strconv.Itoa(port), "GPUWORKS_JOB_RUN_ID": id,
			},
		}
	}
	for rank, m := range managers {
		m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{runs[rank]}, false)
	}
	for rank := range runs {
		statuses[rank].wait(t, runs[rank].ID, func(st proto.AppJobRunStatus) bool { return st.State == proto.AppJobReady })
	}
	time.Sleep(500 * time.Millisecond)
	for rank := range runs {
		if st, err := driver.Status(context.Background(), apps.JobContainerName(runs[rank].ID)); err != nil || st.Exists {
			t.Fatalf("rank %d created its container while waiting: %+v %v", rank, st, err)
		}
	}
	// Every rank is ready: the server sends each its body without the wait.
	for rank, m := range managers {
		released := runs[rank]
		released.WaitForRanks = false
		m.ApplyJobRunsUpdate([]proto.AppJobRun{released}, nil)
	}
	for rank := range runs {
		st := statuses[rank].wait(t, runs[rank].ID, func(st proto.AppJobRunStatus) bool { return proto.AppJobRunFinal(st.State) })
		if st.State != proto.AppJobSucceeded || st.ExitCode == nil || *st.ExitCode != 0 {
			var logs bytes.Buffer
			_ = managers[rank].StreamLogs(context.Background(), runs[rank].ID, false, &logs)
			t.Fatalf("rank %d = %+v; logs %q", rank, st, logs.String())
		}
	}
	var logs bytes.Buffer
	if err := managers[0].StreamLogs(context.Background(), runs[0].ID, false, &logs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "rank 0 of 2 at 127.0.0.1 got: rank 1 of 2") {
		t.Fatalf("rank 0's logs = %q", logs.String())
	}
}
