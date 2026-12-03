package store

// JobRunOccupant names a job run that holds cards, as the scheduling
// overview shows it: its app, job and instance.
type JobRunOccupant struct {
	ID           string
	App          string
	Job          string
	InstanceID   string
	InstanceName string
}

// JobRunOccupants names the job runs ids, by ID, in one read by primary key
// joined to their instances; an ID with no run is left out. The overview
// calls it once with the runs that hold cards now.
func (s *Store) JobRunOccupants(ids []string) (map[string]JobRunOccupant, error) {
	out := make(map[string]JobRunOccupant, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []JobRunOccupant
	err := s.reader().Table("app_job_runs AS r").
		Select("r.id AS id, r.app AS app, r.job AS job, r.instance_id AS instance_id, i.name AS instance_name").
		Joins("LEFT JOIN app_instances AS i ON i.id = r.instance_id").
		Where("r.id IN ?", ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

// WorkspaceOccupant names a workspace that holds cards, as the scheduling
// overview shows it: its name, app and instance.
type WorkspaceOccupant struct {
	ID           string
	Name         string
	App          string
	InstanceID   string
	InstanceName string
}

// WorkspaceOccupants names the workspaces ids, by ID, in one read by
// primary key joined to their instances; an ID with no workspace is left
// out.
func (s *Store) WorkspaceOccupants(ids []string) (map[string]WorkspaceOccupant, error) {
	out := make(map[string]WorkspaceOccupant, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []WorkspaceOccupant
	err := s.reader().Table("app_workspaces AS w").
		Select("w.id AS id, w.name AS name, w.app AS app, w.instance_id AS instance_id, i.name AS instance_name").
		Joins("LEFT JOIN app_instances AS i ON i.id = w.instance_id").
		Where("w.id IN ?", ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}
