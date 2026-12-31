package computecontainer

import (
	"errors"
	"slices"
	"strings"

	"gpuworks.ai/gpuworks/internal/server/api/dto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// The SSH keys a caller logs in to compute containers with. They are the account's:
// nobody changes another's, whatever they administer. A key opens the compute
// containers it was given to and no other; an administrator gives a container
// one of its own like the owner does.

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

// AddKey registers a key. It opens nothing until a compute container is given it.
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
	key.UserID = c.UserID
	key, err = c.Writes(c.TenantID).AddSSHKey(key)
	if errors.Is(err, sshkeys.ErrTooMany) {
		return dto.SSHKey{}, invalid("public_key", ReasonTooMany)
	}
	if errors.Is(err, sshkeys.ErrTaken) {
		return dto.SSHKey{}, messages.WrapProductError(messages.ErrorSSHKeyTaken, "you registered this key already", nil, err)
	}
	return showKey(key), err
}

// RemoveKey takes a key back, from every compute container too. The gateway
// refuses it from now on, and Run tells the nodes.
func (s *Service) RemoveKey(c Caller, id uint) error {
	err := c.Writes(c.TenantID).RemoveSSHKey(c.UserID, id)
	if errors.Is(err, sshkeys.ErrMissing) {
		return notFound("key")
	}
	return err
}

// SetKeys makes ids those of the caller's keys that open compute container id.
// It works on a running one; the keys others gave it stay.
func (s *Service) SetKeys(c Caller, id string, ids []uint) (ccrow.ComputeContainer, error) {
	return s.change(c, id, ActionKeys, func(t TenantWrites, _ ccrow.ComputeContainer) (ccrow.ComputeContainer, error) {
		return t.SetComputeContainerSSHKeys(id, c.UserID, ids)
	})
}

// requestedKeys are the caller's keys a create request names; the store refuses
// one the caller has not.
func requestedKeys(ids []uint) []sshkeys.Key {
	out := make([]sshkeys.Key, len(ids))
	for i, id := range ids {
		out[i].ID = id
	}
	return out
}

// Opens reports whether account userID logs in to cc with the key of
// fingerprint.
func Opens(cc ccrow.ComputeContainer, userID uint, fingerprint string) bool {
	return slices.ContainsFunc(cc.Keys, func(k sshkeys.Key) bool { return k.UserID == userID && k.Fingerprint == fingerprint })
}
