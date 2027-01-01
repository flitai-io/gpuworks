//go:build !linux && !darwin

package ptyio

import "os"

// EchoEnabled defaults to true on unsupported platforms.
func EchoEnabled(master *os.File) (bool, error) { return true, nil }
