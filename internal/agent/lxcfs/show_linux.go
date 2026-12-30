package lxcfs

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"

	"golang.org/x/sys/unix"
)

// Show brings the lxcfs files of the container whose first process is pid up
// to date with the node's lxcfs, and takes them off when the node has none.
// It costs two reads of a mount table when nothing changed. verify is asked,
// with the container's mount namespace held open, whether pid is still that
// container's. It returns which numbers the container sees from then on.
func (v *Viewer) Show(pid int, verify func() error) (Shown, error) {
	process := strconv.Itoa(pid)
	mounted, err := mountsOf(process)
	if err != nil {
		return Shown{}, err
	}
	device, dir, offered, err := source()
	if err != nil {
		return Shown{}, err
	}
	c := changeFor(device, offered, mounted)
	if len(c.mount)+len(c.unmount) == 0 {
		return v.shown(device, offered), nil
	}
	ns, err := os.Open("/proc/" + process + "/ns/mnt")
	if err != nil {
		return Shown{}, err
	}
	defer func() { _ = ns.Close() }()
	if err := verify(); err != nil {
		return Shown{}, err
	}
	own, err := os.Stat("/proc/thread-self/ns/mnt")
	if err != nil {
		return Shown{}, err
	}
	if theirs, err := ns.Stat(); err != nil || os.SameFile(own, theirs) {
		return Shown{}, errors.Join(errors.New("the process has no mount namespace of its own"), err)
	}
	if err := onSpareThread(func() error { return apply(int(ns.Fd()), dir, c) }); err != nil {
		return Shown{}, err
	}
	return v.shown(device, offered), nil
}

// onSpareThread runs f on a thread that ends with it: f leaves the agent's
// mount namespace and does not come back. The goroutine ends locked to its
// thread, which ends every thread but the process's first. That one would
// stay, in the container's namespace, and it is what /proc/self shows; a
// goroutine that finds itself on it holds it and hands f to another.
func onSpareThread(f func() error) error {
	done := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if unix.Gettid() == unix.Getpid() {
			done <- onSpareThread(f)
			runtime.UnlockOSThread()
			return
		}
		done <- f()
	}()
	return <-done
}

// apply carries out c in the mount namespace ns, on a thread given up for it.
func apply(ns int, dir string, c change) error {
	trees := make([]int, len(c.mount))
	defer func() {
		for _, fd := range trees {
			if fd > 0 {
				_ = unix.Close(fd)
			}
		}
	}()
	for i, f := range c.mount {
		fd, err := unix.OpenTree(unix.AT_FDCWD, dir+f, unix.OPEN_TREE_CLONE|unix.OPEN_TREE_CLOEXEC)
		if err != nil {
			return fmt.Errorf("copy the mount of %s: %w", f, err)
		}
		trees[i] = fd
	}
	if err := unix.Unshare(unix.CLONE_FS); err != nil {
		return fmt.Errorf("leave the agent's root: %w", err)
	}
	if err := unix.Setns(ns, unix.CLONE_NEWNS); err != nil {
		return fmt.Errorf("enter the container's mount namespace: %w", err)
	}
	for _, path := range c.unmount {
		if err := unix.Unmount(path, unix.MNT_DETACH|unix.UMOUNT_NOFOLLOW); err != nil {
			return fmt.Errorf("unmount %s: %w", path, err)
		}
	}
	for i, f := range c.mount {
		if err := unix.MoveMount(trees[i], "", unix.AT_FDCWD, f, unix.MOVE_MOUNT_F_EMPTY_PATH); err != nil {
			return fmt.Errorf("mount %s: %w", f, err)
		}
	}
	return nil
}
