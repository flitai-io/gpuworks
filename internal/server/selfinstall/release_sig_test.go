package selfinstall

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"runtime"
	"testing"

	"gpuworks.ai/gpuworks/internal/server/distribution"
)

func buildSignedTestArchive(t *testing.T, binBytes []byte, releaseID, keyID string, priv ed25519.PrivateKey, includeSig, tamperSig bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	writeEntry := func(name string, body []byte, mode int64) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	writeEntry("gpuworks-"+releaseID+"/gpuworks", binBytes, 0o755)
	if includeSig {
		sum := sha256.Sum256(binBytes)
		digest := hex.EncodeToString(sum[:])
		if tamperSig {
			digest = "0000000000000000000000000000000000000000000000000000000000000000"
		}
		sig, err := distribution.SealReleaseSignature(distribution.ReleaseSignature{
			Schema:    distribution.ReleaseSignatureSchema,
			ReleaseID: releaseID,
			OS:        runtime.GOOS,
			Arch:      runtime.GOARCH,
			Files:     map[string]string{"gpuworks": digest},
		}, keyID, priv)
		if err != nil {
			t.Fatal(err)
		}
		writeEntry("gpuworks-"+releaseID+"/"+distribution.ReleaseSignatureFile, sig, 0o644)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestInServiceUpgradeRequiresValidSignatureBeforeExecutingBinary(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, t.TempDir())
	h.writeExistingInstall("v1.0.0")
	h.prepareInServiceDatabase()
	// Register v2.0.0 responses in the fake runner via writeArchive, then build
	// our own controlled archives with the exact same binary bytes.
	_ = h.writeArchive("v2.0.0", []byte("new binary"))
	stagedPath := h.installer.stagedBinary()
	ranStaged := func() bool {
		for _, c := range h.run.calls {
			if c.Path == stagedPath {
				return true
			}
		}
		return false
	}
	snapshot := func(dest string) error { return os.WriteFile(dest, []byte("db"), 0o600) }
	binBytes := []byte("new binary")

	// 1. Unsigned archive is refused BEFORE executing the binary.
	unsigned := buildSignedTestArchive(t, binBytes, "v2.0.0", "k1", priv, false, false)
	_, err = h.installer.StageSelectedInService(context.Background(), "v1.0.0", bytes.NewReader(unsigned), InServiceDatabase{
		Snapshot:         snapshot,
		RequireSignature: true,
		SignatureKeys:    distribution.Keys{"k1": pub},
	}, "admin", "", "")
	var sigReq *SignatureRequiredError
	if !errors.As(err, &sigReq) {
		t.Fatalf("unsigned archive error = %v, want SignatureRequiredError", err)
	}
	if ranStaged() {
		t.Fatal("unsigned binary must never be executed before signature check")
	}

	// 2. Tampered digest is refused BEFORE executing the binary.
	tampered := buildSignedTestArchive(t, binBytes, "v2.0.0", "k1", priv, true, true)
	_, err = h.installer.StageSelectedInService(context.Background(), "v1.0.0", bytes.NewReader(tampered), InServiceDatabase{
		Snapshot:         snapshot,
		RequireSignature: true,
		SignatureKeys:    distribution.Keys{"k1": pub},
	}, "admin", "", "")
	var sigInv *SignatureInvalidError
	if !errors.As(err, &sigInv) {
		t.Fatalf("tampered archive error = %v, want SignatureInvalidError", err)
	}
	if ranStaged() {
		t.Fatal("tampered binary must never be executed before signature check")
	}

	// 3. Wrong signing key is refused BEFORE executing the binary.
	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	valid := buildSignedTestArchive(t, binBytes, "v2.0.0", "k1", priv, true, false)
	_, err = h.installer.StageSelectedInService(context.Background(), "v1.0.0", bytes.NewReader(valid), InServiceDatabase{
		Snapshot:         snapshot,
		RequireSignature: true,
		SignatureKeys:    distribution.Keys{"k1": otherPub},
	}, "admin", "", "")
	if !errors.As(err, &sigInv) {
		t.Fatalf("wrong-key archive error = %v, want SignatureInvalidError", err)
	}
	if ranStaged() {
		t.Fatal("untrusted-key binary must never be executed")
	}

	// 4. Valid signed archive passes signature verification and succeeds.
	up, err := h.installer.StageSelectedInService(context.Background(), "v1.0.0", bytes.NewReader(valid), InServiceDatabase{
		Snapshot:         snapshot,
		RequireSignature: true,
		SignatureKeys:    distribution.Keys{"k1": pub},
	}, "admin", "", "")
	if err != nil {
		t.Fatalf("valid signed archive failed: %v", err)
	}
	if up.To != "v2.0.0" {
		t.Fatalf("upgraded to %q, want v2.0.0", up.To)
	}
}
