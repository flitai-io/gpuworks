// Package nvidia finds the NVIDIA GPUs visible to a job, for the NVIDIA
// backends of the acceptance app's jobs. It shells out to nvidia-smi
// (which the NVIDIA container toolkit mounts into a GPU container) and
// applies CUDA_VISIBLE_DEVICES the way CUDA does, so the list matches what
// a CUDA tool started with the same environment will use.
package nvidia

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"gpuworks.ai/gpuworks/apps/acceptance/internal/kit"
)

// DefaultSMI is nvidia-smi on the PATH.
const DefaultSMI = "nvidia-smi"

// ErrNoSMI means nvidia-smi is not in the container: no NVIDIA GPU was
// given to it.
var ErrNoSMI = errors.New("nvidia-smi is not available")

// Prober lists the visible NVIDIA GPUs.
type Prober struct {
	// SMI is the nvidia-smi executable; empty is DefaultSMI.
	SMI string
	// Timeout bounds the nvidia-smi call; zero is 30 s.
	Timeout time.Duration
}

// Devices lists the GPUs a CUDA tool started with env would see, in CUDA
// ordinal order when CUDA_DEVICE_ORDER is PCI_BUS_ID (the order nvidia-smi
// lists them in; tools are started with that order). An empty list with a
// nil error means nvidia-smi ran and no GPU is visible.
func (p Prober) Devices(ctx context.Context, lookup func(string) (string, bool)) ([]kit.Device, error) {
	devs, _, err := p.View(ctx, lookup)
	return devs, err
}

// View is Devices and, when the container sees the host's GPUs
// (HostView), the CUDA_VISIBLE_DEVICES the tool must be given to use the
// same ones; "" otherwise.
func (p Prober) View(ctx context.Context, lookup func(string) (string, bool)) ([]kit.Device, string, error) {
	smi := p.SMI
	if smi == "" {
		smi = DefaultSMI
	}
	timeout := p.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, smi, "--query-gpu=index,name,uuid", "--format=csv,noheader").Output()
	if errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist) {
		return nil, "", ErrNoSMI
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			msg := strings.TrimSpace(string(out))
			if msg == "" {
				msg = strings.TrimSpace(string(exitErr.Stderr))
			}
			return nil, "", fmt.Errorf("nvidia-smi exited with %d: %s", exitErr.ExitCode(), firstLine(msg))
		}
		return nil, "", fmt.Errorf("nvidia-smi: %w", err)
	}
	all, err := ParseQuery(string(out))
	if err != nil {
		return nil, "", err
	}
	if host, ok := HostView(lookup, len(all)); ok {
		return ApplyVisible(all, host), host, nil
	}
	visible, set := lookup("CUDA_VISIBLE_DEVICES")
	if !set {
		return all, "", nil
	}
	return ApplyVisible(all, visible), "", nil
}

// HostView reports whether the container sees more GPUs (seen) than the
// platform granted the job, as a privileged container sees the host's:
// the platform's CUDA_VISIBLE_DEVICES counts the granted cards from 0 as
// if only they were there, which would select the host's first cards
// instead. Then the granted cards are their host indexes
// ($GPUWORKS_GPU_INDEXES, in the host's order), and the tool must be given
// them as its CUDA_VISIBLE_DEVICES.
func HostView(lookup func(string) (string, bool), seen int) (string, bool) {
	raw, _ := lookup("GPUWORKS_GPU_INDEXES")
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	n := len(strings.Split(raw, ","))
	if seen <= n {
		return "", false
	}
	return strings.ReplaceAll(raw, " ", ""), true
}

// ParseQuery reads `nvidia-smi --query-gpu=index,name,uuid
// --format=csv,noheader`: one "0, NVIDIA H100 80GB HBM3, GPU-…" per GPU.
// Devices are numbered by their position in that list, the CUDA ordinal
// under CUDA_DEVICE_ORDER=PCI_BUS_ID; nvidia-smi's own index is only
// checked to be a number.
func ParseQuery(out string) ([]kit.Device, error) {
	var devs []kit.Device
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) < 3 {
			return nil, fmt.Errorf("nvidia-smi: unexpected line %q", line)
		}
		if _, err := strconv.Atoi(strings.TrimSpace(fields[0])); err != nil {
			return nil, fmt.Errorf("nvidia-smi: unexpected index in %q", line)
		}
		name := strings.TrimSpace(strings.Join(fields[1:len(fields)-1], ","))
		uuid := strings.TrimSpace(fields[len(fields)-1])
		devs = append(devs, kit.Device{Index: len(devs), Name: name, UUID: uuid})
	}
	return devs, nil
}

// ApplyVisible selects and reorders all (in nvidia-smi order) by the value
// of CUDA_VISIBLE_DEVICES, as CUDA does: comma-separated indices or GPU
// UUID prefixes, read up to the first entry that names no device. The
// result is renumbered 0..n-1, the ordinals the tool will use.
func ApplyVisible(all []kit.Device, visible string) []kit.Device {
	var out []kit.Device
	used := map[int]bool{}
	for _, entry := range strings.Split(visible, ",") {
		entry = strings.TrimSpace(entry)
		pos := -1
		if n, err := strconv.Atoi(entry); err == nil {
			if n >= 0 && n < len(all) {
				pos = n
			}
		} else if strings.HasPrefix(entry, "GPU-") {
			for i, d := range all {
				if strings.HasPrefix(d.UUID, entry) {
					pos = i
					break
				}
			}
		}
		if pos < 0 || used[pos] {
			break
		}
		used[pos] = true
		d := all[pos]
		d.Index = len(out)
		out = append(out, d)
	}
	return out
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}
