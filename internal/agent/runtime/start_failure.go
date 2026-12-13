package runtime

import (
	"errors"
	"strings"
)

// Causes of a container the runtime refused to create or start. A CLI driver
// marks the error of a failed `run` or `start` with one of these (or with
// ErrNoSpace, ErrRegistryRefused) where the CLI ran; callers use errors.Is and
// never read the error text.
var (
	// ErrGPUDriverMismatch: the NVIDIA userspace libraries on the node are
	// another version than its loaded kernel module (NVML "driver/library
	// version mismatch"): the libraries were upgraded and the module was not
	// reloaded. No container that asks for GPUs starts until the node is
	// rebooted or the module reloaded.
	ErrGPUDriverMismatch = errors.New("NVIDIA driver libraries do not match the loaded kernel module")
	// ErrGPURuntimeMissing: the runtime cannot give a container NVIDIA GPUs:
	// no NVIDIA runtime or device driver is configured, or
	// nvidia-container-cli failed to set the GPUs up.
	ErrGPURuntimeMissing = errors.New("the NVIDIA container runtime is missing or failed")
	// ErrPortInUse: a host port the container publishes is already taken.
	ErrPortInUse = errors.New("a published host port is already in use")
)

// MarkStartFailure returns err classified as kind without changing its text,
// like MarkPullFailure. A nil kind or err returns err unchanged.
func MarkStartFailure(err, kind error) error { return MarkPullFailure(err, kind) }

// StartOutputFailure classifies the output of a failed `docker run`/`docker
// start` or `nerdctl run`/`nerdctl start`. The container CLIs report these
// causes only as text (docker exits 125 for every daemon refusal), so the CLI
// drivers call this on the output they captured, right where the CLI ran, and
// mark the error with the result. It returns nil when the output names none
// of them.
func StartOutputFailure(output string) error {
	text := strings.ToLower(output)
	switch {
	case strings.Contains(text, "driver/library version mismatch"):
		// nvidia-container-cli: "initialization error: nvml error:
		// driver/library version mismatch: unknown".
		return ErrGPUDriverMismatch
	case strings.Contains(text, "could not select device driver") && strings.Contains(text, "[[gpu]]"),
		strings.Contains(text, "unknown or invalid runtime name: nvidia"),
		strings.Contains(text, "nvidia-container-cli: initialization error"),
		strings.Contains(text, `"nvidia-container-runtime-hook": executable file not found`),
		strings.Contains(text, `"nvidia-container-cli": executable file not found`):
		// dockerd without the NVIDIA toolkit answers --gpus with `could not
		// select device driver "" with capabilities: [[gpu]]`; a toolkit
		// that cannot load or reach the driver fails in its hook as
		// "nvidia-container-cli: initialization error: ...". Its other
		// refusals ("requirement error": the image needs a newer CUDA
		// driver; "device error": a card is gone) are not this cause.
		return ErrGPURuntimeMissing
	case strings.Contains(text, "no space left on device"), strings.Contains(text, "disk quota exceeded"):
		return ErrNoSpace
	case strings.Contains(text, "port is already allocated"), strings.Contains(text, "address already in use"):
		// dockerd: "Bind for 127.0.0.1:8888 failed: port is already
		// allocated"; nerdctl/rootlesskit: "bind: address already in use".
		return ErrPortInUse
	}
	// The image: `run` pulls a missing one and prints the registry's answer.
	for _, answer := range []string{
		"pull access denied", "repository does not exist", "manifest unknown", "no such image",
		"failed to resolve reference",
	} {
		if strings.Contains(text, answer) {
			return ErrRegistryRefused
		}
	}
	return nil
}

// cliOutputDetail is a failed CLI's output without the usage hint docker
// appends to every refusal ("Run 'docker run --help' for more information",
// "See 'docker start --help'."), its lines joined by "; ".
func cliOutputDetail(output string) string {
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		if line == "" || (strings.Contains(lower, "--help") && (strings.HasPrefix(lower, "run '") || strings.HasPrefix(lower, "see '"))) {
			continue
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "; ")
}

// CLIStartError is the error of a failed `<cli> <verb>` that created or
// started a container: the CLI's own words (without its usage hint) after the
// exit error, marked with the cause StartOutputFailure finds in them.
func CLIStartError(cli, verb string, err error, output string) error {
	if err == nil {
		return nil
	}
	detail := cliOutputDetail(output)
	if detail == "" {
		return &cliStartError{text: cli + " " + verb + ": " + err.Error(), err: err}
	}
	return MarkStartFailure(&cliStartError{text: cli + " " + verb + ": " + err.Error() + ": " + detail, err: err}, StartOutputFailure(output))
}

type cliStartError struct {
	text string
	err  error
}

func (e *cliStartError) Error() string { return e.text }
func (e *cliStartError) Unwrap() error { return e.err }
