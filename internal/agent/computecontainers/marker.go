package computecontainers

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"gpuworks.ai/gpuworks/internal/proto"
)

// marker is what the agent remembers of a compute container in its state directory
// (compute containers/<id>.json).
type marker struct {
	// Generation and Binding are the container's.
	Generation int64 `json:"generation"`
	Binding    int64 `json:"binding"`
	// Creating is set before the container is run and Created once it was
	// seen: a run that failed leaves no container and may be tried again.
	Creating bool `json:"creating,omitempty"`
	Created  bool `json:"created,omitempty"`
	// Image is what the container was created from; RebindImage a binding
	// image a rebind committed and has not yet created the container from;
	// BindingImages every binding image not yet removed.
	Image         string   `json:"image,omitempty"`
	RebindImage   string   `json:"rebind_image,omitempty"`
	BindingImages []string `json:"binding_images,omitempty"`
	// Volumes are the volumes the runtime made for the paths the image
	// declares as one: a commit leaves them out, so a rebind hands them on.
	Volumes []imageVolume `json:"volumes,omitempty"`
	// Sources are the storage and model directories bound into the container,
	// known to a restarted agent before it looks at the storages again.
	Sources []string `json:"sources,omitempty"`
	// GrantEnv are the environment keys the device grant set: a rebind blanks
	// those the new grant does not set, since the committed image has them.
	GrantEnv []string `json:"grant_env,omitempty"`
	// GPUIndexes and GPUIdents are the cards the container was created with.
	GPUIndexes []int    `json:"gpu_indexes,omitempty"`
	GPUIdents  []string `json:"gpu_idents,omitempty"`
	// Snapshot is the outcome of the last snapshot taken: it is not taken
	// again, and is reported until a newer one replaces it.
	Snapshot *proto.ComputeContainerSnapshotStatus `json:"snapshot,omitempty"`
}

// stateDir is where the manager keeps its files; its mode keeps other users
// of the node out of everything below.
func (m *Manager) stateDir() (string, error) {
	if m.cfg.StateDir == "" {
		return "", errors.New("the agent has no state directory")
	}
	abs, err := filepath.Abs(filepath.Join(m.cfg.StateDir, "compute_containers"))
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", err
	}
	return abs, os.Chmod(abs, 0o700)
}

// readMarker reads the marker; a missing one is the zero marker, one that
// cannot be read is an error: it may be all that tells of a container or of
// the image holding the user's files.
func (m *Manager) readMarker(id string) (marker, error) {
	var mk marker
	dir, err := m.stateDir()
	if err != nil {
		return mk, err
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return mk, nil
	}
	if err != nil {
		return mk, err
	}
	err = json.Unmarshal(data, &mk)
	return mk, err
}

// writeMarker replaces the marker atomically.
func (m *Manager) writeMarker(id string, mk marker) error {
	dir, err := m.stateDir()
	if err != nil {
		return err
	}
	data, err := json.Marshal(mk)
	if err != nil {
		return err
	}
	return replaceFile(filepath.Join(dir, id+".json"), data, 0o600)
}

func (m *Manager) dropMarker(id string) {
	if dir, err := m.stateDir(); err == nil {
		_ = os.Remove(filepath.Join(dir, id+".json"))
	}
}

// replaceFile writes path by renaming a synced temporary file over it.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // gone once renamed
	_, err = f.Write(data)
	err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close())
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
