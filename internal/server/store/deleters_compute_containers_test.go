package store

import (
	"fmt"
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
	"gpuworks.ai/gpuworks/internal/server/sshkeys"
)

// seedComputeContainerRow inserts a stopped compute container of the default
// tenant's account 1 under id, as change leaves it.
func seedComputeContainerRow(t *testing.T, s *Store, id string, change func(*ComputeContainer)) {
	t.Helper()
	row := ComputeContainer{ID: id, TenantID: DefaultTenantID, UserID: 1, Name: id, Desired: proto.ComputeContainerDesiredStopped,
		State: proto.ComputeContainerStopped, Generation: 1, Binding: 1, StartSeq: 1, Image: "example.com/base:1"}
	if change != nil {
		change(&row)
	}
	seedRows(t, s, &row)
}

func seedRows(t *testing.T, s *Store, rows ...any) {
	t.Helper()
	for _, row := range rows {
		if err := s.DB().Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
}

// deleteSet runs set on the items in one transaction and announces on topic
// those it did not refuse.
func deleteSet[K comparable](s *Store, keys []string, ids []K, topic string, set func(tx *gorm.DB, ids []K) (map[K]error, error)) ([]error, error) {
	var refused map[K]error
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		refused, err = set(tx, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]error, len(keys))
	for i, id := range ids {
		if out[i] = refused[id]; out[i] == nil {
			s.Bus.PublishChange(topic, keys[i], ccrow.ChangeDeleted)
		}
	}
	return out, nil
}

// refusingNone adapts a set function that refuses nothing.
func refusingNone[K comparable](set func(*gorm.DB, []K) error) func(*gorm.DB, []K) (map[K]error, error) {
	return func(tx *gorm.DB, ids []K) (map[K]error, error) { return nil, set(tx, ids) }
}

func init() {
	deleteCases["compute_container"] = deleteCase{
		named: true,
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var ids []string
			for i := range n {
				id := fmt.Sprintf("cc-%012d", i)
				seedComputeContainerRow(t, s, id, nil)
				seedRows(t, s, &ComputeContainerArg{ComputeContainerID: id, List: computeContainerCommand, Value: "sleep"},
					&ComputeContainerEnv{ComputeContainerID: id, Name: "A"}, &ComputeContainerSetEnv{ComputeContainerID: id, Name: "B"}, &ComputeContainerMount{ComputeContainerID: id, Kind: ccrow.MountModel, RefID: 1, Target: "/m"},
					&ComputeContainerPort{ComputeContainerID: id, Port: 80, Name: "web"}, &ComputeContainerBoundCard{ComputeContainerID: id, Ident: "GPU-0"},
					&CardClaim{ComputeContainerID: id, GPUIndex: i, Held: true, NodeID: 1, Ident: "GPU-0"})
				ids = append(ids, id)
			}
			return ids, nil
		},
		del: func(s *Store, keys []string) ([]error, error) {
			return deleteSet(s, keys, keys, ccrow.Topic, refusingNone(deleteComputeContainersTx))
		},
		topics: []string{ccrow.Topic},
	}
	deleteCases["compute_container_volume"] = deleteCase{
		named: true,
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var ids []string
			for i := range n + 1 {
				id := fmt.Sprintf("vol-%012d", i)
				seedRows(t, s, &ComputeContainerVolume{ID: id, TenantID: DefaultTenantID, UserID: 1, Name: id, StorageID: 1, State: ccrow.VolumeActive})
				ids = append(ids, id)
			}
			seedComputeContainerRow(t, s, "cc-000000000000", func(w *ComputeContainer) { w.VolumeID = ids[n] })
			return ids[:n], ids[n:]
		},
		del: func(s *Store, keys []string) ([]error, error) {
			return deleteSet(s, keys, keys, ComputeContainerVolumeTopic, deleteComputeContainerVolumesTx)
		},
		topics: []string{ComputeContainerVolumeTopic},
	}
	deleteCases["saved_image"] = deleteCase{
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var ids []string
			for i := range n {
				seedRows(t, s, &ComputeContainerImage{ImageID: uint(i + 1), TenantID: DefaultTenantID, UserID: 1, ComputeContainerID: "cc-000000000000"})
				ids = append(ids, fmt.Sprint(i+1))
			}
			return ids, nil
		},
		del: func(s *Store, keys []string) ([]error, error) {
			return deleteSet(s, keys, idsOfKeys(keys), "image", refusingNone(deleteSavedImagesTx))
		},
		topics: []string{"image"},
	}
	deleteCases["ssh_key"] = deleteCase{
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var ids []string
			for i := range n {
				row := UserSSHKey{TenantID: DefaultTenantID, UserID: 1, Name: "k", PublicKey: "ssh-ed25519 A", Fingerprint: fmt.Sprint(i)}
				seedRows(t, s, &row)
				ids = append(ids, fmt.Sprint(row.ID))
			}
			return ids, nil
		},
		del: func(s *Store, keys []string) ([]error, error) {
			return deleteSet(s, keys, idsOfKeys(keys), sshkeys.Topic, refusingNone(deleteSSHKeysTx))
		},
		topics: []string{sshkeys.Topic},
	}
	deleteCases["compute_container_shared_dir"] = deleteCase{
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var ids []string
			for i := range n + 1 {
				row := ComputeContainerSharedDir{Name: fmt.Sprintf("dir-%d", i), StorageID: 1}
				seedRows(t, s, &row)
				ids = append(ids, fmt.Sprint(row.ID))
			}
			seedComputeContainerRow(t, s, "cc-000000000000", nil)
			seedRows(t, s, &ComputeContainerMount{ComputeContainerID: "cc-000000000000", Kind: ccrow.MountShared, RefID: idsOfKeys(ids)[n], Target: "/shared/d"})
			return ids[:n], ids[n:]
		},
		del: func(s *Store, keys []string) ([]error, error) {
			return deleteSet(s, keys, idsOfKeys(keys), ComputeContainerSharedDirTopic, deleteComputeContainerSharedDirsTx)
		},
		topics: []string{ComputeContainerSharedDirTopic},
	}
	deleteCases["compute_container_quota"] = deleteCase{
		seed: func(t *testing.T, s *Store, n int) ([]string, []string) {
			var ids []string
			for i := range n {
				seedRows(t, s, &UserComputeContainerQuota{UserID: uint(i + 1), MaxCards: 1})
				ids = append(ids, fmt.Sprint(i+1))
			}
			return ids, nil
		},
		del: func(s *Store, keys []string) ([]error, error) {
			return deleteSet(s, keys, idsOfKeys(keys), ComputeContainerQuotaTopic, refusingNone(deleteComputeContainerQuotasTx))
		},
		topics: []string{ComputeContainerQuotaTopic},
	}
}
