//go:build darwin

package ptyio

import (
	"os"

	"golang.org/x/sys/unix"
)

// EchoEnabled reports whether local terminal echo (ECHO) is currently enabled
// on the PTY behind master, using SyscallConn to preserve nonblocking mode.
func EchoEnabled(master *os.File) (bool, error) {
	var on bool
	err := control(master, func(fd int) error {
		t, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
		if err != nil {
			return err
		}
		on = (t.Lflag & unix.ECHO) != 0
		return nil
	})
	return on, err
}
