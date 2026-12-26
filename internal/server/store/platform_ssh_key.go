package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// platformSSHKeyID is the only row: a server has exactly one platform key.
const platformSSHKeyID = 1

// PlatformSSHKey is the server's own SSH key pair, used to log in to nodes
// whose authorized_keys lists PublicKey. The private key is stored as a
// secretbox ciphertext, like node SSH credentials.
//
// Ownership: platform.
type PlatformSSHKey struct {
	ID               uint   `gorm:"primaryKey"`
	PrivateKeyCipher string `gorm:"size:8192"`
	PublicKey        string `gorm:"size:2048"` // one authorized_keys line
	Fingerprint      string `gorm:"size:128"`  // SHA256:...
	CreatedAt        time.Time
}

func (PlatformSSHKey) TableName() string { return "platform_ssh_keys" }

// PlatformSSHKey returns the platform key and its decrypted private key, or
// ErrNotFound before one has been generated or imported.
func (s *Store) PlatformSSHKey() (PlatformSSHKey, string, error) {
	if s.secretbox == nil {
		return PlatformSSHKey{}, "", errors.New("ssh credential encryption is not configured")
	}
	var row PlatformSSHKey
	if err := s.reader().Where("id = ?", platformSSHKeyID).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return PlatformSSHKey{}, "", ErrNotFound
		}
		return PlatformSSHKey{}, "", err
	}
	raw, err := s.secretbox.Decrypt(row.PrivateKeyCipher)
	if err != nil {
		return PlatformSSHKey{}, "", fmt.Errorf("decrypt platform ssh key: %w", err)
	}
	return row, string(raw), nil
}

// SetPlatformSSHKey replaces the platform key. The caller has validated the
// key and derived publicKey and fingerprint from it.
func (s *Store) SetPlatformSSHKey(privatePEM, publicKey, fingerprint string) (PlatformSSHKey, error) {
	return s.setPlatformSSHKey(context.Background(), nil, privatePEM, publicKey, fingerprint)
}

// SetPlatformSSHKeyAudited replaces the platform key in an audited transaction,
// recording only its public fingerprint (never the private key) and marking a
// unchanged when the same key is already stored.
func (s *Store) SetPlatformSSHKeyAudited(ctx context.Context, a Audit, privatePEM, publicKey, fingerprint string) (PlatformSSHKey, error) {
	return s.setPlatformSSHKey(ctx, &a, privatePEM, publicKey, fingerprint)
}

func (s *Store) setPlatformSSHKey(ctx context.Context, a *Audit, privatePEM, publicKey, fingerprint string) (PlatformSSHKey, error) {
	if s.secretbox == nil {
		return PlatformSSHKey{}, errors.New("ssh credential encryption is not configured")
	}
	pub, fp := strings.TrimSpace(publicKey), strings.TrimSpace(fingerprint)
	if strings.TrimSpace(privatePEM) == "" || pub == "" || fp == "" {
		return PlatformSSHKey{}, errors.New("platform ssh key, public key and fingerprint are required")
	}
	ciphertext, err := s.secretbox.Encrypt([]byte(privatePEM))
	if err != nil {
		return PlatformSSHKey{}, fmt.Errorf("encrypt platform ssh key: %w", err)
	}
	row := PlatformSSHKey{
		ID: platformSSHKeyID, PrivateKeyCipher: ciphertext,
		PublicKey: pub, Fingerprint: fp,
		CreatedAt: time.Now().UTC(),
	}
	if a == nil {
		if err := s.db.Save(&row).Error; err != nil {
			return PlatformSSHKey{}, err
		}
		return row, nil
	}
	var saved PlatformSSHKey
	err = s.auditedTx(ctx, *a, txOn(s.db), func(tx *gorm.DB, rec *auditTx) error {
		var existing PlatformSSHKey
		if err := tx.Where("id = ?", platformSSHKeyID).First(&existing).Error; err == nil {
			if existing.Fingerprint == fp && existing.PublicKey == pub {
				saved = existing
				rec.unchanged()
				return nil
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		saved = row
		return rec.ok(PlatformSSHKeyAuditObject(row))
	})
	if err != nil {
		return PlatformSSHKey{}, err
	}
	return saved, nil
}
