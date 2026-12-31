//go:build !linux

package volumearchive

import (
	"errors"
	"os"
)

// Compute containers run on Linux only.

func Sync(string) error { return errors.ErrUnsupported }

func mkfifoIn(*os.File, string) error { return errors.ErrUnsupported }

func whiteoutIn(*os.File, string) error { return errors.ErrUnsupported }
