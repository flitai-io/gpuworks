package app

import (
	"path/filepath"
	"slices"
	"sync/atomic"
)

// The directories compute containers have bound are in use as an instance's
// mounts are: the storage owner asks for them beside the engine's, both before
// it takes a mount down (mountBusy) and before it forces a hung one off
// (storageUsers).

// computeContainerDirsReader returns the host directories bound into compute
// containers' containers; running: only into those that run or are about to.
type computeContainerDirsReader func(running bool) []string

// computeContainerDirs is the late-bound source of those directories: the storage
// owner is built before the compute container manager.
type computeContainerDirs struct {
	read atomic.Pointer[computeContainerDirsReader]
}

func (w *computeContainerDirs) set(read computeContainerDirsReader) { w.read.Store(&read) }

// within reports whether a compute container has bound something at or below dir.
func (w *computeContainerDirs) within(dir string, running bool) bool {
	if w == nil {
		return false
	}
	read := w.read.Load()
	return read != nil && slices.ContainsFunc((*read)(running), func(source string) bool {
		return pathWithin(dir, filepath.Clean(source))
	})
}
