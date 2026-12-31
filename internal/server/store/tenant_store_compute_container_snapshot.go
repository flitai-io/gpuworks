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
func (t *TenantStore) requestComputeContainerSnapshot(by *Audit, id, name string, most int) (ccrow.ComputeContainer, error) {
	return t.changeComputeContainer(by, id, func(tx *gorm.DB, row *ComputeContainer) (computeContainerChange, error) {
		return bodyChanged, t.saveSystemDisk(tx, row, name, most)
	})
}

// saveSystemDisk asks for row's container to be saved as the image name.
func (t *TenantStore) saveSystemDisk(tx *gorm.DB, row *ComputeContainer, name string, most int) error {
	savable := []string{proto.ComputeContainerRunning, proto.ComputeContainerStopped}
	if !row.Created || row.Desired == proto.ComputeContainerDesiredDeleted || !slices.Contains(savable, row.State) ||
		row.SnapshotState == proto.ComputeContainerSnapshotRunning {
		return ccrow.ErrState
	}
	if err := settled(tx, row.ID); err != nil {
		return err
	}
	if err := t.savedImagesLeft(tx, row.UserID, most); err != nil {
		return err
	}
	row.SnapshotSeq++
	row.SnapshotName, row.SnapshotState = name, proto.ComputeContainerSnapshotRunning
	row.SnapshotCode, row.SnapshotMessage, row.SnapshotSizeBytes = "", "", 0
	row.UpdatedAt = time.Now().UTC()
	return t.saveComputeContainer(tx, row)
}

// savedImagesLeft refuses account userID one more saved image when it keeps
// most (0: no limit), those being saved now included.
func (t *TenantStore) savedImagesLeft(tx *gorm.DB, userID uint, most int) error {
	var kept, saving int64
	if err := t.savedImages(t.mark(tx)).Where("user_id = ? AND NOT deleting", userID).Count(&kept).Error; err != nil {
		return err
	}
	if err := t.computeContainers(t.mark(tx)).Where("user_id = ? AND snapshot_state = ?", userID, proto.ComputeContainerSnapshotRunning).Count(&saving).Error; err != nil {
		return err
	}
	return oneMore(ccrow.QuotaSavedImages, int(kept+saving), most)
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
