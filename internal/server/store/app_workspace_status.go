package store

import (
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/apps/approw"
)

// What the nodes report of their workspaces (ADR 0154), applied in batches,
// and the workspaces' images in the image catalog: the images they run
// (purpose workspace) and the snapshots they were committed to (source
// snapshot, present on the workspace's node).

// ImageSourceSnapshot marks a catalog row a workspace snapshot made: a
// local image on one node (until synced to others), never pulled from a
// registry, deletable once nothing uses it.
const ImageSourceSnapshot = "snapshot"

// WorkspaceImageSeries names the image series an app's workspace images
// and snapshots are listed in.
func WorkspaceImageSeries(app string) string { return "workspace: " + app }

// workspaceChange is what a report did to a workspace, for the
// announcement after the commit.
type workspaceChange struct {
	id, reason string
	image      string
}

// ApplyAppWorkspaceStatuses applies node reports in one transaction
// (apps.WorkspaceStore). A report lands only on a workspace placed on the
// reporting node; a report of another generation's container, or a
// running report of a container of another binding, says nothing of the
// workspace now and is dropped (its snapshot outcome too, unless it is
// the current snapshot's).
func (s *Store) ApplyAppWorkspaceStatuses(reports []approw.WorkspaceReport) error {
	var changes []workspaceChange
	err := s.db.Transaction(func(tx *gorm.DB) error {
		changes = changes[:0]
		for _, r := range reports {
			change, err := applyWorkspaceReport(tx, r)
			if err != nil {
				return err
			}
			if change.id != "" {
				changes = append(changes, change)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range changes {
		s.publishApp(approw.WorkspaceKey(c.id), c.reason)
		if c.image != "" && s.Bus != nil {
			s.Bus.PublishChange("image", c.image, "created")
		}
	}
	return nil
}

func applyWorkspaceReport(tx *gorm.DB, r approw.WorkspaceReport) (workspaceChange, error) {
	row, err := workspaceRow(tx, r.ID)
	if errors.Is(err, approw.ErrNotFound) {
		return workspaceChange{}, nil
	}
	if err != nil || row.NodeID != r.NodeID {
		return workspaceChange{}, err
	}
	change := workspaceChange{id: row.ID, reason: approw.ChangeWorkspaceStatus}
	if row.Desired == proto.WorkspaceDesiredDeleted {
		if !r.Removed {
			return workspaceChange{}, nil
		}
		change.reason = approw.ChangeWorkspaceDeleted
		_, err := deleteAppWorkspacesTx(tx, []string{row.ID})
		return change, err
	}
	now := time.Now().UTC()
	updates := map[string]any{}
	if r.Snapshot != nil && r.Snapshot.Seq == row.SnapshotSeq && row.SnapshotSeq > 0 && row.SnapshotState == approw.SnapshotRunning &&
		r.Snapshot.State != approw.SnapshotRunning {
		image, err := applySnapshotReport(tx, row, *r.Snapshot, updates, now)
		if err != nil {
			return workspaceChange{}, err
		}
		change.image = image
	}
	if r.Generation != 0 && r.Generation != row.Generation {
		return finishWorkspaceReport(tx, row.ID, updates, change)
	}
	if r.Binding != 0 && r.Binding != row.Binding && r.State != proto.WorkspaceFailed {
		return finishWorkspaceReport(tx, row.ID, updates, change)
	}
	if r.Start != 0 && r.Start < row.StartSeq {
		// A report of an earlier start (a failure the start since asked
		// past): it says nothing of this one.
		return finishWorkspaceReport(tx, row.ID, updates, change)
	}
	state := workspaceStateFor(row, r.State)
	if state == "" {
		return finishWorkspaceReport(tx, row.ID, updates, change)
	}
	if r.Generation == row.Generation && !row.Created && r.Container {
		updates["created"] = true
	}
	if state != row.State {
		updates["state"] = state
		switch state {
		case proto.WorkspaceRunning:
			if row.State != proto.WorkspaceSnapshotting || row.StartedAt == nil {
				updates["started_at"] = now
			}
		case proto.WorkspaceStopped:
			updates["stopped_at"] = now
		}
	}
	switch state {
	case proto.WorkspaceFailed:
		updates["code"], updates["message"] = truncate(r.Code, appCodeMax), truncate(r.Message, appMessageMax)
		if err := releaseWorkspaceCards(tx, row.ID); err != nil {
			return workspaceChange{}, err
		}
	case proto.WorkspaceRunning, proto.WorkspaceStarting, proto.WorkspacePulling:
		updates["code"], updates["message"] = "", ""
	}
	return finishWorkspaceReport(tx, row.ID, updates, change)
}

func finishWorkspaceReport(tx *gorm.DB, id string, updates map[string]any, change workspaceChange) (workspaceChange, error) {
	if len(updates) == 0 {
		return workspaceChange{}, nil
	}
	updates["updated_at"] = time.Now().UTC()
	return change, tx.Model(&AppWorkspace{}).Where("id = ?", id).Updates(updates).Error
}

// workspaceStateFor is the state a report gives a workspace, "" to keep
// the one it has: a waiting workspace keeps waiting (its node holds it
// stopped) unless it failed; a report that the container still runs while
// it is to stop reads stopping; a report that it is stopped while it is to
// run says nothing (it predates the start: the node is starting it); a
// failed workspace stays failed until a start or a recreate.
func workspaceStateFor(row AppWorkspace, reported string) string {
	switch {
	case reported == "":
		return ""
	case reported == proto.WorkspaceFailed:
		return reported
	case row.State == proto.WorkspaceWaiting, row.State == proto.WorkspaceFailed:
		return ""
	case row.Desired == proto.WorkspaceDesiredStopped && reported != proto.WorkspaceStopped && reported != proto.WorkspaceSnapshotting:
		return proto.WorkspaceStopping
	case row.Desired == proto.WorkspaceDesiredRunning && reported == proto.WorkspaceStopped:
		return ""
	}
	return reported
}

// applySnapshotReport records the outcome of workspace row's current
// snapshot in updates; a success lists the image in the catalog, present on
// the workspace's node, and returns its reference.
func applySnapshotReport(tx *gorm.DB, row AppWorkspace, r approw.WorkspaceSnapshotReport, updates map[string]any, now time.Time) (string, error) {
	updates["snapshot_state"], updates["snapshot_finished_at"] = r.State, now
	updates["snapshot_code"], updates["snapshot_message"] = truncate(r.Code, appCodeMax), truncate(r.Message, appMessageMax)
	updates["snapshot_size_bytes"] = r.SizeBytes
	if r.State != approw.SnapshotSucceeded {
		return "", nil
	}
	id, created, err := registerSnapshotImage(tx, row, r, now)
	if err != nil {
		return "", err
	}
	updates["snapshot_image_id"] = id
	if !created {
		return "", nil
	}
	return row.SnapshotRef, nil
}

// registerSnapshotImage lists a snapshot's image in the catalog: a row of
// source snapshot in the app's workspace series (created when missing) and
// its presence on the workspace's node. A reference the catalog already
// lists keeps its row (a repeated report).
func registerSnapshotImage(tx *gorm.DB, row AppWorkspace, r approw.WorkspaceSnapshotReport, now time.Time) (uint, bool, error) {
	var existing Image
	err := tx.Select("id").Where("image_ref = ?", row.SnapshotRef).First(&existing).Error
	if err == nil {
		return existing.ID, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, false, err
	}
	seriesName := WorkspaceImageSeries(row.App)
	var series ImageSeries
	err = tx.Where("name = ?", seriesName).First(&series).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		series = ImageSeries{Name: seriesName, Purpose: ImagePurposeWorkspace, Source: "custom", Enabled: true}
		err = tx.Create(&series).Error
	}
	if err != nil {
		return 0, false, err
	}
	name := row.SnapshotName
	if name == "" {
		name = row.SnapshotRef
	}
	img := Image{SeriesID: series.ID, Name: truncate(name, 128), ImageRef: row.SnapshotRef, Source: ImageSourceSnapshot,
		Enabled: true, SizeBytes: r.SizeBytes, Notes: row.SnapshotDescription, RegistrySources: "[]", AutoSelect: "manual",
		VerificationState: "unknown"}
	if err := tx.Create(&img).Error; err != nil {
		return 0, false, err
	}
	size := r.SizeBytes
	presence := ImageNode{ImageVersionID: img.ID, NodeID: row.NodeID, State: ImageStatePresent, SizeBytes: r.SizeBytes,
		RuntimeSizeBytes: &size, ImageDigestID: truncate(r.ImageID, 128), Source: "local", CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&presence).Error; err != nil {
		return 0, false, err
	}
	return img.ID, true, nil
}

// RegisterWorkspaceImage lists image in the image catalog as one of app's
// workspace images: a custom row of purpose workspace in the app's
// workspace series, with sources (the app's image_sources that name it) as
// its further copies, unless the catalog lists it already
// (apps.WorkspaceStore). A row it registered before for this app gets the
// sources given, when there are any; any other row is left as it is.
func (s *Store) RegisterWorkspaceImage(app, image string, sources []string) error {
	var existing Image
	err := s.db.Select("id", "series_id").Where("image_ref = ?", image).First(&existing).Error
	isNew := errors.Is(err, gorm.ErrRecordNotFound)
	switch {
	case err == nil:
		if len(sources) == 0 || !s.seriesNamed(existing.SeriesID, WorkspaceImageSeries(app)) {
			return nil
		}
	case !isNew:
		return err
	}
	if sources == nil {
		sources = []string{}
	}
	raw, err := json.Marshal(sources)
	if err != nil {
		return err
	}
	_, err = s.UpsertImage(&Image{ImageRef: image, Name: image, Source: "custom", Purpose: ImagePurposeWorkspace,
		SeriesName: WorkspaceImageSeries(app), RegistrySources: string(raw), Enabled: true})
	return err
}

// seriesNamed reports whether series seriesID is the series called name.
func (s *Store) seriesNamed(seriesID uint, name string) bool {
	var series ImageSeries
	if err := s.db.Select("name").Where("id = ?", seriesID).First(&series).Error; err != nil {
		return false
	}
	return series.Name == name
}
