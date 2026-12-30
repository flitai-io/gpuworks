package distribution

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

func TestSealAndOpenReleaseSignature(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("gpuworks-binary"))
	want := ReleaseSignature{
		Schema:    ReleaseSignatureSchema,
		ReleaseID: "v26.13.0",
		OS:        "linux",
		Arch:      "amd64",
		Files:     map[string]string{"gpuworks": hex.EncodeToString(sum[:])},
	}
	raw, err := SealReleaseSignature(want, "k1", priv)
	if err != nil {
		t.Fatalf("SealReleaseSignature: %v", err)
	}
	got, keyID, err := OpenReleaseSignature(raw, Keys{"k1": pub})
	if err != nil {
		t.Fatalf("OpenReleaseSignature: %v", err)
	}
	if keyID != "k1" || got.ReleaseID != want.ReleaseID || got.Files["gpuworks"] != want.Files["gpuworks"] {
		t.Fatalf("got (%+v, %q), want (%+v, k1)", got, keyID, want)
	}

	otherPub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, _, err := OpenReleaseSignature(raw, Keys{"k1": otherPub}); err == nil {
		t.Fatal("expected verification failure with wrong key")
	}
}
