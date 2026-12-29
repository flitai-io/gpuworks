package computecontainers

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"gpuworks.ai/gpuworks/internal/proto"
)

// The access directory of a compute container is bound read-only at
// proto.ComputeContainerAccessDir. The directory is bound, not its files, and each
// file is replaced by rename, so a change shows in a running container. The
// files are readable by any user of the container; on the host the parent
// (compute containers/) is closed to everybody but the agent.
const (
	fileAuthorizedKeys = "authorized_keys"
	fileWebPassword    = "web_password_hash"
)

// ensureAccess brings the access directory of spec up to date and returns it.
// The caller holds m.access.
func (m *Manager) ensureAccess(spec proto.ComputeContainer) (string, error) {
	state, err := m.stateDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(state, "access", spec.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := os.Chmod(d, 0o755); err != nil {
			return "", err
		}
	}
	keys := strings.Join(spec.Access.AuthorizedKeys, "\n")
	if keys != "" {
		keys += "\n"
	}
	var errs []error
	for name, content := range map[string]string{fileAuthorizedKeys: keys, fileWebPassword: spec.Access.WebPasswordHash} {
		path := filepath.Join(dir, name)
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, []byte(content)) {
			continue
		}
		errs = append(errs, replaceFile(path, []byte(content), 0o644))
	}
	return dir, errors.Join(errs...)
}

// writeAccess writes the latest access of a compute container that is not deleted. It
// reads the body under m.access, so two writers cannot leave the older one.
func (m *Manager) writeAccess(id string) {
	m.access.Lock()
	defer m.access.Unlock()
	spec, ok := m.owned(id)
	if !ok || spec.Desired == proto.ComputeContainerDesiredDeleted {
		return
	}
	if _, err := m.ensureAccess(spec); err != nil {
		m.log.Warn("compute container access files not written", "compute_container", id, "err", err)
	}
}

func (m *Manager) removeAccess(id string) error {
	m.access.Lock()
	defer m.access.Unlock()
	state, err := m.stateDir()
	if err != nil {
		return err
	}
	return os.RemoveAll(filepath.Join(state, "access", id))
}
