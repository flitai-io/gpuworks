package runtime

import (
	"context"
	"strconv"
	"strings"
	"time"
)

const (
	defaultCLIStopTimeoutSeconds = 10
	// cliStopDeadline bounds inspection, graceful stop and runtime bookkeeping.
	cliStopDeadline = 30 * time.Second
	// MaxCLIStopTimeoutSeconds reserves time within cliStopDeadline for
	// inspection and bookkeeping around the graceful stop.
	MaxCLIStopTimeoutSeconds = 25
)

type cliCommand func(context.Context, time.Duration, ...string) (string, error)

// StopContainerCLI honors the grace period persisted by the container CLI.
// The same deadline covers inspecting the container and waiting for it to stop.
func StopContainerCLI(ctx context.Context, id, timeoutFormat string, inspect, stop cliCommand) error {
	ctx, cancel := context.WithTimeout(ctx, cliStopDeadline)
	defer cancel()
	value, err := inspect(ctx, 3*time.Second, "container", "inspect", "--format", timeoutFormat, id)
	if err != nil {
		// Let the runtime use the saved grace period if inspection is unavailable.
		_, err = stop(ctx, cliStopDeadline, "stop", id)
		return err
	}
	_, err = stop(ctx, cliStopDeadline, "stop", "-t", cliStopTimeout(value), id)
	return err
}

// cliStopTimeout reads the final inspect line, after any CLI warnings.
// Unset, malformed and out-of-budget values keep the legacy grace period.
func cliStopTimeout(output string) string {
	line := strings.TrimSpace(output)
	line = strings.TrimSpace(line[strings.LastIndexByte(line, '\n')+1:])
	seconds, err := strconv.Atoi(line)
	if err != nil || seconds < 0 || seconds > MaxCLIStopTimeoutSeconds {
		seconds = defaultCLIStopTimeoutSeconds
	}
	return strconv.Itoa(seconds)
}

// WorkloadStopGrace reads the same stop timeout flag the container CLIs
// persist. Process-based runtimes use the recorded workload arguments.
func WorkloadStopGrace(args []string, fallback time.Duration) time.Duration {
	for i := len(args) - 1; i >= 0; i-- {
		option, value, inline := strings.Cut(args[i], "=")
		if option != "--stop-timeout" {
			continue
		}
		if !inline && i+1 < len(args) {
			value = args[i+1]
		}
		seconds, err := strconv.Atoi(value)
		if err == nil && seconds >= 0 && seconds <= MaxCLIStopTimeoutSeconds {
			return time.Duration(seconds) * time.Second
		}
		break
	}
	return fallback
}
