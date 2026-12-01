package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"gpuworks.ai/gpuworks/apps/internal/nvidia"
	"gpuworks.ai/gpuworks/apps/internal/runkit"
)

// Where the image installs gpu-burn (see the Dockerfile): the binary and
// the compare.fatbin kernel it loads from its working directory.
const defaultGPUBurn = "/opt/gpu-burn/gpu_burn"

// sigtermThresholdSeconds is gpu-burn's -stts: after the run it sends its
// workers SIGTERM and sleeps this long before checking them (30 s by
// default, added to every run).
const sigtermThresholdSeconds = 5

// nvidiaBurner runs wilicc/gpu-burn on NVIDIA GPUs.
type nvidiaBurner struct {
	Tool   string
	Prober nvidia.Prober
	// Environ is the job's environment; nil is os.Environ.
	Environ func() []string
}

func (b *nvidiaBurner) Name() string { return "nvidia" }

func (b *nvidiaBurner) environ() []string {
	if b.Environ != nil {
		return b.Environ()
	}
	return os.Environ()
}

func (b *nvidiaBurner) Devices(ctx context.Context) ([]runkit.Device, error) {
	env := b.environ()
	return b.Prober.Devices(ctx, runkit.EnvLookup(env))
}

// Command runs gpu-burn on every GPU CUDA sees. gpu-burn reads its options
// loosely (each flag is matched as a substring of every argument and the
// duration is taken as the argument after the options it counted), so the
// arguments are kept to this fixed shape: options first, the duration last,
// no option whose value could contain a flag.
func (b *nvidiaBurner) Command(p Params, _ []runkit.Device) runkit.Command {
	var args []string
	if p.Precision == precisionDouble {
		args = append(args, "-d")
	}
	args = append(args,
		"-m", strconv.Itoa(p.MemoryPercent)+"%",
		"-stts", strconv.Itoa(sigtermThresholdSeconds),
		strconv.Itoa(p.DurationSeconds),
	)
	env := b.environ()
	var set []string
	if _, ok := runkit.LookupEnv(env, "CUDA_DEVICE_ORDER"); !ok {
		// The order nvidia-smi lists GPUs in, so GPU i in gpu-burn's output
		// is device i of the record.
		set = append(set, "CUDA_DEVICE_ORDER=PCI_BUS_ID")
	}
	return runkit.Command{
		Path: b.Tool,
		Args: args,
		Env:  runkit.ToolEnv(env, set),
		Dir:  filepath.Dir(b.Tool),
	}
}

func (b *nvidiaBurner) NewParser() OutputParser { return newGPUBurnParser() }
