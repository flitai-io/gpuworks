package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/pkg/extapi"
)

func TestPackageIncludesVerifiableManifest(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.WriteFile(file, data, 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := extapi.PublisherCert{
		Format: 1, Serial: 1, Publisher: "acme", KeyID: "acme-test", Alg: "ed25519", PublicKey: public,
		NotBefore: extapi.NewTime(time.Now().Add(-time.Hour)), NotAfter: extapi.NewTime(time.Now().Add(time.Hour)),
		Grants: extapi.CertGrants{IDPrefixes: []string{"acme_hosted_agent"}, MinIsolation: extapi.IsolationLandlock},
	}
	payload, err := extapi.Marshal(cert)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := extapi.Seal(payload, extapi.KeySigner{KeyID: "site-test", Signer: private})
	if err != nil {
		t.Fatal(err)
	}
	certs, err := extapi.Marshal([]*extapi.Envelope{signed})
	if err != nil {
		t.Fatal(err)
	}
	key, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "cloud-agent.gwpkg")
	if err := build("acme_hosted_agent", "0.4.0", "acme", "amd64",
		write("binary", []byte("executable")), write("cert", certs),
		write("key", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})), cert.KeyID, out); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	members := make(map[string][]byte)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		members[h.Name], err = io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
	}
	manifest, err := extapi.DecodeManifest(members["manifest.json"])
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.Files) != 1 || !manifest.Files[0].Exec || len(members) != 4 {
		t.Fatalf("unexpected package contents: %+v", manifest.Files)
	}
	envelope, err := extapi.DecodeEnvelope(members["manifest.sig"])
	if err != nil {
		t.Fatal(err)
	}
	keys, err := extapi.NewKeySet(cert.Key())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := envelope.Verify("manifest", keys); err != nil {
		t.Fatal(err)
	}
	if string(envelope.Payload) != string(members["manifest.json"]) ||
		"sha256:"+manifest.Files[0].SHA256 != string(extapi.DigestOf(members[manifest.Files[0].Path])) {
		t.Fatal("signature payload or executable digest differs from package members")
	}
}
