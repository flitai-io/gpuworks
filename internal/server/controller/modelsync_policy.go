package controller

import (
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// copyPolicy is how a model may reach a node by peer copy. A model of a
// repository can fall back to a download and has an operator's retry; a rank
// derived from a local directory (store.LocalRankLink) exists only on its
// peers, so its copy retries by itself and never falls back.
type copyPolicy struct {
	// path is where the receiver writes, relative to its storage.
	path     string
	peerOnly bool
}

// modelCopyPolicy decides the policy for model. An agent may have replaced
// the requested relative path (existing) with its absolute location. A
// derived rank must resume in this generation's cache. A separately
// registered subfolder keeps the ordinary peer path contract.
func modelCopyPolicy(st *store.Store, model *store.Model, existing string) (copyPolicy, error) {
	root, err := st.LocalRankRoot(model)
	if err != nil {
		return copyPolicy{}, err
	}
	if root != 0 {
		return copyPolicy{path: store.LocalRankCopyPath(relModelPath(model), model.ID), peerOnly: true}, nil
	}
	return copyPolicy{path: peerSyncTargetPath(existing, relModelPath(model))}, nil
}

// interruptedCopyDelay matches the source reconnect window in ADR 0127.
const interruptedCopyDelay = time.Minute

// retryDelay is how long a pair waits after a copy that ended with code. A
// dropped session does not prove that the two nodes cannot connect, so a
// peer-only copy waits only for the reconnect. A failed direct connection
// keeps the ordinary wait. Terminal verdicts are never retried (retries). The
// target's own say nothing about the pair, so a peer-only copy started again
// once the cause is resolved does not wait.
func (p copyPolicy) retryDelay(code string) time.Duration {
	if p.peerOnly {
		switch code {
		case messages.ErrorPeerSourceDisconnected, messages.ErrorPeerTransferInterrupted,
			messages.ErrorNodeOffline, proto.ErrorPeerReceiveInterrupted:
			return interruptedCopyDelay
		case proto.ErrorPeerTargetDiskFull, proto.ErrorPeerCopyInvalid:
			return 0
		}
	}
	return peerCooldown
}

// retries reports whether a copy that ended starts again by itself. A
// peer-only copy has no operator retry, so only a verdict that repeating the
// copy cannot change ends it: a cancel, a full disk, an invalid or unsupported
// copy. A failed receiver is retried when it reported an interruption, a
// storage it could not reach, or no specific cause. If the server
// had already recorded a cause, a receiver that only saw the archive stop
// leaves that download_required verdict in place (ADR 0127, decision 5).
func (p copyPolicy) retries(file *store.ModelFile) bool {
	if !p.peerOnly {
		return false // Only an operator restarts an ordinary failed copy.
	}
	if file.Acquisition != proto.ModelAcquirePeer {
		return false
	}
	if file.State == proto.MFFailed {
		return proto.PeerTargetReportYieldsToSource(file.TransferErrorCode) ||
			file.TransferErrorCode == proto.ErrorPeerTargetStorageUnavailable
	}
	if file.State != proto.MFDownloadRequired {
		return false
	}
	switch file.TransferErrorCode {
	case messages.ErrorPeerNoSource, messages.ErrorPeerSourceDisconnected,
		messages.ErrorPeerSourceUnavailable, messages.ErrorPeerSourceReadFailed,
		messages.ErrorPeerTargetUnconfirmed, proto.ErrorPeerTargetStorageUnavailable,
		messages.ErrorNodeOffline, messages.ErrorPeerTransferInterrupted, messages.ErrorPeerDirectConnectFailed,
		proto.ErrorPeerReceiveInterrupted, messages.ErrorPeerTransferFailed:
		return true
	}
	return false
}
