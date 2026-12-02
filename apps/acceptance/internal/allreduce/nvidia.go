package allreduce

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/nvidia"
	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// defaultNCCLTests is where the image installs the nccl-tests binaries
// (<collective>_perf), built without MPI.
const defaultNCCLTests = "/opt/nccl-tests/bin"

// ncclTester runs NVIDIA/nccl-tests on NVIDIA GPUs.
type ncclTester struct {
	// Dir holds the <collective>_perf binaries.
	Dir    string
	Prober nvidia.Prober
	// Environ is the job's environment; nil is os.Environ.
	Environ func() []string
}

func (n *ncclTester) Name() string { return "nvidia" }

func (n *ncclTester) environ() []string {
	if n.Environ != nil {
		return n.Environ()
	}
	return os.Environ()
}

func (n *ncclTester) Devices(ctx context.Context) ([]kit.Device, error) {
	env := n.environ()
	return n.Prober.Devices(ctx, kit.EnvLookup(env))
}

// Command runs one nccl-tests process over every visible GPU (-g), sizes
// doubling from MIN_BYTES to MAX_BYTES, with the rank variables of w.
func (n *ncclTester) Command(p Params, w World, devices []kit.Device) kit.Command {
	check := "0"
	if p.Check {
		check = "1"
	}
	args := []string{
		"-b", p.MinBytes,
		"-e", p.MaxBytes,
		"-f", "2",
		"-g", strconv.Itoa(len(devices)),
		"-n", strconv.Itoa(p.Iters),
		"-c", check,
	}
	env := n.environ()
	set, drop := ncclWorldEnv(w)
	if _, ok := kit.LookupEnv(env, "CUDA_DEVICE_ORDER"); !ok {
		// The order nvidia-smi lists GPUs in, the order of the record.
		set = append(set, "CUDA_DEVICE_ORDER=PCI_BUS_ID")
	}
	return kit.Command{
		Path: filepath.Join(n.Dir, p.Test+"_perf"),
		Args: args,
		Env:  kit.ToolEnv(env, set, drop...),
	}
}

func (n *ncclTester) NewParser() OutputParser { return newNCCLTestsParser() }
