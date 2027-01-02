//go:build darwin

package ptyio

import (
	"os"

	"golang.org/x/sys/unix"
)

// ReadsSecret reports whether a program on the pty behind master is reading a
// line it does not want shown: ECHO off while ICANON is still on, which is how
// sudo, ssh, passwd and getpass prompt. ECHO off alone says nothing: readline
// and full-screen programs turn both off and draw the input themselves, so at
// a bash prompt ECHO is always off.
//
// It goes through SyscallConn to keep master nonblocking.
func ReadsSecret(master *os.File) (bool, error) {
	var secret bool
	err := control(master, func(fd int) error {
		t, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
		if err != nil {
			return err
		}
		secret = t.Lflag&unix.ECHO == 0 && t.Lflag&unix.ICANON != 0
		return nil
	})
	return secret, err
}
