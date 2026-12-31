package store

import (
	"testing"

	"gorm.io/gorm"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
)

func TestLocalRankSyncSettingsLeaveLinkedFilesAlone(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	dep, err := createRankDeployment(f.st, "sync-settings", rankTemplateSpec(root, *source))
	if err != nil {
		t.Fatal(err)
	}
	for _, modelID := range []uint{root.ID, dep.ModelID} {
		ref := FileRef{ModelID: modelID, StorageID: source.StorageID, NodeID: source.NodeID}
		if err := f.st.SetModelSyncSource(ref, f.n2.ID); err != nil {
			t.Fatal(err)
		}
		if err := f.st.SetModelSyncRate(ref, 1024); err != nil {
			t.Fatal(err)
		}
		got, err := f.st.ModelFileAt(ref)
		if err != nil || got.Acquisition != proto.ModelAcquireRegistered || got.RateLimit != 0 || got.TransferSourceNodeID != 0 {
			t.Errorf("changed linked file: %+v err=%v", got, err)
		}
	}
}

// A copy can itself become a deployment's source once the receiving node
// reports it present (controller.copyIntoLocal).
func TestLocalRankCopyRateLeavesLinkedSourceAlone(t *testing.T) {
	f, root, source := rankSourceFixture(t)
	ref := FileRef{ModelID: root.ID, StorageID: f.local.ID, NodeID: f.n2.ID}
	copy, err := f.st.PrepareModelCopy(ref, "second")
	if err != nil {
		t.Fatal(err)
	}
	err = f.st.UpdateModelFileStatus(f.n2.ID, proto.ModelFileStatus{
		Key: ModelFileKey(copy.ID), TransferID: copy.TransferID, Acquisition: proto.ModelAcquireCopy,
		State: proto.MFPresent, Path: "/models/second", BytesTotal: source.SizeBytes, BytesDone: source.SizeBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	copy, err = f.st.ModelFileByID(copy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := createRankDeployment(f.st, "copy-settings", rankTemplateSpec(root, *copy)); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetModelCopyRate(ref, 1024); err != nil {
		t.Fatal(err)
	}
	if got, err := f.st.ModelFileAt(ref); err != nil || got.Acquisition != proto.ModelAcquireCopy || got.RateLimit != 0 {
		t.Fatalf("changed linked source: %+v err=%v", got, err)
	}
}

// Inject the source's outcome after the receiver's status handler has read
// the row but before its conditional update (deployment_state_transition_test.go).
func TestLocalRankTargetVerdictDuringSourceDisconnect(t *testing.T) {
	for _, state := range []string{proto.MFFailed, proto.MFPresent} {
		t.Run(state, func(t *testing.T) {
			f, root, source := rankSourceFixture(t)
			dep, err := createRankDeployment(f.st, "interleave", rankTemplateSpec(root, *source))
			if err != nil {
				t.Fatal(err)
			}
			ref := FileRef{ModelID: dep.ModelID, NodeID: f.n2.ID, StorageID: f.local.ID}
			file, err := f.st.EnsureModelAcquisition(ref, "target", dep.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.st.BeginModelSync(ref, f.n1.ID, "attempt", 20); err != nil {
				t.Fatal(err)
			}
			const name = "test:source_ends_before_target_verdict"
			wrote := false
			if err := f.st.DB().Callback().Update().Before("gorm:update").Register(name, func(tx *gorm.DB) {
				if wrote || tx.Statement.Table != "model_files" {
					return
				}
				wrote = true
				err := tx.Session(&gorm.Session{NewDB: true}).Exec("UPDATE model_files SET state = ?, transfer_error_code = ? WHERE id = ?",
					proto.MFDownloadRequired, messages.ErrorPeerSourceDisconnected, file.ID).Error
				if err != nil {
					_ = tx.AddError(err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			defer f.st.DB().Callback().Update().Remove(name)
			report := proto.ModelFileStatus{Key: ModelFileKey(file.ID), TransferID: "attempt", State: state, Acquisition: proto.ModelAcquirePeer}
			if state == proto.MFFailed {
				report.TransferErrorCode = proto.ErrorPeerTargetDiskFull
			} else {
				report.BytesDone, report.BytesTotal = 20, 20
			}
			if err := f.st.UpdateModelFileStatus(f.n2.ID, report); err != nil {
				t.Fatal(err)
			}
			got, err := f.st.ModelFileByID(file.ID)
			if err != nil || !wrote || got.State != state || got.Downloaded != report.BytesDone || got.TransferID != report.TransferID {
				t.Fatalf("receiver outcome lost: %+v err=%v", got, err)
			}
			if state == proto.MFFailed {
				if changed, err := f.st.MarkModelSyncWaiting(ref, "attempt", "busy", messages.ErrorPeerRelayBusy); err != nil || changed {
					t.Fatalf("wait replaced a refused copy: changed=%v err=%v", changed, err)
				}
				if changed, err := f.st.RestartModelSyncIfActive(ref, "attempt", "next", f.n1.ID, 20); err != nil || changed {
					t.Fatalf("restarted a refused copy: changed=%v err=%v", changed, err)
				}
			}
		})
	}
}
