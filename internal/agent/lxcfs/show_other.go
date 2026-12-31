//go:build !linux

package lxcfs

// Show does nothing: lxcfs is a Linux program.
func (v *Viewer) Show(int, func() error) (Shown, error) { return Shown{}, nil }
