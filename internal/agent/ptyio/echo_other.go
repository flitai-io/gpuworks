//go:build !linux && !darwin

package ptyio

import "os"

// ReadsSecret is always false on platforms without a pty.
func ReadsSecret(master *os.File) (bool, error) { return false, nil }
