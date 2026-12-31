package controller

import (
	"context"
	"errors"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/auth"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/netplan"
	"gpuworks.ai/gpuworks/internal/server/network"
	"gpuworks.ai/gpuworks/internal/server/store"
)

var errModelSyncOwnerChanged = errors.New("model sync attempt is no longer owned")

// Capacity is temporary. Keep the selected source and explicit rate while each
// retry obtains fresh receiver credentials; it must not poison the peer pair.
// A side whose storage is being remounted is temporary too, but bounded: the
// agent's gate already waited as long as a remount may take, so the copy
// retries it once, and a second refusal in a row ends it with that side's
// code (ADR 0116 decision 5).
func (c *Controller) copyModelWithRelayRetry(ctx context.Context, key string, run *modelSyncRun, src peerSource, target *store.Node, file *store.ModelFile, path netplan.StoragePath) (proto.ModelSyncCopyResult, error) {
	rate := copyRateLimit(file.RateLimit, src.rateLimitKiB)
	// remounts counts the attempts in a row a side refused for a remount.
	remounts := 0
	for {
		result, err := c.hub.CopyModelPath(ctx, proto.ModelSyncCopyRequest{
			TransferID: run.transferID, Key: key, SourceNodeUUID: src.node.UUID, SourcePath: src.path,
			TargetNodeUUID: target.UUID, TargetPath: file.Path, TargetStorageID: file.StorageID,
			SourceIP: path.SourceIP, TargetIP: path.TargetIP, ExpectedFileBytes: src.sizeBytes,
			RateLimitKBs: rate, AllowRelay: network.PeerRelayAllowed(src.node, target),
		})
		var remount *messages.PeerRemountRefusal
		var changed bool
		var markErr error
		switch {
		case errors.Is(err, messages.ErrPeerRelayBusy):
			remounts = 0
			changed, markErr = c.store.MarkModelSyncWaiting(refOf(file), run.transferID, messages.PeerRelayBusy().Error(), messages.ErrorPeerRelayBusy)
		case errors.As(err, &remount):
			remounts++
			if remounts > 1 {
				return result, remount.Outcome()
			}
			changed, markErr = c.store.MarkModelSyncWaiting(refOf(file), run.transferID, remount.Error(), proto.ErrorStorageRemounting)
		default:
			return result, err
		}
		if markErr != nil {
			return result, markErr
		}
		if !changed {
			return result, errModelSyncOwnerChanged
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, ctx.Err()
		case <-timer.C:
		}
		sources, checkErr := c.peerSources(file.ModelID, target.ID, src.node.ID)
		if checkErr != nil {
			return result, checkErr
		}
		if len(sources) == 0 {
			return result, messages.PeerSourceUnavailable("selected source is no longer available")
		}
		if !c.hub.Online(target.UUID) {
			return result, messages.PeerTargetOffline()
		}
		freshTarget, checkErr := c.store.NodeByID(target.ID)
		if checkErr != nil {
			return result, checkErr
		}
		src.node, src.path, src.sizeBytes = sources[0].node, sources[0].path, sources[0].sizeBytes
		target = freshTarget
		path, checkErr = c.storagePath(src.node, target)
		if checkErr != nil {
			return result, checkErr
		}
		nextID := auth.NewUUID()
		c.syncs.mu.Lock()
		if c.syncs.byKey[key] != run || run.canceled.Load() || ctx.Err() != nil {
			c.syncs.mu.Unlock()
			return result, errModelSyncOwnerChanged
		}
		changed, checkErr = c.store.RestartModelSyncIfActive(refOf(file), run.transferID, nextID, src.node.ID, src.sizeBytes, rate)
		if changed {
			run.transferID = nextID
		}
		c.syncs.mu.Unlock()
		if checkErr != nil {
			return result, checkErr
		}
		if !changed {
			return result, errModelSyncOwnerChanged
		}
	}
}

// A dropped session does not prove that the two nodes cannot connect.
// Give a peer-only shard one minute between interrupted attempts, matching
// the source reconnect window in ADR 0127. A failed direct connection
// retains the ordinary three-hour delay. Terminal verdicts are never
// retried by retryLocalRankCopy, even when a deadline expires.
func (p *pairCooldown) coolModel(source, target uint, now time.Time, localRank bool, code string) {
	if localRank {
		switch code {
		case messages.ErrorPeerSourceDisconnected, messages.ErrorPeerTransferInterrupted,
			messages.ErrorNodeOffline, proto.ErrorPeerReceiveInterrupted:
			p.record(source, target, now, time.Minute)
			return
		}
	}
	p.cool(source, target, now)
}

// An internal rank has no operator retry. A failed receiver can be retried
// only when it reported an interruption or no specific cause. If the server
// had already recorded a cause, a receiver that only saw the archive stop
// leaves that download_required verdict in place (ADR 0127, decision 5).
func retryLocalRankCopy(file *store.ModelFile) bool {
	if file.Acquisition != proto.ModelAcquirePeer {
		return false
	}
	if file.State == proto.MFFailed {
		return proto.PeerTargetReportYieldsToSource(file.TransferErrorCode)
	}
	if file.State != proto.MFDownloadRequired {
		return false
	}
	switch file.TransferErrorCode {
	case messages.ErrorPeerNoSource, messages.ErrorPeerSourceDisconnected,
		messages.ErrorPeerSourceUnavailable, messages.ErrorNodeOffline,
		messages.ErrorPeerTransferInterrupted, messages.ErrorPeerDirectConnectFailed,
		proto.ErrorPeerReceiveInterrupted, messages.ErrorPeerTransferFailed:
		return true
	}
	return false
}
