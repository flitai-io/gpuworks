//go:build !linux

package ccguest

import (
	"fmt"
	"os"
)

// Main runs inside a Linux container only.
func Main([]string) int {
	fmt.Fprintln(os.Stderr, "compute containers run on Linux")
	return 1
}
