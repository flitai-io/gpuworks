package volumearchive

import (
	"os"

	"golang.org/x/sys/unix"
)

// Sync returns once all of dir's file system is on its disk.
func Sync(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return unix.Syncfs(int(f.Fd()))
}

func mkfifoIn(dir *os.File, name string) error {
	return unix.Mkfifoat(int(dir.Fd()), name, 0o600)
}
