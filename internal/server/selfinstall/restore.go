package selfinstall

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gpuworks.ai/gpuworks/internal/securefile"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// restoreCrash is a test seam: it is called after each step of a restore and
// an error it returns stops the restore there, as a killed process would.
var restoreCrash func(step string) error

func crashPoint(step string) error {
	if restoreCrash == nil {
		return nil
	}
	return restoreCrash(step)
}

// Restore steps a crash can follow (docs/adr/0108 decision 6).
const (
	// stepJournalWritten: the journal is written under its temporary name
	// and not yet linked to its own.
	stepJournalWritten = "journal-written"
	stepJournal        = "journal"
	stepExtracted      = "extracted"
	stepAside          = "aside"
	stepSwapped        = "swapped"
	stepData           = "data"
	stepHelper         = "helper"
	stepBinary         = "binary"
	stepCleaned        = "cleaned"
)

// backupInventory is what one read of an archive found in it.
type backupInventory struct {
	replica, sqlite, binary bool
	replicaBytes            int64
}

// restoreBackup puts a snapshot back (docs/adr/0108 decision 6). The data
// goes back before the binary, so whichever binary is on disk after an
// interruption belongs with the data beside it or finds the restore journal.
//
// A snapshot that holds the replicated database is journaled: the journal is
// written before anything is changed and removed last, the replica is staged
// and swapped in whole, and every step repeats safely, so the next start of a
// server from this release finishes an interrupted restore. A snapshot without
// one is restored as before, without a journal: the binary it puts back may
// be a release that does not know journals, and each of its members is
// already put back by rename, with the binary last.
//
// It restores exactly what the archive holds and verifies no required member.
// A snapshot that lacks data/master.key therefore unpacks without complaint:
// it leaves whatever key is on disk in place (so the restored database's
// encrypted credentials stay undecryptable, because the key that sealed them
// is gone) or, when there is no key at all, leaves none for the next start to
// replace with a fresh one — the same loss. That is deliberate: a rollback has
// to put the database back even from an incomplete snapshot, or the operator is
// left with neither the old version nor its data. The guard belongs on the way
// in, which is what requiredBackupMember and checkSnapshotMembers enforce, so
// every snapshot this build writes is restorable.
func (i *Installer) restoreBackup(path string) error {
	return i.restoreBackupWithOptions(path, false)
}

func (i *Installer) restoreBackupWithOptions(path string, preserveUntrustedBinaries bool) error {
	policy, err := i.sensitiveFilePolicy()
	if err != nil {
		return err
	}
	// Step 1: a marker that is not this restore's journal is never touched.
	journal, err := readRestoreJournal(i.layout.DataDir)
	if err != nil {
		return err
	}
	if journal != nil && filepath.Clean(journal.Archive) != filepath.Clean(path) {
		return &ForeignRestoreError{Path: restoreJournalPath(i.layout.DataDir)}
	}
	// Step 2: every member has a place before anything is written.
	inv, err := i.inventoryBackup(path, policy)
	if err != nil {
		return err
	}
	if journal != nil && !inv.replica {
		return &ForeignRestoreError{Path: restoreJournalPath(i.layout.DataDir)}
	}
	if inv.sqlite || inv.replica {
		// Write and fsync the audit restore marker BEFORE touching any
		// database file so an interrupted or completed restore always leaves
		// a marker for the next audited write open (ADR 0104 decision 9).
		if err := i.writeAuditRestoreMarker(policy); err != nil {
			return err
		}
	}
	if inv.replica {
		release, err := i.holdReplica()
		if err != nil {
			return err
		}
		defer release()
		if journal == nil {
			if err := createRestoreJournal(i.layout.DataDir, path); err != nil {
				return err
			}
		}
		if err := crashPoint(stepJournal); err != nil {
			return err
		}
		if err := i.swapInReplica(path, policy, inv); err != nil {
			return err
		}
	}
	if err := i.restoreFiles(path, policy, inv, preserveUntrustedBinaries); err != nil {
		return err
	}
	if !inv.replica {
		return nil
	}
	if err := os.RemoveAll(filepath.Join(i.layout.DataDir, replicaReplacedName)); err != nil {
		return err
	}
	if err := syncDir(i.layout.DataDir); err != nil {
		return err
	}
	if err := crashPoint(stepCleaned); err != nil {
		return err
	}
	if err := os.Remove(restoreJournalPath(i.layout.DataDir)); err != nil {
		return err
	}
	return syncDir(i.layout.DataDir)
}

func openBackup(path string, policy securefile.Policy) (*tar.Reader, func(), error) {
	f, err := securefile.Open(path, policy)
	if err != nil {
		return nil, nil, err
	}
	gz, err := gzip.NewReader(f)
	if err != nil {
		f.Close()
		return nil, nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return tar.NewReader(gz), func() { gz.Close(); f.Close() }, nil
}

// inventoryBackup reads the archive once without writing anything: every
// member must belong somewhere.
func (i *Installer) inventoryBackup(path string, policy securefile.Policy) (backupInventory, error) {
	reader, closeArchive, err := openBackup(path, policy)
	if err != nil {
		return backupInventory{}, err
	}
	defer closeArchive()
	var inv backupInventory
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return inv, nil
		}
		if err != nil {
			return backupInventory{}, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if strings.HasPrefix(header.Name, backupReplicaPrefix) {
			if _, _, err := replicaArchiveTarget(header.Name); err != nil {
				return backupInventory{}, err
			}
			switch header.Typeflag {
			case tar.TypeDir:
			case tar.TypeReg:
				inv.replicaBytes += header.Size
			default:
				return backupInventory{}, fmt.Errorf("backup member %q is neither a file nor a directory", header.Name)
			}
			inv.replica = true
			continue
		}
		if header.Typeflag != tar.TypeReg {
			continue
		}
		if _, err := restoreTarget(i.layout, header.Name); err != nil {
			return backupInventory{}, err
		}
		switch filepath.Clean(header.Name) {
		case backupDataPrefix + "gpuworks.db":
			inv.sqlite = true
		case binaryPath():
			inv.binary = true
		}
	}
}

// swapInReplica stages the snapshot's replica and swaps it for the current
// one (steps 4 to 6). Each step repeats safely: the staging directory is
// rebuilt from the archive every time, and a parked replica means the one in
// place can only be a copy an earlier run swapped in.
func (i *Installer) swapInReplica(path string, policy securefile.Policy, inv backupInventory) error {
	live := i.layout.replicaDir()
	staged := filepath.Join(i.layout.DataDir, replicaRestoreName)
	replaced := filepath.Join(i.layout.DataDir, replicaReplacedName)
	moveAside := func() error {
		if _, err := os.Lstat(replaced); err == nil {
			return os.RemoveAll(live)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(live, replaced); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.RemoveAll(staged); err != nil {
		return err
	}
	// The replaced replica is deleted at the end anyway; when there is no room
	// for both, it goes first. The journal keeps every server off the data
	// directory meanwhile.
	free := i.deps.FreeBytes
	if free == nil {
		free = freeBytes
	}
	if have, err := free(i.layout.DataDir); err == nil && have < uint64(inv.replicaBytes) {
		if err := moveAside(); err != nil {
			return err
		}
		if err := os.RemoveAll(replaced); err != nil {
			return err
		}
	}
	if err := i.extractReplica(path, policy, staged); err != nil {
		return err
	}
	if err := crashPoint(stepExtracted); err != nil {
		return err
	}
	if err := moveAside(); err != nil {
		return err
	}
	if err := crashPoint(stepAside); err != nil {
		return err
	}
	if err := os.Rename(staged, live); err != nil {
		return err
	}
	if err := syncDir(i.layout.DataDir); err != nil {
		return err
	}
	return crashPoint(stepSwapped)
}

// extractReplica writes the archive's replica into staged: directories 0700,
// files 0600, each synced, owned like the data directory when root runs it.
func (i *Installer) extractReplica(path string, policy securefile.Policy, staged string) error {
	reader, closeArchive, err := openBackup(path, policy)
	if err != nil {
		return err
	}
	defer closeArchive()
	var dirs []string
	mkdir := func(dir string) error {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		dirs = append(dirs, dir)
		return ownPathLikeParent(dir)
	}
	if err := mkdir(staged); err != nil {
		return err
	}
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		if !strings.HasPrefix(header.Name, backupReplicaPrefix) {
			continue
		}
		rel, _, err := replicaArchiveTarget(header.Name)
		if err != nil {
			return err
		}
		target := filepath.Join(staged, rel)
		if header.Typeflag == tar.TypeDir {
			if rel != "." {
				if err := mkdir(target); err != nil {
					return err
				}
			}
			continue
		}
		f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		if err := ownLikeParent(f, true); err != nil {
			f.Close()
			return err
		}
		if _, err := io.Copy(f, reader); err != nil {
			f.Close()
			return err
		}
		if err := f.Sync(); err != nil {
			f.Close()
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	for k := len(dirs) - 1; k >= 0; k-- {
		if err := syncDir(dirs[k]); err != nil {
			return err
		}
	}
	return nil
}

// restoredMode is the mode a restored member gets: the data directory's
// policy for data, the archived mode without write access for others (nor
// group access unless the policy shares it) for the rest.
func restoredMode(header *tar.Header, target string, policy securefile.Policy, preserveUntrustedBinaries bool) os.FileMode {
	mode := header.FileInfo().Mode().Perm()
	base := filepath.Base(target)
	isBin := base == binaryName || base == helperName
	if mode == 0 {
		// The snapshot's own files always carry a mode; a missing one is a
		// hand-built archive, which gets the conservative defaults.
		mode = 0o600
		if isBin {
			mode = binaryMode
		}
	}
	if strings.HasPrefix(header.Name, backupDataPrefix) {
		return policy.Mode()
	}
	mode &^= 0002
	if isBin {
		if preserveUntrustedBinaries {
			// Preserve an untrusted marker on binaries restored from an
			// untrusted legacy snapshot so future root-run commands do not
			// mistake them for a verified root-owned 0755 binary.
			mode |= 0020
		} else {
			// Restored trusted binaries must never be group-writable, even
			// when the installation shares sensitive data files through the
			// service group.
			mode &^= 0020
		}
	} else if _, group := policy.GroupID(); !group {
		mode &^= 0020
	}
	return mode
}

// restoreTarget maps an archive member to where it belongs. A member that
// belongs nowhere is an error: silently ignoring it would restore a snapshot
// that is not the one that was taken. Members of the replicated database are
// placed by replicaArchiveTarget.
func restoreTarget(layout Layout, name string) (string, error) {
	name = filepath.Clean(name)
	switch {
	case name == serverconfig.FileName:
		if migrated, err := layout.inspectSharedConfig(true); err != nil {
			return "", err
		} else if migrated {
			return layout.sharedConfigFile(), nil
		}
		return layout.ConfigPath(), nil
	case name == backupBinPrefix+binaryName:
		return layout.Binary(), nil
	case name == helperArchivePath():
		return layout.helperPath(), nil
	case strings.HasPrefix(name, backupDataPrefix):
		base := filepath.Base(name)
		if base != name[len(backupDataPrefix):] {
			return "", fmt.Errorf("backup member %q escapes the data directory", name)
		}
		return filepath.Join(layout.DataDir, base), nil
	default:
		return "", fmt.Errorf("backup member %q does not belong to an installation", name)
	}
}

const auditRestoreMarkerName = ".audit-restore-pending"

// writeAuditRestoreMarker writes and fsyncs .audit-restore-pending in DataDir
// (replacing any prior marker) so an audit-enabled build appends audit.restore
// when it next opens the restored database for writing (ADR 0104 decision 9).
func (i *Installer) writeAuditRestoreMarker(policy securefile.Policy) error {
	if err := mkdirAll(i.layout.DataDir, dirMode); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(i.layout.DataDir, auditRestoreMarkerName+".part*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	fail := func(err error) error {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write([]byte("{\"version\":1}\n")); err != nil {
		return fail(err)
	}
	if err := ownLikeParent(tmp, false); err != nil {
		return fail(err)
	}
	if err := policy.Apply(tmp); err != nil {
		return fail(err)
	}
	if err := tmp.Sync(); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, filepath.Join(i.layout.DataDir, auditRestoreMarkerName)); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return syncDir(i.layout.DataDir)
}
