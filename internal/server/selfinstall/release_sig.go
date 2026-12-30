package selfinstall

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"gpuworks.ai/gpuworks/internal/server/distribution"
)

const maxReleaseSignatureBytes = 64 << 10

// SignatureRequiredError reports an uploaded release archive carrying no
// RELEASE.sig while server.yaml sets console_upgrade to signed_only.
type SignatureRequiredError struct{}

func (e *SignatureRequiredError) Error() string {
	return "this release archive carries no RELEASE.sig signature; server.yaml sets console_upgrade to signed_only, so upload an official signed release archive, run `sudo gpuworks upgrade --archive <file>` on the server host, or set `console_upgrade: all` in server.yaml and restart the server"
}

// SignatureInvalidError reports an uploaded release archive whose RELEASE.sig
// failed Ed25519 verification or did not match the unpacked executable hashes,
// target platform, release id or edition.
type SignatureInvalidError struct {
	Reason string
}

func (e *SignatureInvalidError) Error() string {
	if e.Reason == "" {
		return "release archive signature verification failed; download an intact official release archive and retry"
	}
	return "release archive signature verification failed (" + e.Reason + "); download an intact official release archive and retry"
}

// readReleaseSignatureMember reads the single RELEASE.sig regular file from
// archive without executing anything inside the archive.
func readReleaseSignatureMember(archive string) ([]byte, bool, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", filepath.Base(archive), err)
	}
	defer gz.Close()

	var (
		found bool
		data  []byte
	)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", filepath.Base(archive), err)
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != distribution.ReleaseSignatureFile {
			continue
		}
		if found {
			return nil, false, &SignatureInvalidError{Reason: "archive contains multiple RELEASE.sig entries"}
		}
		if hdr.Size > maxReleaseSignatureBytes {
			return nil, false, &SignatureInvalidError{Reason: "RELEASE.sig exceeds size limit"}
		}
		limited := io.LimitReader(tr, maxReleaseSignatureBytes+1)
		raw, err := io.ReadAll(limited)
		if err != nil {
			return nil, false, err
		}
		if int64(len(raw)) > maxReleaseSignatureBytes {
			return nil, false, &SignatureInvalidError{Reason: "RELEASE.sig exceeds size limit"}
		}
		found = true
		data = raw
	}
	return data, found, nil
}

// archiveMemberSHA256 hashes a single regular file named name in archive
// without extracting or executing it.
func archiveMemberSHA256(archive, name string) (string, bool, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", false, fmt.Errorf("%s: %w", filepath.Base(archive), err)
	}
	defer gz.Close()

	var (
		found bool
		sum   string
	)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", false, fmt.Errorf("%s: %w", filepath.Base(archive), err)
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != name {
			continue
		}
		if found {
			return "", false, fmt.Errorf("%s contains more than one %s", filepath.Base(archive), name)
		}
		if hdr.Size > maxExtractedBinaryBytes {
			return "", false, fmt.Errorf("the %s binary in the archive exceeds the size limit", name)
		}
		hasher := sha256.New()
		if _, err := io.Copy(hasher, io.LimitReader(tr, maxExtractedBinaryBytes)); err != nil {
			return "", false, err
		}
		found = true
		sum = hex.EncodeToString(hasher.Sum(nil))
	}
	return sum, found, nil
}

// verifyArchiveSignature checks RELEASE.sig against keys and the hashes of
// extracted executables BEFORE any binary in the archive is executed.
func verifyArchiveSignature(archivePath, binarySum, goos, goarch string, keys distribution.Keys) (distribution.ReleaseSignature, error) {
	if len(keys) == 0 {
		keys = distribution.TrustedKeys()
	}
	raw, found, err := readReleaseSignatureMember(archivePath)
	if err != nil {
		return distribution.ReleaseSignature{}, err
	}
	if !found {
		return distribution.ReleaseSignature{}, &SignatureRequiredError{}
	}
	sig, _, err := distribution.OpenReleaseSignature(raw, keys)
	if err != nil {
		return distribution.ReleaseSignature{}, &SignatureInvalidError{Reason: err.Error()}
	}
	if sig.OS != goos || sig.Arch != goarch {
		return distribution.ReleaseSignature{}, &SignatureInvalidError{
			Reason: fmt.Sprintf("signature is for %s/%s, want %s/%s", sig.OS, sig.Arch, goos, goarch),
		}
	}
	if sig.Files[binaryName] != binarySum {
		return distribution.ReleaseSignature{}, &SignatureInvalidError{
			Reason: binaryName + " digest does not match RELEASE.sig",
		}
	}
	helperSum, hasHelper, err := archiveMemberSHA256(archivePath, helperName)
	if err != nil {
		return distribution.ReleaseSignature{}, &SignatureInvalidError{Reason: err.Error()}
	}
	if hasHelper {
		if sig.Files[helperName] != helperSum {
			return distribution.ReleaseSignature{}, &SignatureInvalidError{
				Reason: helperName + " digest does not match RELEASE.sig",
			}
		}
	} else if sig.Files[helperName] != "" {
		return distribution.ReleaseSignature{}, &SignatureInvalidError{
			Reason: "RELEASE.sig names " + helperName + " which is absent from the archive",
		}
	}
	return sig, nil
}
