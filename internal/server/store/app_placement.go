package store

import "gpuworks.ai/gpuworks/internal/server/apps/approw"

func appStorage(st Storage) approw.Storage {
	return approw.Storage{ID: st.ID, Name: st.Name, Type: st.Type, Enabled: st.Enabled, Default: st.IsDefault}
}

// AppStorages lists every storage as apps see it, the default first: the
// storages the create dialog of an instance weighs. Read when the dialog
// opens only.
func (s *Store) AppStorages() ([]approw.Storage, error) {
	rows, err := s.ListStorages()
	if err != nil {
		return nil, err
	}
	out := make([]approw.Storage, 0, len(rows))
	for _, row := range rows {
		out = append(out, appStorage(row))
	}
	return out, nil
}
