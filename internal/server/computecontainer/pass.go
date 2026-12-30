package computecontainer

import "gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"

// passStore remembers, for one pass over the queue, what many waiting
// compute containers ask alike.
type passStore struct {
	Store
	images   remembered[string, map[uint]bool]
	paths    remembered[uint, map[uint]string]
	storages remembered[uint, map[uint]bool]
	rooms    remembered[uint, map[uint]int64]
	dirs     remembered[struct{}, []ccrow.SharedDir]
}

// remembered keeps what was read by key; a failed read is made again.
type remembered[K comparable, V any] map[K]V

func (r *remembered[K, V]) of(key K, read func() (V, error)) (V, error) {
	if v, ok := (*r)[key]; ok {
		return v, nil
	}
	v, err := read()
	if err != nil {
		return v, err
	}
	if *r == nil {
		*r = remembered[K, V]{}
	}
	(*r)[key] = v
	return v, nil
}

func (p *passStore) NodesWithImage(ref string) (map[uint]bool, error) {
	return p.images.of(ref, func() (map[uint]bool, error) { return p.Store.NodesWithImage(ref) })
}

func (p *passStore) ModelPathsByNode(modelID uint) (map[uint]string, error) {
	return p.paths.of(modelID, func() (map[uint]string, error) { return p.Store.ModelPathsByNode(modelID) })
}

func (p *passStore) StorageReadyNodes(storageID uint) (map[uint]bool, error) {
	return p.storages.of(storageID, func() (map[uint]bool, error) { return p.Store.StorageReadyNodes(storageID) })
}

func (p *passStore) StorageRoomByNode(storageID uint) (map[uint]int64, error) {
	return p.rooms.of(storageID, func() (map[uint]int64, error) { return p.Store.StorageRoomByNode(storageID) })
}

func (p *passStore) ComputeContainerSharedDirs() ([]ccrow.SharedDir, error) {
	return p.dirs.of(struct{}{}, p.Store.ComputeContainerSharedDirs)
}
