package apps

import (
	"context"
	"slices"
	"testing"

	"gpuworks.ai/gpuworks/internal/proto"
)

// A --device whose host path the node lacks is left out, in either
// spelling and with or without a container path; every other option,
// and a device the node has, passes unchanged.
func TestDropMissingDevices(t *testing.T) {
	has := map[string]bool{"/dev/kfd": true}
	exists := func(p string) bool { return has[p] }
	args := []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK",
		"--device=/dev/infiniband/uverbs0:/dev/infiniband/uverbs0", "--device", "/dev/kfd:/dev/kfd:rwm", "--device=/dev/kfd", "--ipc=host"}
	kept, dropped := dropMissingDevices(args, exists)
	if want := []string{"--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK", "--device", "/dev/kfd:/dev/kfd:rwm", "--device=/dev/kfd", "--ipc=host"}; !slices.Equal(kept, want) {
		t.Fatalf("kept = %q, want %q", kept, want)
	}
	if want := []string{"/dev/infiniband", "/dev/infiniband/uverbs0"}; !slices.Equal(dropped, want) {
		t.Fatalf("dropped = %q, want %q", dropped, want)
	}
	has["/dev/infiniband"], has["/dev/infiniband/uverbs0"] = true, true
	if kept, dropped := dropMissingDevices(args, exists); !slices.Equal(kept, args) || len(dropped) != 0 {
		t.Fatalf("a node with every device = %q %q", kept, dropped)
	}
	// A trailing --device with no value is not this function's to judge.
	if kept, _ := dropMissingDevices([]string{"--device"}, exists); !slices.Equal(kept, []string{"--device"}) {
		t.Fatalf("a dangling --device = %q", kept)
	}
	if kept, dropped := dropMissingDevices(nil, exists); len(kept) != 0 || len(dropped) != 0 {
		t.Fatalf("no options = %q %q", kept, dropped)
	}
}

// A job that declares rdma: true on a node without RDMA devices starts:
// its container gets the memlock limit and IPC_LOCK but no --device for
// the missing verbs devices; on a node that has them it gets them too.
func TestRDMAJobStartsWithoutTheDevicesTheNodeLacks(t *testing.T) {
	rdmaArgs := []string{"--device", "/dev/infiniband", "--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}
	for _, c := range []struct {
		name string
		has  bool
		want []string
	}{
		{"no RDMA", false, []string{"--ulimit", "memlock=-1", "--cap-add", "IPC_LOCK"}},
		{"RDMA", true, rdmaArgs},
	} {
		t.Run(c.name, func(t *testing.T) {
			var asked []string
			j := newJobHarness(t, func(cfg *Config) {
				cfg.DevicePathExists = func(p string) bool { asked = append(asked, p); return c.has }
			})
			run := j.run()
			run.DockerArgs = append([]string(nil), rdmaArgs...)
			j.m.ApplyJobRunsSync(context.Background(), []proto.AppJobRun{run}, false)
			j.jobs.wait(t, proto.AppJobRunning)
			if got := j.driver.lastRun().DockerArgs; !slices.Equal(got, c.want) {
				t.Fatalf("docker args = %q, want %q", got, c.want)
			}
			if !slices.Equal(asked, []string{"/dev/infiniband"}) {
				t.Fatalf("paths looked at = %q", asked)
			}
		})
	}
}
