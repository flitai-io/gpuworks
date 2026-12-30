package distribution

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ReleaseSignatureFile is the member name embedded inside an official release
// archive so offline console uploads can verify the archive's executables
// before running them.
const ReleaseSignatureFile = "RELEASE.sig"

// ReleaseSignatureSchema is the payload schema version of ReleaseSignature.
const ReleaseSignatureSchema = 1

// ReleaseSignature is the signed payload stored inside RELEASE.sig.
type ReleaseSignature struct {
	Schema    int               `json:"schema"`
	ReleaseID string            `json:"release_id"`
	Edition   string            `json:"edition,omitempty"`
	OS        string            `json:"os"`
	Arch      string            `json:"arch"`
	Files     map[string]string `json:"files"`
}

// Validate checks that sig carries all required fields and well-formed hex
// SHA-256 digests.
func (s ReleaseSignature) Validate() error {
	if s.Schema != ReleaseSignatureSchema {
		return fmt.Errorf("unsupported release signature schema %d", s.Schema)
	}
	if strings.TrimSpace(s.ReleaseID) == "" {
		return errors.New("release signature has no release_id")
	}
	if strings.TrimSpace(s.OS) == "" || strings.TrimSpace(s.Arch) == "" {
		return errors.New("release signature has no os/arch")
	}
	if len(s.Files) == 0 || strings.TrimSpace(s.Files["gpuworks"]) == "" {
		return errors.New("release signature has no gpuworks digest")
	}
	for name, digest := range s.Files {
		if strings.TrimSpace(name) == "" {
			return errors.New("release signature has an empty file name")
		}
		if !isHexSHA256(digest) {
			return fmt.Errorf("release signature digest for %s is not a sha256 hex string", name)
		}
	}
	return nil
}

// SealReleaseSignature marshals and signs sig as a distribution Envelope.
func SealReleaseSignature(sig ReleaseSignature, keyID string, key ed25519.PrivateKey) ([]byte, error) {
	if sig.Schema == 0 {
		sig.Schema = ReleaseSignatureSchema
	}
	if err := sig.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(sig)
	if err != nil {
		return nil, err
	}
	return Seal(payload, keyID, key)
}

// OpenReleaseSignature verifies raw against trusted keys and decodes the
// ReleaseSignature payload.
func OpenReleaseSignature(raw []byte, trusted Keys) (ReleaseSignature, string, error) {
	payload, keyID, err := Open(raw, trusted)
	if err != nil {
		return ReleaseSignature{}, "", err
	}
	var sig ReleaseSignature
	if err := json.Unmarshal(payload, &sig); err != nil {
		return ReleaseSignature{}, "", fmt.Errorf("decode release signature: %w", err)
	}
	if err := sig.Validate(); err != nil {
		return ReleaseSignature{}, "", err
	}
	return sig, keyID, nil
}

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}
