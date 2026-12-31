package selfinstall

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/securefile"
)

// stagedMember is one archive member written out beside its target, not yet
// renamed into place.
type stagedMember struct {
	name, tmp, target string
}

// restoreFiles puts back every member but the replica (step 7) and then the
// binary (step 8). Every member is written out in full beside its target
// before anything is replaced, so an archive that turns out damaged, or a disk
// that fills up, leaves the files in place as they were.
//
// The SQLite database's write-ahead log is removed just before the database
// comes back: a stale -wal from the newer version would replay changes that
// belong to a schema the restored one no longer has. Beside a restored
// replica, SQLite files the archive does not hold can only be the failed
// version's, and they go.
func (i *Installer) restoreFiles(path string, policy securefile.Policy, inv backupInventory, preserveUntrustedBinaries bool) error {
	staged, err := i.stageMembers(path, policy, preserveUntrustedBinaries)
	defer func() {
		for _, member := range staged {
			// Gone already when the member was renamed into place.
			_ = os.Remove(member.tmp)
		}
	}()
	if err != nil {
		return err
	}
	switch {
	case inv.sqlite:
		if err := i.discardDatabaseLog(); err != nil {
			return err
		}
	case inv.replica:
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			if err := os.Remove(filepath.Join(i.layout.DataDir, "gpuworks.db"+suffix)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	// The binaries go back last, whatever the archive's order: the helper,
	// then the server.
	for _, member := range staged {
		if member.name == helperArchivePath() || member.name == binaryPath() {
			continue
		}
		if err := os.Rename(member.tmp, member.target); err != nil {
			return err
		}
	}
	if err := crashPoint(stepData); err != nil {
		return err
	}
	for _, last := range []struct{ name, step string }{
		{helperArchivePath(), stepHelper},
		{binaryPath(), stepBinary},
	} {
		at := slices.IndexFunc(staged, func(m stagedMember) bool { return m.name == last.name })
		if at >= 0 {
			if err := os.Rename(staged[at].tmp, staged[at].target); err != nil {
				return err
			}
		} else if last.step == stepHelper {
			continue
		}
		if err := crashPoint(last.step); err != nil {
			return err
		}
	}
	return nil
}

// stageMembers writes every regular member outside the replica to a temporary
// file beside its target, in the archive's order. A member that appears twice
// counts once, as its last copy. What it staged before an error is returned
// with the error, for the caller to remove.
func (i *Installer) stageMembers(path string, policy securefile.Policy, preserveUntrustedBinaries bool) ([]stagedMember, error) {
	reader, closeArchive, err := openBackup(path, policy)
	if err != nil {
		return nil, err
	}
	defer closeArchive()
	var staged []stagedMember
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return staged, nil
		}
		if err != nil {
			return staged, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if header.Typeflag != tar.TypeReg || strings.HasPrefix(header.Name, backupReplicaPrefix) {
			continue
		}
		target, err := restoreTarget(i.layout, header.Name)
		if err != nil {
			return staged, err
		}
		name := filepath.Clean(header.Name)
		preserve := preserveUntrustedBinaries && isBinaryMember(name)
		tmp, err := writeRestoredTemp(reader, header, target, restoredMode(header, target, policy, preserveUntrustedBinaries), policy, preserve)
		if err != nil {
			return staged, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		member := stagedMember{name: name, tmp: tmp, target: target}
		if at := slices.IndexFunc(staged, func(m stagedMember) bool { return m.name == name }); at >= 0 {
			_ = os.Remove(staged[at].tmp)
			staged[at] = member
			continue
		}
		staged = append(staged, member)
	}
}

// isBinaryMember reports whether an archive member is one of the executables.
func isBinaryMember(name string) bool {
	name = filepath.Clean(name)
	return name == binaryPath() || name == helperArchivePath()
}

// copyArchiveMember writes one member of a snapshot to dst, whole or not at
// all as far as the caller is concerned: a short copy is an error. Only the
// executables have a size limit. The database grows with the installation, and
// cutting it off at a limit would put back a corrupt one.
func copyArchiveMember(dst io.Writer, reader io.Reader, header *tar.Header) error {
	if isBinaryMember(header.Name) && header.Size > maxExtractedBinaryBytes {
		return fmt.Errorf("backup member %q is %d bytes, beyond the %d byte limit", header.Name, header.Size, int64(maxExtractedBinaryBytes))
	}
	written, err := io.Copy(dst, reader)
	if err != nil {
		return fmt.Errorf("backup member %q: %w", header.Name, err)
	}
	if written != header.Size {
		return fmt.Errorf("backup member %q is truncated: %d of %d bytes", header.Name, written, header.Size)
	}
	return nil
}

// writeRestoredTemp writes one archive member to a temporary file beside
// target and returns its name; the caller renames it into place.
func writeRestoredTemp(reader io.Reader, header *tar.Header, target string, mode os.FileMode, policy securefile.Policy, preserveUntrustedBinaries bool) (string, error) {
	if err := mkdirAll(filepath.Dir(target), dirMode); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), filepath.Base(target)+".restore*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	fail := func(err error) (string, error) {
		tmp.Close()
		_ = os.Remove(tmpName)
		return "", err
	}
	if err := copyArchiveMember(tmp, reader, header); err != nil {
		return fail(err)
	}
	base := filepath.Base(target)
	if base == binaryName || base == helperName {
		// Keep trusted restored binaries owned by root:root; when restoring an
		// untrusted legacy binary on rollback, do not bless it as root:root.
		if err := ownLikeParent(tmp, !preserveUntrustedBinaries); err != nil {
			return fail(err)
		}
		if err := tmp.Chmod(mode); err != nil {
			return fail(err)
		}
	} else {
		if err := ownLikeParent(tmp, false); err != nil {
			return fail(err)
		}
		if err := policy.Apply(tmp); err != nil {
			return fail(err)
		}
		if mode != policy.Mode() {
			if err := tmp.Chmod(mode); err != nil {
				return fail(err)
			}
		}
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	return tmpName, nil
}

// discardDatabaseLog removes the write-ahead log of the database that is about
// to be replaced.
func (i *Installer) discardDatabaseLog() error {
	for _, suffix := range []string{"-wal", "-shm"} {
		path := filepath.Join(i.layout.DataDir, "gpuworks.db"+suffix)
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}
