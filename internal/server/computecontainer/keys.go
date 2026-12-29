package computecontainer

import (
	"errors"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// The SSH keys a caller logs in to compute containers with. They are the account's:
// nobody changes another's, whatever they administer.

// MaxKeys is how many keys an account may have.
const MaxKeys = 50

const maxKeyNameBytes = 128

// Keys are the caller's keys.
func (s *Service) Keys(c Caller) ([]dto.SSHKey, error) {
	keys, err := s.InTenant(c.TenantID).SSHKeys(c.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]dto.SSHKey, 0, len(keys))
	for _, k := range keys {
		out = append(out, showKey(k))
	}
	return out, nil
}

func showKey(k sshkeys.Key) dto.SSHKey {
	return dto.SSHKey{ID: k.ID, Name: k.Name, PublicKey: k.PublicKey, Fingerprint: k.Fingerprint, CreatedAt: k.CreatedAt}
}

// AddKey registers a key. Run gives it to the running compute containers.
func (s *Service) AddKey(c Caller, req dto.SSHKeyRequest) (dto.SSHKey, error) {
	key, err := sshkeys.Parse(req.PublicKey)
	if err != nil {
		return dto.SSHKey{}, err
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		key.Name = name
	}
	if key.Name == "" {
		key.Name = key.Fingerprint
	}
	if len(key.Name) > maxKeyNameBytes {
		return dto.SSHKey{}, invalid("name", ReasonTooLong)
	}
	have, err := s.InTenant(c.TenantID).SSHKeys(c.UserID)
	if err != nil {
		return dto.SSHKey{}, err
	}
	if len(have) >= MaxKeys {
		return dto.SSHKey{}, invalid("public_key", ReasonTooMany)
	}
	key.UserID = c.UserID
	key, err = c.Writes(c.TenantID).AddSSHKey(key)
	if errors.Is(err, sshkeys.ErrTaken) {
		return dto.SSHKey{}, messages.WrapProductError(messages.ErrorSSHKeyTaken, "you registered this key already", nil, err)
	}
	return showKey(key), err
}

// RemoveKey takes a key back. The gateway refuses it from now on, and
// Run takes it out of the running compute containers.
func (s *Service) RemoveKey(c Caller, id uint) error {
	err := c.Writes(c.TenantID).RemoveSSHKey(c.UserID, id)
	if errors.Is(err, sshkeys.ErrMissing) {
		return notFound("key")
	}
	return err
}
