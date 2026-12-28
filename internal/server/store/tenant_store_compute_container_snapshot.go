package store

import (
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/computecontainer/ccrow"
)

// "Save as image" (ADR 0173): the compute container carries the last request, and a
// successful one becomes a catalog row the owner saved, present on the node
// that committed it.

const (
	// ImagePurposeComputeContainer marks the catalog series of saved images, which
	// no inference or evaluation picks from.
	ImagePurposeComputeContainer = "compute_container"
	computeContainerImageSeries  = "compute-container-snapshots"
)

// requestComputeContainerSnapshot is the write of the method of that name.
func (t *TenantStore) requestComputeContainerSnapshot(by *Audit, id, name string) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
		savable := []string{proto.ComputeContainerRunning, proto.ComputeContainerStopped}
		if !row.Created || row.Desired == proto.ComputeContainerDesiredDeleted || !slices.Contains(savable, row.State) ||
			row.SnapshotState == proto.ComputeContainerSnapshotRunning {
			return unchanged, ccrow.ErrState
		}
		row.SnapshotSeq++
		row.SnapshotName, row.SnapshotState = name, proto.ComputeContainerSnapshotRunning
		row.SnapshotCode, row.SnapshotMessage, row.SnapshotSizeBytes = "", "", 0
		row.UpdatedAt = time.Now().UTC()
		return bodyChanged, t.saveComputeContainer(tx, row)
	})
}

// applySnapshotOutcome records on row the outcome of the snapshot it asked
// for, and answers a successful one, whose image is to be registered.
func applySnapshotOutcome(row *ComputeContainer, r *ccrow.SnapshotReport) *ccrow.SnapshotReport {
	if r == nil || r.Seq != row.SnapshotSeq || row.SnapshotState != proto.ComputeContainerSnapshotRunning ||
		(r.State != proto.ComputeContainerSnapshotSucceeded && r.State != proto.ComputeContainerSnapshotFailed) {
		return nil
	}
	row.SnapshotState, row.SnapshotCode, row.SnapshotMessage = r.State, r.Code, r.Message
	row.SnapshotSizeBytes = r.SizeBytes
	if r.State != proto.ComputeContainerSnapshotSucceeded {
		return nil
	}
	return r
}

// registerSavedImage adds the image of row's snapshot to the catalog, on the
// node that holds it, as the owner's. The reference is the one the server
// asked for, not the node's word.
func (t *TenantStore) registerSavedImage(tx *gorm.DB, row *ComputeContainer, r *ccrow.SnapshotReport) (string, error) {
	var series ImageSeries
	err := tx.Where("name = ?", computeContainerImageSeries).First(&series).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		series = ImageSeries{Name: computeContainerImageSeries, Purpose: ImagePurposeComputeContainer, Source: "custom", Enabled: true}
		err = tx.Create(&series).Error
	}
	if err != nil {
		return "", err
	}
	ref := proto.ComputeContainerSnapshotRef(row.ID, row.SnapshotSeq)
	image := Image{SeriesID: series.ID, Name: row.SnapshotName, ImageRef: ref, Source: "custom",
		AutoSelect: "manual", RegistrySources: "[]", VerificationState: "unknown", Enabled: true, SizeBytes: r.SizeBytes}
	if err := tx.Create(&image).Error; err != nil {
		return "", err
	}
	if err := tx.Create(&ImageNode{ImageVersionID: image.ID, NodeID: row.NodeID, State: ImageStatePresent,
		SizeBytes: r.SizeBytes, ImageDigestID: r.ImageID, Source: "local"}).Error; err != nil {
		return "", err
	}
	return ref, t.mark(tx).Create(&ComputeContainerImage{ImageID: image.ID, TenantID: t.id, UserID: row.UserID,
		ComputeContainerID: row.ID, CreatedAt: time.Now().UTC()}).Error
}

// SavedImages are the images saved from the tenant's compute containers.
func (t *TenantStore) SavedImages() ([]ccrow.SavedImage, error) {
	var rows []ComputeContainerImage
	if err := t.mark(t.reader()).Where("tenant_id = ?", t.id).Order("image_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	ids := make([]uint, len(rows))
	for i, row := range rows {
		ids[i] = row.ImageID
	}
	refs := map[uint]string{}
	err := inChunks(ids, func(chunk []uint) error {
		var images []Image
		err := t.reader().Select("id", "image_ref").Where("id IN ?", chunk).Find(&images).Error
		for _, image := range images {
			refs[image.ID] = image.ImageRef
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var out []ccrow.SavedImage
	for _, row := range rows {
		if ref, ok := refs[row.ImageID]; ok { // else deleted since
			out = append(out, ccrow.SavedImage{ImageID: row.ImageID, UserID: row.UserID, Ref: ref})
		}
	}
	return out, nil
}
