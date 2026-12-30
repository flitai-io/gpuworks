package imagetransfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/prepobs"
)

// Copies a caller waits for: an image, whose copy goes on in the image ledger
// whoever waits, and a data volume of a compute container, which ends with its
// caller.

// copyLook is how often a copy is asked how far it is.
const copyLook = 2 * time.Second

// CopyImage has target get image imageID from source and returns when it holds
// it. progress hears the bytes so far.
func (s *Service) CopyImage(ctx context.Context, imageID uint, source, target string, progress func(bytes int64)) error {
	row, err := s.SyncImageFrom(ctx, imageID, target, source)
	for {
		if err != nil {
			return err
		}
		switch row.State {
		case ImageStatePresent:
			return nil
		case ImageStateFailed, ImageStateAbsent:
			return errors.New(row.Message)
		}
		progress(row.TransferredBytes)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(copyLook):
		}
		if row.TransferErrorCode == messages.ErrorPeerRelayBusy {
			row, err = s.SyncImageFrom(ctx, imageID, target, source)
		} else {
			row, err = s.store.ImageNode(imageID, row.NodeID)
		}
	}
}

// CopyVolume has node target get the files of a data volume of source into
// another, empty one and returns when it has them all. progress hears the bytes
// that arrived.
func (s *Service) CopyVolume(ctx context.Context, source, target string, from, to proto.ComputeContainerMount, progress func(bytes int64)) (err error) {
	sourceNode, err := s.store.NodeByUUID(source)
	if err != nil {
		return nodeNotFoundErr(source, err)
	}
	targetNode, err := s.store.NodeByUUID(target)
	if err != nil {
		return nodeNotFoundErr(target, err)
	}
	way, err := s.store.StoragePath(sourceNode, targetNode)
	if err != nil {
		return err
	}
	id, token := auth.NewUUID(), auth.NewToken(32)
	ctx, finish := s.transport.BeginObservedPeerTransfer(ctx, prepobs.PeerTransferSpec{TransferID: id, Kind: "volume", Operation: "copy",
		SourceNodeUUID: source, TargetNodeUUID: target, ResourceKey: path.Base(to.Rel)})
	defer func() { finish(err, false) }()

	raw, err := s.transport.CallNodeForTransfer(ctx, target, proto.RPCComputeContainerVolumeReceive,
		proto.ComputeContainerVolumeReceiveParams{TransferID: id, Volume: to, Token: token, BindIP: way.TargetIP}, false)
	if err != nil {
		return fmt.Errorf("have the target receive: %w", err)
	}
	var at proto.ComputeContainerVolumeReceiveResult
	if err := json.Unmarshal(raw, &at); err != nil {
		return fmt.Errorf("read the target's answer: %w", err)
	}
	relay := s.transport.ArchiveRelayFor(source, target, proto.PeerRelayVolume, id, nil)
	allowed := s.store.PeerRelayAllowed(sourceNode.ID, targetNode.ID) && relay != nil
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	arrived := s.watchVolumeCopy(ctx, cancel, target, id, progress)
	raw, _, err = sendPeerArchive(ctx, source, proto.RPCComputeContainerVolumeSend, id, proto.ComputeContainerVolumeSendParams{
		TransferID: id, Volume: from, Token: token, Endpoints: at.Endpoints, Fingerprint: at.Fingerprint, SourceIP: way.SourceIP, AllowRelay: allowed,
	}, true, allowed, s.transport.CallNodeForTransfer, []ArchiveRelay{relay})
	if err != nil {
		cancel(err)
		if got := <-arrived; got.State == proto.ComputeContainerVolumeCopyFailed {
			// The target knows best why it took no more.
			return fmt.Errorf("%s: %w", got.Message, context.Cause(ctx))
		}
		return context.Cause(ctx)
	}
	var sent proto.ComputeContainerVolumeSendResult
	if err := json.Unmarshal(raw, &sent); err != nil {
		return fmt.Errorf("read the source's answer: %w", err)
	}
	got := <-arrived
	switch {
	case got.State != proto.ComputeContainerVolumeCopyDone:
		return errors.Join(fmt.Errorf("the target did not finish: %s %s", got.State, got.Message), context.Cause(ctx))
	case got.Entries != sent.Entries || got.Bytes != sent.Bytes:
		return fmt.Errorf("the target has %d files of %d bytes, the source sent %d of %d", got.Entries, got.Bytes, sent.Entries, sent.Bytes)
	}
	return nil
}

// watchVolumeCopy asks target about copy id until it ended or ctx did, and
// answers its last word. A copy that gets nowhere for as long as an image may
// stall is cancelled.
func (s *Service) watchVolumeCopy(ctx context.Context, cancel context.CancelCauseFunc, target, id string, progress func(int64)) <-chan proto.ComputeContainerVolumeCopyStatus {
	out := make(chan proto.ComputeContainerVolumeCopyStatus, 1)
	_, patience := s.stallTimings()
	go func() {
		var last proto.ComputeContainerVolumeCopyStatus
		moved := time.Now()
		for ctx.Err() == nil {
			now, err := s.volumeCopyStatus(ctx, target, id)
			if err == nil {
				if now.State != proto.ComputeContainerVolumeCopyRunning {
					last = now
					break
				}
				if now.Bytes != last.Bytes {
					moved = time.Now()
					progress(now.Bytes)
				}
				last = now
			}
			if time.Since(moved) > patience {
				cancel(errors.New("the copy made no progress"))
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(copyLook):
			}
		}
		if ctx.Err() != nil {
			// Once more: what made the source fail may be the target's to say.
			once, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if now, err := s.volumeCopyStatus(once, target, id); err == nil {
				last = now
			}
			stop()
		}
		out <- last
	}()
	return out
}

func (s *Service) volumeCopyStatus(ctx context.Context, target, id string) (st proto.ComputeContainerVolumeCopyStatus, err error) {
	raw, err := s.transport.CallNodeForTransfer(ctx, target, proto.RPCComputeContainerVolumeCopy, proto.ComputeContainerVolumeCopyParams{TransferID: id}, false)
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(raw, &st)
}
