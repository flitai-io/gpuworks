//go:build linux

package opsstats

import (
	"time"

	"golang.org/x/sys/unix"
)

// defaultBootClock reads CLOCK_BOOTTIME on Linux, which includes time spent
// suspended so waking from host suspend does not look like a wall-clock jump
// (ADR 0104 decision 6).
func defaultBootClock() time.Duration {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return time.Since(processBootFallback)
	}
	return time.Duration(ts.Sec)*time.Second + time.Duration(ts.Nsec)
}

var processBootFallback = time.Now()
