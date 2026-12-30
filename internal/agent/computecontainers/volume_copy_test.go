package computecontainers

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

const otherVolID = "vol-ba9876543210"

func volumeOf(id, format string) proto.ComputeContainerMount {
	return proto.ComputeContainerMount{StorageID: 2, Rel: proto.ComputeContainerVolumeRel(id), Target: "/workspace", Volume: true, Format: format, LimitBytes: gib}
}

// copyEnds waits for a copy on one node.
func (h *harness) copyEnds(t *testing.T, id string) proto.ComputeContainerVolumeCopyStatus {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if st := h.m.VolumeCopy(proto.ComputeContainerVolumeCopyParams{TransferID: id}); st.State != proto.ComputeContainerVolumeCopyRunning {
			return st
		}
	}
	t.Fatal("the copy does not end")
	return proto.ComputeContainerVolumeCopyStatus{}
}

func receiveAt(t *testing.T, h *harness, volume proto.ComputeContainerMount) proto.ComputeContainerVolumeReceiveResult {
	t.Helper()
	at, err := h.m.ReceiveVolume(proto.ComputeContainerVolumeReceiveParams{TransferID: "one", Volume: volume, Token: "secret", BindIP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return at
}

func (h *harness) send(ctx context.Context, format string, at proto.ComputeContainerVolumeReceiveResult, token string, raw net.Conn) (proto.ComputeContainerVolumeSendResult, error) {
	return h.m.SendVolume(ctx, proto.ComputeContainerVolumeSendParams{TransferID: "one", Volume: volumeOf(volID, format), Token: token,
		Endpoints: at.Endpoints, Fingerprint: at.Fingerprint, AllowRelay: true}, raw)
}

func TestAStoppedContainersVolumeIsCopiedToAnotherNode(t *testing.T) {
	for _, format := range []string{proto.ComputeContainerVolumeDirectory, proto.ComputeContainerVolumeDisk} {
		t.Run(format, func(t *testing.T) {
			from, to := newHarness(t), newHarness(t)
			spec := from.diskSpec()
			spec.Mounts[0].Format = format
			from.apply(spec)
			from.rec.state(t, proto.ComputeContainerRunning, "")
			at := from.lastRun().Mounts[0].Source
			if err := os.WriteFile(filepath.Join(at, "notes"), []byte("mine"), 0o640); err != nil {
				t.Fatal(err)
			}
			if _, err := from.send(t.Context(), format, proto.ComputeContainerVolumeReceiveResult{Endpoints: []string{"127.0.0.1:1"}, Fingerprint: "x"}, "x", nil); err == nil {
				t.Fatal("a volume a container runs with was sent")
			}
			from.set(t, spec, proto.ComputeContainerDesiredStopped, proto.ComputeContainerStopped)

			at2 := receiveAt(t, to, volumeOf(otherVolID, format))
			// Out of reach directly, the files take the relayed way.
			gone := proto.ComputeContainerVolumeReceiveResult{Endpoints: []string{"127.0.0.1:1"}, Fingerprint: at2.Fingerprint}
			if out, err := from.send(t.Context(), format, gone, "secret", nil); err != nil || out.DirectDialError == "" {
				t.Fatalf("out of reach: %+v %v", out, err)
			}
			raw, err := to.m.VolumeReceiver(t.Context(), "one")
			if err != nil {
				t.Fatal(err)
			}
			sent, err := from.send(t.Context(), format, gone, "secret", raw)
			received := to.copyEnds(t, "one")
			if err != nil || received.State != proto.ComputeContainerVolumeCopyDone || sent.Bytes != 4 || sent.Bytes != received.Bytes || sent.Entries != received.Entries {
				t.Fatalf("sent %+v %v, received %+v", sent, err, received)
			}
			for _, h := range []*harness{from, to} {
				h.disks.with(func() {
					if len(h.disks.attached)+len(h.disks.held) != 0 {
						t.Errorf("a disk is still attached: %v %v", h.disks.attached, h.disks.held)
					}
				})
			}
			// A container of the other node finds the files; the first still has its own.
			spec.Mounts[0].Rel = proto.ComputeContainerVolumeRel(otherVolID)
			spec.Desired = proto.ComputeContainerDesiredRunning
			to.apply(spec)
			to.rec.state(t, proto.ComputeContainerRunning, "")
			if got := readFile(filepath.Join(to.lastRun().Mounts[0].Source, "notes")); got != "mine" {
				t.Errorf("the copy holds %q", got)
			}
			spec.Mounts[0].Rel = proto.ComputeContainerVolumeRel(volID)
			from.set(t, spec, proto.ComputeContainerDesiredRunning, proto.ComputeContainerRunning)
			if readFile(filepath.Join(at, "notes")) != "mine" {
				t.Error("the original is gone")
			}
		})
	}
}

func TestAVolumeBeingCopiedIsLeftAlone(t *testing.T) {
	h := newHarness(t)
	receiveAt(t, h, volumeOf(volID, proto.ComputeContainerVolumeDirectory))
	if out, err := h.m.VolumeFiles(proto.ComputeContainerVolumeFilesParams{StorageID: 2, VolumeID: volID, Want: proto.ComputeContainerVolumeInTrash}); err == nil || out.Done {
		t.Error("it went to the trash")
	}
	spec := h.diskSpec()
	spec.Mounts[0].Format = proto.ComputeContainerVolumeDirectory
	h.apply(spec)
	if st := h.rec.state(t, proto.ComputeContainerFailed, proto.ErrorComputeContainerMount); !strings.Contains(st.Message, "is being copied") || h.runCount() != 0 {
		t.Errorf("a container started with it: %+v", st)
	}
}

func TestErasingAVolumeEndsTheCopyIntoIt(t *testing.T) {
	h := newHarness(t)
	receiveAt(t, h, volumeOf(volID, proto.ComputeContainerVolumeDisk))
	for deadline := time.Now().Add(10 * time.Second); !h.files(t, volID, proto.ComputeContainerVolumeErased); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it is never erased")
		}
	}
	if st := h.copyEnds(t, "one"); st.State != proto.ComputeContainerVolumeCopyFailed {
		t.Errorf("the copy is %+v", st)
	}
	h.disks.with(func() {
		if len(h.disks.attached)+len(h.disks.held) != 0 {
			t.Errorf("a disk is still attached: %v %v", h.disks.attached, h.disks.held)
		}
	})
	if st := h.m.VolumeCopy(proto.ComputeContainerVolumeCopyParams{TransferID: "other"}); st.State != proto.ComputeContainerVolumeCopyUnknown {
		t.Errorf("a copy that never was is %+v", st)
	}
}

func TestErasingAVolumeDetachesWhatACopyLeftOfIt(t *testing.T) {
	h := newHarness(t)
	mount := volumeOf(volID, proto.ComputeContainerVolumeDisk)
	if _, _, err := h.m.holdVolume(t.Context(), mount); err != nil {
		t.Fatal(err)
	}
	h.restart() // the hold ends with the agent, the disk stays
	for deadline := time.Now().Add(10 * time.Second); !h.files(t, volID, proto.ComputeContainerVolumeErased); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it is never erased")
		}
	}
	h.disks.with(func() {
		if len(h.disks.attached) != 0 {
			t.Errorf("a disk is still attached: %v", h.disks.attached)
		}
	})
}

func TestACopyThatCannotBeWholeFails(t *testing.T) {
	directory := proto.ComputeContainerVolumeDirectory
	t.Run("into a volume with files", func(t *testing.T) {
		h := newHarness(t)
		h.seedVolume(t, volID, t.TempDir())
		_, err := h.m.ReceiveVolume(proto.ComputeContainerVolumeReceiveParams{TransferID: "one", Volume: volumeOf(volID, directory), Token: "t", BindIP: "127.0.0.1"})
		if err == nil || !strings.Contains(err.Error(), "not empty") {
			t.Fatalf("err = %v", err)
		}
		if h.m.volumes.held(volID) {
			t.Error("the volume is still held")
		}
	})
	t.Run("the source stops", func(t *testing.T) {
		from, to := newHarness(t), newHarness(t)
		at := receiveAt(t, to, volumeOf(otherVolID, directory))
		dir := from.volumePath(proto.ComputeContainerVolumeRel(volID))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "large"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := f.Truncate(1 << 40); err != nil { // reads as zeros for long enough
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			for to.m.VolumeCopy(proto.ComputeContainerVolumeCopyParams{TransferID: "one"}).Bytes == 0 {
				time.Sleep(time.Millisecond)
			}
			cancel()
		}()
		_, err = from.send(ctx, directory, at, "secret", nil)
		if received := to.copyEnds(t, "one"); err == nil || received.State != proto.ComputeContainerVolumeCopyFailed {
			t.Errorf("sent: %v, received %+v", err, received)
		}
	})
	t.Run("a stranger", func(t *testing.T) {
		from, to := newHarness(t), newHarness(t)
		from.seedVolume(t, volID, t.TempDir())
		at := receiveAt(t, to, volumeOf(otherVolID, directory))
		if _, err := from.send(t.Context(), directory, at, "guess", nil); err == nil {
			t.Error("a stranger sent files")
		}
		if names, _ := os.ReadDir(to.volumePath(proto.ComputeContainerVolumeRel(otherVolID))); len(names) != 0 {
			t.Errorf("a stranger left %v", names)
		}
	})
}
