//go:build !linux

package opsstats

import "time"

var processBootFallback = time.Now()

func defaultBootClock() time.Duration {
	return time.Since(processBootFallback)
}
