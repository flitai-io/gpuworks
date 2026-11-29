// cloud-agent-package assembles a signed gwx/1 server package.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"time"

	"gpuworks.ai/cloud-agent/internal/adminroutes"
	"gpuworks.ai/gpuworks/pkg/extapi"
)

func main() {
	id := flag.String("id", "", "package id granted by the publisher certificate")
	version := flag.String("version", "", "package version")
	publisher := flag.String("publisher", "", "publisher certificate subject")
	arch := flag.String("arch", "amd64", "Linux binary architecture")
	binary := flag.String("binary", "", "path to the compiled cloud-agent binary")
	certificate := flag.String("cert", "", "publisher.crt envelope array")
	privateKey := flag.String("key", "", "publisher's PEM PKCS#8 private key")
	keyID := flag.String("key-id", "", "publisher signing key id")
	output := flag.String("out", "", "new .gwpkg path")
	flag.Parse()
	if err := build(*id, *version, *publisher, *arch, *binary, *certificate, *privateKey, *keyID, *output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func build(id, version, publisher, arch, binary, certificate, privateKey, keyID, output string) error {
	if arch != "amd64" && arch != "arm64" {
		return fmt.Errorf("unsupported Linux architecture %q", arch)
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		return err
	}
	certs, err := os.ReadFile(certificate)
	if err != nil {
		return err
	}
	if _, err := extapi.DecodeCertBundle(certs); err != nil {
		return err
	}
	raw, err := os.ReadFile(privateKey)
	if err != nil {
		return err
	}
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "PRIVATE KEY" {
		return errors.New("publisher key must be PKCS#8 PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return err
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return errors.New("publisher key cannot sign")
	}

	executable := path.Join("bin", "linux_"+arch, "cloud-agent")
	manifest := extapi.Manifest{
		Schema: extapi.ManifestSchema, ID: id, Version: version, Publisher: publisher,
		Created: extapi.NewTime(time.Now()), Protocol: extapi.Range{Min: 1, Max: 1},
		Runtime: &extapi.RuntimeDecl{Lifecycle: extapi.LifecycleResident},
		Storage: &extapi.StorageDecl{Kind: extapi.StorageSQLite, HA: extapi.StorageHAShipped, StateVersion: 8, ColdCopySafe: true},
		Requires: map[string]int{
			extapi.CapRoutes: 1, extapi.CapHostModelCatalog: 1, extapi.CapHostChat: 1, extapi.CapMaintenance: 1,
		},
		Uses:        map[string]int{extapi.CapAdminIframe: 1},
		Permissions: []string{"http:routes", "read:model_catalog", "svc:chat"},
		Routes:      adminroutes.For(id),
		Files: []extapi.FileEntry{{
			Path: executable, Size: int64(len(data)), SHA256: string(extapi.DigestOf(data))[7:], Exec: true,
		}},
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	payload, err := extapi.Marshal(manifest)
	if err != nil {
		return err
	}
	envelope, err := extapi.Seal(payload, extapi.KeySigner{KeyID: keyID, Signer: signer})
	if err != nil {
		return err
	}
	signature, err := extapi.Marshal(envelope)
	if err != nil {
		return err
	}
	return writePackage(output, []member{
		{"manifest.json", payload, 0444}, {"manifest.sig", signature, 0444},
		{"publisher.crt", certs, 0444}, {executable, data, 0555},
	})
}

type member struct {
	name string
	data []byte
	mode int64
}

func writePackage(output string, members []member) (err error) {
	out, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, out.Close())
		if err != nil {
			_ = os.Remove(output)
		}
	}()
	compressed := gzip.NewWriter(out)
	defer func() { err = errors.Join(err, compressed.Close()) }()
	archive := tar.NewWriter(compressed)
	defer func() { err = errors.Join(err, archive.Close()) }()
	for _, file := range members {
		if err := archive.WriteHeader(&tar.Header{Name: file.name, Size: int64(len(file.data)), Mode: file.mode}); err != nil {
			return err
		}
		if _, err := bytes.NewReader(file.data).WriteTo(archive); err != nil {
			return err
		}
	}
	return nil
}
