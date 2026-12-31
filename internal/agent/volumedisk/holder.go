package volumedisk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// HeldError refuses an image another host has attached.
type HeldError struct{ Host, File string }

func (e *HeldError) Error() string {
	return fmt.Sprintf("the volume's disk is attached on host %q; if that host is gone for good, delete %s", e.Host, e.File)
}

// holderFile says which host has image attached. It lies beside the image, so
// that every host that reaches the image sees it.
func holderFile(image string) string { return image + ".holder" }

// claim makes this host the holder of image, unless another one is.
func (t Tool) claim(image string) error {
	self, err := t.self()
	if err != nil {
		return err
	}
	file := holderFile(image)
	f, err := os.OpenFile(file, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return heldBy(file, self)
	}
	if err != nil {
		return err
	}
	_, err = f.WriteString(self)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		// An empty file would name nobody and refuse everybody.
		return errors.Join(err, os.Remove(file))
	}
	return nil
}

func heldBy(file, self string) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if holder := string(b); holder != self {
		host, _, _ := strings.Cut(holder, " ")
		return &HeldError{Host: host, File: file}
	}
	return nil
}

// Release lets another host attach image. Only a detached disk may be
// released. An image this host does not hold is left as it is.
func (t Tool) Release(image string) error {
	self, err := t.self()
	if err != nil {
		return err
	}
	file := holderFile(image)
	err = heldBy(file, self)
	var held *HeldError
	if errors.Is(err, fs.ErrNotExist) || errors.As(err, &held) {
		return nil
	}
	if err != nil {
		return err
	}
	// A container that was given the host's mounts can keep the disk in use
	// after it is unmounted here.
	used, err := t.backing()
	if err != nil {
		return err
	}
	if slices.Contains(used, image) {
		return fmt.Errorf("%s is still in use on this host", image)
	}
	return os.Remove(file)
}

// backing are the files behind the host's loop devices.
func (t Tool) backing() ([]string, error) {
	if t.Backing != nil {
		return t.Backing()
	}
	files, err := filepath.Glob("/sys/block/loop*/loop/backing_file")
	if err != nil {
		return nil, err
	}
	var out []string
	for _, file := range files {
		b, err := os.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			continue // gone since
		}
		if err != nil {
			return nil, err
		}
		out = append(out, strings.TrimSpace(string(b)))
	}
	return out, nil
}

// self is this host: its name, and its machine ID since names repeat. Neither
// changes with a restart or when the node is registered anew.
func (t Tool) self() (string, error) {
	if t.Host != "" {
		return t.Host, nil
	}
	name, err := os.Hostname()
	if err != nil {
		return "", err
	}
	id, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		return "", fmt.Errorf("tell this host from others: %w", err)
	}
	return name + " " + strings.TrimSpace(string(id)), nil
}
