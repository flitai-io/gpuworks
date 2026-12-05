package attachments

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"
	"gpuworks.ai/cloud-agent/internal/store"
)

func openDirectory(parent int, name string, create bool) (int, error) {
	if create {
		if err := unix.Mkdirat(parent, name, 0700); err != nil && !errors.Is(err, unix.EEXIST) {
			return -1, err
		}
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || int(st.Uid) != os.Geteuid() || st.Mode&0077 != 0 {
		unix.Close(fd)
		return -1, errors.New("attachment directory must be private and owned by service user")
	}
	return fd, nil
}
func ownerDirectory(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return hex.EncodeToString(sum[:])
}
func (m *Manager) directory(a store.Attachment, create bool) (int, int, error) {
	if !store.AttachmentIDPattern.MatchString(a.ID) || a.OwnerID == "" {
		return -1, -1, errors.New("invalid attachment storage identity")
	}
	owner, err := openDirectory(int(m.root.Fd()), ownerDirectory(a.OwnerID), create)
	if err != nil {
		return -1, -1, err
	}
	dir, err := openDirectory(owner, a.ID, create)
	if err != nil {
		unix.Close(owner)
		return -1, -1, err
	}
	return owner, dir, nil
}
func (m *Manager) cleanup(a store.Attachment) error {
	owner, dir, err := m.directory(a, false)
	if errors.Is(err, unix.ENOENT) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(owner)
	defer unix.Close(dir)
	for _, name := range []string{"payload.tmp", "blob"} {
		if err = unix.Unlinkat(dir, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	if err = unix.Fsync(dir); err != nil {
		return err
	}
	if err = unix.Unlinkat(owner, a.ID, unix.AT_REMOVEDIR); err != nil && !errors.Is(err, unix.ENOENT) {
		return err
	}
	return unix.Fsync(owner)
}
func (m *Manager) blob(a store.Attachment) (*os.File, error) {
	owner, dir, err := m.directory(a, false)
	if err != nil {
		return nil, err
	}
	defer unix.Close(owner)
	defer unix.Close(dir)
	fd, err := unix.Openat(dir, "blob", unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "attachment-blob")
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size != a.Size || a.Size > store.MaxAttachmentBytes {
		f.Close()
		return nil, errors.New("attachment blob identity or size mismatch")
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, io.LimitReader(f, a.Size+1)); err != nil {
		f.Close()
		return nil, err
	}
	if hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		f.Close()
		return nil, fmt.Errorf("attachment %s digest mismatch", a.ID)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
