package controller

import (
	"context"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// waitModelSync (agent/app/model_sync.go) reports the receiver's outcome
// independently of the source RPC (hub/peer_source_disconnect_test.go).
// A report can already be in flight when the source session closes. The
// server persists it before the controller receives the model-file event.
func TestLocalRankSyncFailureOrdering(t *testing.T) {
	for _, order := range []string{"target-event-first", "target-write-first", "source-first", "source-before-progress"} {
		for _, code := range []string{proto.ErrorPeerReceiveInterrupted, proto.ErrorPeerTargetDiskFull, proto.ErrorPeerCopyInvalid} {
			t.Run(order+"/"+code, func(t *testing.T) {
				checkLocalRankSyncFailure(t, order, code)
			})
		}
	}
}

func checkLocalRankSyncFailure(t *testing.T, order, code string) {
	t.Helper()
	st, rank, src, dst, file := setupLocalRankSync(t)
	dep, err := st.GetDeployment(file.DownloadDeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	rules, err := st.SourceRulesFor(dep)
	if err != nil {
		t.Fatal(err)
	}
	key := store.ModelFileKey(file.ID)
	firstDone := make(chan struct{})
	disconnect := make(chan struct{})
	requests := make(chan proto.ModelSyncCopyRequest, 2)
	h := &modelSyncHub{online: map[string]bool{src.UUID: true, dst.UUID: true}}
	h.copyFn = func(ctx context.Context, req proto.ModelSyncCopyRequest) (proto.ModelSyncCopyResult, error) {
		requests <- req
		if h.requestCount() == 1 {
			defer close(firstDone)
			select {
			case <-disconnect:
				return proto.ModelSyncCopyResult{}, messages.PeerSourceDisconnected(context.Canceled)
			case <-ctx.Done():
				return proto.ModelSyncCopyResult{}, ctx.Err()
			}
		}
		<-ctx.Done()
		return proto.ModelSyncCopyResult{}, ctx.Err()
	}
	c := New(st, h, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	ctx, cancel := context.WithCancel(t.Context())
	defer func() {
		cancel()
		waitForModelSyncIdle(t, c, key)
	}()
	row := func() *store.ModelFile {
		t.Helper()
		got, err := st.ModelFileByID(file.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	check := func() {
		t.Helper()
		if _, ready, err := c.ensureModelReady(ctx, dst, dep, rank, rules); err != nil || ready {
			t.Fatalf("unfinished rank ready=%t err=%v", ready, err)
		}
	}
	next := func() proto.ModelSyncCopyRequest {
		t.Helper()
		select {
		case req := <-requests:
			return req
		case <-time.After(2 * time.Second):
			t.Fatalf("no copy, row=%+v", row())
			return proto.ModelSyncCopyRequest{}
		}
	}
	check()
	first := next()
	report := func() {
		t.Helper()
		err := st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{
			Key: key, State: proto.MFFailed, Message: "receiver failure", TransferErrorCode: code,
			Path: "/models/" + first.TargetPath, BytesTotal: first.ExpectedFileBytes,
			Acquisition: proto.ModelAcquirePeer, TransferID: first.TransferID,
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	event := bus.Event{Topic: "modelfile", Key: key, Reason: proto.MFFailed}
	sourceFirst := order == "source-first" || order == "source-before-progress"
	if !sourceFirst {
		report()
	}
	if order == "target-event-first" {
		c.onEvent(event)
	} else {
		close(disconnect)
	}
	select {
	case <-firstDone:
	case <-time.After(2 * time.Second):
		t.Fatal("source RPC not released")
	}
	waitForModelSyncIdle(t, c, key)
	if order == "source-before-progress" {
		err := st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{
			Key: key, State: proto.MFSyncing, Path: "/models/" + first.TargetPath, BytesTotal: first.ExpectedFileBytes,
			BytesDone: 1, TransferBytesDone: 1, TransferID: first.TransferID, Acquisition: proto.ModelAcquirePeer,
		})
		if got := row(); err != nil || got.State != proto.MFDownloadRequired || got.TransferErrorCode != messages.ErrorPeerSourceDisconnected {
			t.Fatalf("late progress reopened the transfer: %+v err=%v", got, err)
		}
	}
	if sourceFirst {
		report()
	}
	if order != "target-event-first" {
		c.onEvent(event)
	}

	settled := row()
	if settled.TransferID != first.TransferID || settled.TransferSourceNodeID != src.ID {
		t.Fatalf("lost attempt identity: %+v", settled)
	}
	if code != proto.ErrorPeerReceiveInterrupted {
		if !sourceFirst && settled.TransferErrorCode != code {
			t.Errorf("lost target refusal %s: %+v", code, settled)
		}
		if sourceFirst && (settled.State != proto.MFFailed || settled.TransferErrorCode != messages.ErrorPeerSourceDisconnected || settled.Message != "receiver failure") {
			t.Errorf("lost server outcome or target refusal: %+v", settled)
		}
	}
	// A source reconnect is not proof of a working data path. Avoid an
	// immediate retry loop, but do not strand a peer-only shard for hours.
	h.online[src.UUID] = false
	check()
	h.online[src.UUID] = true
	now = now.Add(time.Minute - time.Second)
	check()
	if got := row(); got.TransferID != first.TransferID || got.State != settled.State || !got.UpdatedAt.Equal(settled.UpdatedAt) || h.requestCount() != 1 {
		t.Fatalf("rewrote or retried a cooling pair: %+v", got)
	}
	now = now.Add(time.Second)
	if !c.peerCool.cooling(src.ID, dst.ID, now) {
		t.Fatal("a shard retry shortened the cooldown for ordinary model and image copies")
	}
	check()
	got := row()
	if len(h.updates) != 0 {
		t.Fatal("local rank fell back to download")
	}
	if code != proto.ErrorPeerReceiveInterrupted {
		if got.TransferID != first.TransferID || got.State != settled.State || got.TransferErrorCode != settled.TransferErrorCode || h.requestCount() != 1 {
			t.Fatalf("retried refused copy: %+v", got)
		}
		now = now.Add(3 * time.Hour)
		check()
		if got := row(); got.TransferID != first.TransferID || h.requestCount() != 1 {
			t.Fatalf("cooldown expiry retried a terminal refusal: %+v", got)
		}
		return
	}
	if got.State != proto.MFSyncing || got.TransferID == first.TransferID {
		t.Fatalf("no fresh attempt after cooldown: %+v", got)
	}
	second := next()
	if second.TransferID != got.TransferID || second.TargetPath != file.Path || second.SourcePath != "/models/split/rank1" ||
		second.ExpectedFileBytes != rank.WeightBytes || second.SourceNodeUUID != src.UUID || h.requestCount() != 2 {
		t.Fatalf("wrong retry: %+v", second)
	}
	report() // A late report and event for the old ID must not stop the retry.
	c.onEvent(event)
	if after := row(); after.TransferID != second.TransferID || after.State != proto.MFSyncing || c.syncs.current(key) == nil {
		t.Fatalf("old attempt stopped the retry: %+v", after)
	}
}

// A target may finish verifying its copy between ensureModelReady's read
// and the conditional write that must precede any new RPC.
func TestLocalRankRetryPreservesNewerVerdict(t *testing.T) {
	for _, outcome := range []string{"verified", "canceled", "refused", "replaced"} {
		t.Run(outcome, func(t *testing.T) {
			st, rank, src, dst, file := setupLocalRankSync(t)
			ref := refOf(file)
			key := store.ModelFileKey(file.ID)
			if err := st.BeginModelSync(ref, src.ID, "original", rank.WeightBytes); err != nil {
				t.Fatal(err)
			}
			if err := st.SetModelSyncDownloadRequiredCode(ref, "original", "session ended", messages.ErrorPeerSourceDisconnected); err != nil {
				t.Fatal(err)
			}
			stale, err := st.ModelFileByID(file.ID)
			if err != nil {
				t.Fatal(err)
			}
			switch outcome {
			case "verified":
				err = st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{
					Key: key, State: proto.MFPresent, Acquisition: proto.ModelAcquirePeer, TransferID: "original",
					BytesDone: rank.WeightBytes, BytesTotal: rank.WeightBytes, Path: "/models/" + file.Path,
				})
			case "canceled":
				err = st.SetModelSyncDownloadRequiredCode(ref, "original", "canceled", messages.ErrorPeerTransferCanceled)
			case "refused":
				err = st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{
					Key: key, State: proto.MFFailed, Acquisition: proto.ModelAcquirePeer, TransferID: "original",
					TransferErrorCode: proto.ErrorPeerTargetDiskFull,
				})
			case "replaced":
				if err = st.BeginModelSync(ref, src.ID, "replacement", rank.WeightBytes); err == nil {
					err = st.SetModelSyncDownloadRequiredCode(ref, "replacement", "session ended", messages.ErrorPeerSourceDisconnected)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := st.ModelFileByID(file.ID)
			if err != nil || (outcome == "verified" && (!before.Ready() || before.Downloaded != rank.WeightBytes)) ||
				(outcome == "canceled" && before.TransferErrorCode != messages.ErrorPeerTransferCanceled) ||
				(outcome == "refused" && before.State != proto.MFFailed) || (outcome == "replaced" && before.TransferID != "replacement") {
				t.Fatalf("missing intervening outcome: %+v err=%v", before, err)
			}
			h := &modelSyncHub{online: map[string]bool{src.UUID: true, dst.UUID: true}, release: make(chan struct{})}
			c := New(st, h, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer func() {
				cancel()
				waitForModelSyncIdle(t, c, key)
			}()
			if handled, err := c.syncModelWithin(ctx, dst, rank, stale, nil); !handled || err != nil {
				t.Fatalf("stale retry handled=%v err=%v", handled, err)
			}
			after, err := st.ModelFileByID(file.ID)
			if err != nil || after.State != before.State || after.Downloaded != before.Downloaded || after.TransferID != before.TransferID ||
				after.TransferErrorCode != before.TransferErrorCode || c.syncs.current(key) != nil || h.requestCount() != 0 || len(h.updates) != 0 {
				t.Fatalf("stale retry overwrote %s: %+v err=%v", outcome, after, err)
			}
		})
	}
}

// A cached peer on another node is eligible immediately if the target
// shares a sync group with it. The failed pair remains in cooldown.
func TestLocalRankRetryUsesAnotherEligiblePeer(t *testing.T) {
	st, rank, src, dst, file := setupLocalRankSync(t)
	other, err := st.RegisterNode("other", store.HashToken("t3"), "other")
	if err != nil {
		t.Fatal(err)
	}
	reportManagementAddress(t, st, other.UUID, "10.0.0.3")
	cached, err := st.EnsureModelAcquisition(store.FileRef{ModelID: rank.ID, NodeID: other.ID}, relModelPath(rank), file.DownloadDeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BeginModelSync(refOf(cached), src.ID, "cached", rank.WeightBytes); err != nil {
		t.Fatal(err)
	}
	err = st.UpdateModelFileStatus(other.ID, proto.ModelFileStatus{
		Key: store.ModelFileKey(cached.ID), TransferID: "cached", State: proto.MFPresent, Acquisition: proto.ModelAcquirePeer,
		Path: "/models/" + cached.Path, BytesDone: rank.WeightBytes, BytesTotal: rank.WeightBytes,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.BeginModelSync(refOf(file), src.ID, "old", rank.WeightBytes); err != nil {
		t.Fatal(err)
	}
	if err := st.SetModelSyncDownloadRequiredCode(refOf(file), "old", "session ended", messages.ErrorPeerSourceDisconnected); err != nil {
		t.Fatal(err)
	}
	failed, err := st.ModelFileByID(file.ID)
	if err != nil {
		t.Fatal(err)
	}
	h := &modelSyncHub{online: map[string]bool{src.UUID: true, dst.UUID: true, other.UUID: true}, called: make(chan struct{}), release: make(chan struct{})}
	c := New(st, h, nil)
	c.peerCool.cool(src.ID, dst.ID, c.now())
	ctx, cancel := context.WithCancel(t.Context())
	defer func() {
		cancel()
		waitForModelSyncIdle(t, c, store.ModelFileKey(file.ID))
	}()
	groups, err := st.SyncGroups()
	if err != nil || len(groups) != 1 {
		t.Fatalf("sync groups: %+v %v", groups, err)
	}
	if err := st.DeleteSyncGroup(groups[0].ID); err != nil {
		t.Fatal(err)
	}
	c.trySyncModelFromPeer(ctx, dst, rank, failed)
	if got, err := st.ModelFileByID(file.ID); err != nil || got.TransferID != failed.TransferID || h.requestCount() != 0 {
		t.Fatalf("copied without a group: %+v %v", got, err)
	}
	if _, err := st.CreateSyncGroup(store.SyncGroupSpec{Name: "rank-peers", RateLimitKiB: 1024}); err != nil {
		t.Fatal(err)
	}
	c.trySyncModelFromPeer(ctx, dst, rank, failed)
	select {
	case <-h.called:
	case <-time.After(2 * time.Second):
		t.Fatal("no retry from alternate peer")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	req := h.requests[0]
	if len(h.requests) != 1 || req.SourceNodeUUID != other.UUID || req.SourcePath != "/models/"+cached.Path ||
		req.TargetPath != file.Path || req.RateLimitKBs != 1024 || len(h.updates) != 0 {
		t.Fatalf("unexpected alternate peer: %+v", req)
	}
}

// A separately registered subdirectory still has a user-selected source,
// even when its cause would let a derived rank retry automatically.
func TestLocalRankIndependentSubfolderNeedsManualRetry(t *testing.T) {
	st, _, src, dst, _ := setupModelSyncController(t)
	model, _, err := st.RegisterLocalModel(&store.Model{
		Source: "local", SourceID: "org/split", Revision: "local", Name: "split", ArtifactSubfolder: "rank0",
	}, store.FileRef{NodeID: src.ID}, "/models/split/rank0", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	ref := store.FileRef{ModelID: model.ID, NodeID: dst.ID}
	row, err := st.PrepareModelPeerSync(ref, relModelPath(model))
	if err != nil {
		t.Fatal(err)
	}
	h := &modelSyncHub{online: map[string]bool{src.UUID: true, dst.UUID: true}}
	c := New(st, h, nil)
	for _, state := range []string{proto.MFFailed, proto.MFDownloadRequired} {
		if err := st.BeginModelSync(ref, src.ID, state, 10); err != nil {
			t.Fatal(err)
		}
		if state == proto.MFFailed {
			err = st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{
				Key: store.ModelFileKey(row.ID), TransferID: state, State: state, Acquisition: proto.ModelAcquirePeer,
				TransferErrorCode: proto.ErrorPeerReceiveInterrupted,
			})
		} else {
			err = st.SetModelSyncDownloadRequiredCode(ref, state, "session ended", messages.ErrorPeerSourceDisconnected)
		}
		if err != nil {
			t.Fatal(err)
		}
		failed, err := st.ModelFileAt(ref)
		if err != nil || failed.State != state {
			t.Fatalf("missing failure: %+v %v", failed, err)
		}
		c.trySyncModelFromPeer(t.Context(), dst, model, failed)
		if after, err := st.ModelFileAt(ref); err != nil || after.State != state || after.TransferID != failed.TransferID ||
			after.TransferErrorCode != failed.TransferErrorCode || h.requestCount() != 0 || len(h.updates) != 0 {
			t.Fatalf("restarted user-selected source: %+v %v", after, err)
		}
	}
}

func TestLocalRankCooldownIsolatesSessionInterruptions(t *testing.T) {
	// Source disconnect and receiver interruption are both possible first
	// verdicts (see TestLocalRankSyncFailureOrdering). Neither establishes
	// an unreachable network path.
	now := time.Now()
	for _, code := range []string{messages.ErrorPeerSourceDisconnected, messages.ErrorPeerTransferInterrupted,
		messages.ErrorNodeOffline, proto.ErrorPeerReceiveInterrupted} {
		var p pairCooldown
		p.coolFor(1, 2, now, copyPolicy{peerOnly: true}.retryDelay(code))
		if !p.coolingFor(1, 2, now.Add(59*time.Second), true) ||
			p.coolingFor(1, 2, now.Add(time.Minute), true) || !p.cooling(1, 2, now.Add(time.Minute)) {
			t.Fatalf("wrong cooldowns for %s", code)
		}
		p.coolFor(1, 2, now.Add(time.Minute), copyPolicy{peerOnly: true}.retryDelay(code))
		if !p.coolingFor(1, 2, now.Add(90*time.Second), true) || p.coolingFor(1, 2, now.Add(2*time.Minute), true) {
			t.Fatalf("repeated %s did not back off from the new failure", code)
		}
	}
	var p pairCooldown
	p.coolFor(1, 2, now, copyPolicy{peerOnly: false}.retryDelay(messages.ErrorPeerSourceDisconnected))
	p.coolFor(3, 2, now, copyPolicy{peerOnly: true}.retryDelay(messages.ErrorPeerDirectConnectFailed))
	p.coolFor(3, 2, now.Add(time.Second), copyPolicy{peerOnly: true}.retryDelay(proto.ErrorPeerReceiveInterrupted))
	for _, id := range []uint{1, 3} {
		if !p.coolingFor(id, 2, now.Add(3*time.Hour-time.Second), true) || p.coolingFor(id, 2, now.Add(3*time.Hour+2*time.Second), true) {
			t.Fatalf("a non-shard or direct failure lost its three-hour cooldown for %d", id)
		}
	}
}
