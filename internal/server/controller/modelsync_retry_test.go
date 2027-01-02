package controller

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/deploy"
	"gpuworks.ai/gpuworks/internal/server/messages"
	"gpuworks.ai/gpuworks/internal/server/store"
)

func TestPeerRelayBusyRetriesSameModelSourceWithFreshOwnership(t *testing.T) {
	st, model, src, dst, file := setupModelSyncController(t)
	attempts := make(chan proto.ModelSyncCopyRequest, 4)
	hub := &modelSyncHub{online: map[string]bool{"src": true, "dst": true}}
	hub.copyFn = func(ctx context.Context, req proto.ModelSyncCopyRequest) (proto.ModelSyncCopyResult, error) {
		attempts <- req
		if hub.requestCount() == 1 {
			return proto.ModelSyncCopyResult{}, messages.PeerRelayBusy()
		}
		<-ctx.Done()
		return proto.ModelSyncCopyResult{}, ctx.Err()
	}
	c := New(st, hub, nil)
	if !c.trySyncModelFromPeer(context.Background(), dst, model, file) {
		t.Fatal("not started")
	}
	first := <-attempts
	var second proto.ModelSyncCopyRequest
	select {
	case second = <-attempts:
	case <-time.After(6 * time.Second):
		t.Fatal("capacity was treated as terminal failure")
	}
	if first.TransferID == second.TransferID || first.SourceNodeUUID != second.SourceNodeUUID || first.TargetNodeUUID != second.TargetNodeUUID || first.RateLimitKBs != second.RateLimitKBs {
		t.Fatalf("retry replaced choice or reused credentials: %+v %+v", first, second)
	}
	if c.peerCool.cooling(src.ID, dst.ID, c.now()) {
		t.Fatal("capacity rejection cooled the peer pair")
	}
	if err := st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{Key: store.ModelFileKey(file.ID), TransferID: first.TransferID, State: proto.MFFailed, Message: "retired receiver"}); err != nil {
		t.Fatal(err)
	}
	current, _ := st.ModelFileByID(file.ID)
	if current.TransferID != second.TransferID || current.State != proto.MFSyncing {
		t.Fatalf("stale report changed retry: %+v", current)
	}
	if _, err := c.Transfers().Cancel(context.Background(), model.ID, dst.UUID); err != nil {
		t.Fatal(err)
	}
	waitForModelSyncIdle(t, c, store.ModelFileKey(file.ID))
}

func TestPeerRelayBusyModelWaitIsCancelableWithoutPublicFallback(t *testing.T) {
	st, model, src, dst, file := setupModelSyncController(t)
	hub := &modelSyncHub{online: map[string]bool{"src": true, "dst": true}, copyErr: messages.PeerRelayBusy(), called: make(chan struct{})}
	c := New(st, hub, nil)
	if !c.trySyncModelFromPeer(context.Background(), dst, model, file) {
		t.Fatal("not started")
	}
	<-hub.called
	deadline := time.Now().Add(2 * time.Second)
	for {
		row, _ := st.ModelFileByID(file.ID)
		if row.TransferErrorCode == messages.ErrorPeerRelayBusy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not waiting: %+v", row)
		}
		time.Sleep(time.Millisecond)
	}
	row, err := c.Transfers().Cancel(context.Background(), model.ID, dst.UUID)
	if err != nil {
		t.Fatal(err)
	}
	waitForModelSyncIdle(t, c, store.ModelFileKey(file.ID))
	if err := st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{Key: store.ModelFileKey(file.ID), TransferID: row.TransferID, State: proto.MFSyncing}); err != nil {
		t.Fatal(err)
	}
	row, _ = st.ModelFileByID(file.ID)
	if row.State != proto.MFDownloadRequired || row.TransferErrorCode != "PEER_TRANSFER_CANCELED" || hub.requestCount() != 1 || c.peerCool.cooling(src.ID, dst.ID, c.now()) {
		t.Fatalf("cancel reopened or fell back: %+v, attempts=%d", row, hub.requestCount())
	}
}

func TestPeerRelayBusyModelRestorationRetiresPreRestartAttempt(t *testing.T) {
	st, model, src, dst, file := setupModelSyncController(t)
	ref := store.FileRef{ModelID: file.ModelID, StorageID: file.StorageID, NodeID: file.NodeID}
	if err := st.BeginModelSync(ref, src.ID, "before-restart", file.SizeBytes); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.MarkModelSyncWaiting(ref, "before-restart", "busy", messages.ErrorPeerRelayBusy); err != nil || !changed {
		t.Fatalf("wait=%v %v", changed, err)
	}
	file, _ = st.ModelFileByID(file.ID)
	h := &modelSyncHub{online: map[string]bool{"src": true, "dst": true}, called: make(chan struct{}), release: make(chan struct{})}
	c := New(st, h, nil)
	if !c.trySyncModelFromPeer(context.Background(), dst, model, file) {
		t.Fatal("busy restoration not handled")
	}
	select {
	case <-h.called:
	case <-time.After(2 * time.Second):
		t.Fatal("no restored attempt")
	}
	h.mu.Lock()
	req := h.requests[0]
	h.mu.Unlock()
	if req.TransferID == "before-restart" || req.SourceNodeUUID != src.UUID {
		t.Fatalf("restored attempt=%+v", req)
	}
	_ = st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{Key: store.ModelFileKey(file.ID), TransferID: "before-restart", State: proto.MFFailed, Message: "delayed cleanup"})
	got, _ := st.ModelFileByID(file.ID)
	if got.TransferID != req.TransferID || got.State != proto.MFSyncing {
		t.Fatalf("old cleanup corrupted restored task: %+v", got)
	}
	_, _ = c.Transfers().Cancel(context.Background(), model.ID, dst.UUID)
	waitForModelSyncIdle(t, c, store.ModelFileKey(file.ID))
}

func TestPeerRelayBusyRestorationPreservesFirstAutomaticGroupRate(t *testing.T) {
	st, model, src, dst, file := setupModelSyncController(t)
	groups, err := st.SyncGroups()
	if err != nil || len(groups) == 0 {
		t.Fatalf("groups=%v %v", groups, err)
	}
	if _, err := st.UpdateSyncGroup(groups[0].ID, store.SyncGroupSpec{Name: groups[0].Name, RateLimitKiB: 2048}); err != nil {
		t.Fatal(err)
	}
	firstHub := &modelSyncHub{online: map[string]bool{"src": true, "dst": true}, copyErr: messages.PeerRelayBusy(), called: make(chan struct{})}
	firstController := New(st, firstHub, nil)
	ctx, cancel := context.WithCancel(context.Background())
	if !firstController.trySyncModelFromPeer(ctx, dst, model, file) {
		t.Fatal("first automatic attempt not started")
	}
	<-firstHub.called
	deadline := time.Now().Add(time.Second)
	for {
		file, _ = st.ModelFileByID(file.ID)
		if file.TransferErrorCode == messages.ErrorPeerRelayBusy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no waiting row: %+v", file)
		}
		time.Sleep(time.Millisecond)
	}
	cancel() // server shutdown, without operator cancellation of the ledger
	waitForModelSyncIdle(t, firstController, store.ModelFileKey(file.ID))
	if file.RateLimit != 2048 {
		t.Fatalf("first wait lost effective cap: %+v", file)
	}
	nextHub := &modelSyncHub{online: map[string]bool{"src": true, "dst": true}, called: make(chan struct{}), release: make(chan struct{})}
	nextController := New(st, nextHub, nil)
	if !nextController.trySyncModelFromPeer(context.Background(), dst, model, file) {
		t.Fatal("restoration not started")
	}
	<-nextHub.called
	nextHub.mu.Lock()
	req := nextHub.requests[0]
	nextHub.mu.Unlock()
	if req.RateLimitKBs != 2048 || req.SourceNodeUUID != src.UUID || req.TransferID == file.TransferID {
		t.Fatalf("restored cap/source/identity=%+v", req)
	}
	_, _ = nextController.Transfers().Cancel(context.Background(), model.ID, dst.UUID)
	waitForModelSyncIdle(t, nextController, store.ModelFileKey(file.ID))
}

// GWKS-779: a copy restarted after the relay was busy is asked for at the
// relative path too, though the target's report left the row holding its
// absolute one, which the receiver refuses.
func TestARelayBusyRestartAsksForTheRelativePath(t *testing.T) {
	st, model, src, dst, file := setupModelSyncController(t)
	assertRelayBusyRestart(t, st, model, src, dst, file, relModelPath(model))
}

func setupLocalRankSync(t *testing.T) (*store.Store, *store.Model, *store.Node, *store.Node, *store.ModelFile) {
	t.Helper()
	st, _, src, dst, _ := setupModelSyncController(t)
	rank, target := createLocalRankSync(t, st, src, dst)
	return st, rank, src, dst, target
}

func createLocalRankSync(t *testing.T, st *store.Store, src, dst *store.Node) (*store.Model, *store.ModelFile) {
	t.Helper()
	root, file, err := st.RegisterLocalModel(&store.Model{Source: "local", SourceID: "org/split", Revision: "local", Name: "split", WeightBytes: 30},
		store.FileRef{NodeID: src.ID}, "/models/split", 30, false)
	if err != nil {
		t.Fatal(err)
	}
	ranks := []*store.Model{
		{Source: root.Source, SourceID: root.SourceID, Revision: root.Revision, Name: root.Name, ArtifactSubfolder: "rank0", WeightBytes: 20},
		{Source: root.Source, SourceID: root.SourceID, Revision: root.Revision, Name: root.Name, ArtifactSubfolder: "rank1", WeightBytes: 10},
	}
	dep, err := st.InTenant(store.DefaultTenantID).CreateDeploymentFromTemplate(store.SystemAudit(store.AuditSourceSeed, "tests.prepare"),
		&store.Deployment{Name: "split", ServedName: "split", OwnerAccountID: 1}, nil, store.TemplateDeploymentSpec{
			PrimaryModel: ranks[0],
			LocalRanks:   &store.LocalRankPlan{Root: root, Files: []store.ModelFile{*file}, Models: ranks},
			BindSnapshot: func() (string, error) {
				selection := deploy.CatalogSelection{WeightSubfolder: "rank${GPUWORKS_NODE_RANK}"}
				for i, m := range ranks {
					selection.RankWeights = append(selection.RankWeights, deploy.RankWeight{
						Rank: i, Subfolder: m.ArtifactSubfolder, StoreModelID: m.ID, LocalRootID: root.ID, LocalBytes: m.WeightBytes,
					})
				}
				data, err := selection.Encode()
				return string(data), err
			},
		})
	if err != nil {
		t.Fatal(err)
	}
	rank := ranks[1]
	target, err := st.EnsureModelAcquisition(store.FileRef{ModelID: rank.ID, NodeID: dst.ID}, relModelPath(rank), dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	return rank, target
}

func TestLocalRankRelayBusyRestartKeepsTheAllocatedDirectory(t *testing.T) {
	st, rank, src, dst, file := setupLocalRankSync(t)
	if file.Path == relModelPath(rank) {
		t.Fatal("derived rank has no generation-specific directory")
	}
	assertRelayBusyRestart(t, st, rank, src, dst, file, file.Path)
}

func TestLocalRankWithoutPeerDoesNotStartPublicDownload(t *testing.T) {
	st, rank, src, dst, file := setupLocalRankSync(t)
	hub := &modelSyncHub{online: map[string]bool{"dst": true}, called: make(chan struct{}), release: make(chan struct{})}
	c := New(st, hub, nil)
	if handled, err := c.syncModelWithin(context.Background(), dst, rank, file, nil); err != nil || !handled {
		t.Fatalf("no-source sync handled=%v err=%v", handled, err)
	}
	got, err := st.ModelFileByID(file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.State != proto.MFDownloadRequired || got.TransferErrorCode != messages.ErrorPeerNoSource || len(hub.updates) != 0 {
		t.Fatalf("expected missing peer without download, got file=%+v pushes=%d", got, len(hub.updates))
	}
	// A second pass with no source must not reschedule itself via another
	// row update. Once the source is online the normal reconcile may start it.
	c.trySyncModelFromPeer(t.Context(), dst, rank, got)
	if after, err := st.ModelFileByID(file.ID); err != nil || !after.UpdatedAt.Equal(got.UpdatedAt) {
		t.Fatalf("rewrote missing-peer status: %+v, err=%v", after, err)
	}
	hub.online[src.UUID] = true
	c.trySyncModelFromPeer(t.Context(), dst, rank, got)
	select {
	case <-hub.called:
	case <-time.After(2 * time.Second):
		t.Fatal("did not resume automatic sync after source reconnected")
	}
	hub.mu.Lock()
	req := hub.requests[0]
	hub.mu.Unlock()
	if _, err := c.Transfers().Cancel(t.Context(), rank.ID, dst.UUID); err != nil {
		t.Fatal(err)
	}
	waitForModelSyncIdle(t, c, store.ModelFileKey(file.ID))
	if req.SourcePath != "/models/split/rank1" || req.TargetPath != file.Path || req.ExpectedFileBytes != rank.WeightBytes {
		t.Fatalf("wrong rank after recovery: %+v", req)
	}
	canceled, err := st.ModelFileByID(file.ID)
	if err != nil || canceled.TransferErrorCode != messages.ErrorPeerTransferCanceled {
		t.Fatalf("expected explicit cancellation: %+v, err=%v", canceled, err)
	}
	c.trySyncModelFromPeer(t.Context(), dst, rank, canceled)
	if after, err := st.ModelFileByID(file.ID); err != nil || after.TransferErrorCode != messages.ErrorPeerTransferCanceled || hub.requestCount() != 1 {
		t.Fatalf("restarted canceled rank: %+v, err=%v", after, err)
	}
}

func TestLocalRankMissingSourceDoesNotBecomeACache(t *testing.T) {
	st, rank, src, _, _ := setupLocalRankSync(t)
	file, err := st.ModelFileByModelNode(rank.ID, src.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateModelFileStatus(src.ID, proto.ModelFileStatus{
		Key: store.ModelFileKey(file.ID), Acquisition: proto.ModelAcquireRegistered, State: proto.MFAbsent, Path: file.Path,
	}); err != nil {
		t.Fatal(err)
	}
	absent, err := st.ModelFileByID(file.ID)
	if err != nil || absent.State != proto.MFAbsent {
		t.Fatalf("missing source = %+v, err=%v", absent, err)
	}
	hub := &modelSyncHub{online: map[string]bool{"src": true}}
	c := New(st, hub, nil)
	if handled, err := c.syncModelWithin(context.Background(), src, rank, absent, nil); err != nil || !handled {
		t.Fatalf("missing source handled=%v err=%v", handled, err)
	}
	got, err := st.ModelFileByID(file.ID)
	if err != nil || got.State != proto.MFAbsent || got.Path != file.Path || got.Acquisition != proto.ModelAcquireRegistered || len(hub.updates) != 0 {
		t.Fatalf("missing source repurposed: %+v pushes=%d err=%v", got, len(hub.updates), err)
	}
}

func TestLocalRankIndependentlyRegisteredKeepsOrdinaryPeerPaths(t *testing.T) {
	st, _, src, _, _ := setupModelSyncController(t)
	model, _, err := st.RegisterLocalModel(&store.Model{Source: "local", SourceID: "org/split", Revision: "local", Name: "split", ArtifactSubfolder: "rank0"},
		store.FileRef{NodeID: src.ID}, "/models/split/rank0", 10, false)
	if err != nil {
		t.Fatal(err)
	}
	for existing, want := range map[string]string{"custom/rank0": "custom/rank0", "/models/split/rank0": relModelPath(model)} {
		got, err := modelCopyPolicy(st, model, existing)
		if err != nil || got.peerOnly || got.path != want {
			t.Fatalf("policy for %q = %+v, err=%v, want path %q", existing, got, err, want)
		}
	}
}

func assertRelayBusyRestart(t *testing.T, st *store.Store, model *store.Model, src, dst *store.Node, file *store.ModelFile, rel string) {
	t.Helper()
	ref := store.FileRef{ModelID: file.ModelID, StorageID: file.StorageID, NodeID: file.NodeID}
	if err := st.BeginModelSync(ref, src.ID, "before-busy", file.SizeBytes); err != nil {
		t.Fatal(err)
	}
	key := store.ModelFileKey(file.ID)
	if err := st.UpdateModelFileStatus(dst.ID, proto.ModelFileStatus{Key: key, State: proto.MFSyncing, TransferID: "before-busy", Path: "/var/lib/gpuworks/models/" + rel, Acquisition: proto.ModelAcquirePeer}); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.MarkModelSyncWaiting(ref, "before-busy", "busy", messages.ErrorPeerRelayBusy); err != nil || !changed {
		t.Fatalf("wait=%v %v", changed, err)
	}
	file, err := st.ModelFileByID(file.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(file.Path) || file.TransferErrorCode != messages.ErrorPeerRelayBusy {
		t.Fatalf("row before the restart = %+v, want the absolute path waiting on the relay", file)
	}
	h := &probingHub{modelSyncHub: &modelSyncHub{online: map[string]bool{"src": true, "dst": true}, called: make(chan struct{}), release: make(chan struct{})}}
	c := New(st, h, nil)
	if err := c.Transfers().Probe(context.Background(), model.ID, dst.UUID, src.UUID); err != nil {
		t.Fatal(err)
	}
	if len(h.probed) != 1 || h.probed[0].TargetPath != rel {
		t.Fatalf("probe = %+v, want target path %q", h.probed, rel)
	}
	if !c.trySyncModelFromPeer(t.Context(), dst, model, file) {
		t.Fatal("busy restart not handled")
	}
	select {
	case <-h.called:
	case <-time.After(2 * time.Second):
		t.Fatal("no restarted attempt")
	}
	h.mu.Lock()
	req := h.requests[0]
	h.mu.Unlock()
	_, _ = c.Transfers().Cancel(context.Background(), model.ID, dst.UUID)
	waitForModelSyncIdle(t, c, key)
	if req.TransferID == "before-busy" || req.TargetPath != rel {
		t.Fatalf("restarted attempt = %+v, want a new id at %q", req, rel)
	}
}

// A source session can disappear after the agent has started receiving
// (modelsync_failure_code_test.go). Only derived ranks have no operator
// entry point for restarting the copy.
func TestLocalRankRetriesLostSessionAfterCooldown(t *testing.T) {
	st, rank, src, dst, file := setupLocalRankSync(t)
	attempts := make(chan proto.ModelSyncCopyRequest, 2)
	hub := &modelSyncHub{online: map[string]bool{src.UUID: true, dst.UUID: true}}
	hub.copyFn = func(ctx context.Context, req proto.ModelSyncCopyRequest) (proto.ModelSyncCopyResult, error) {
		attempts <- req
		if hub.requestCount() == 1 {
			return proto.ModelSyncCopyResult{}, messages.PeerSourceDisconnected(context.Canceled)
		}
		<-ctx.Done()
		return proto.ModelSyncCopyResult{}, ctx.Err()
	}
	c := New(st, hub, nil)
	start := time.Now()
	c.now = func() time.Time { return start }
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	try := func(row *store.ModelFile) {
		t.Helper()
		if handled, err := c.syncModelWithin(ctx, dst, rank, row, nil); !handled || err != nil {
			t.Fatalf("sync handled=%t err=%v", handled, err)
		}
	}
	next := func() proto.ModelSyncCopyRequest {
		t.Helper()
		select {
		case req := <-attempts:
			return req
		case <-time.After(2 * time.Second):
			t.Fatal("rank copy did not start")
			return proto.ModelSyncCopyRequest{}
		}
	}
	try(file)
	first := next()
	waitForModelSyncIdle(t, c, store.ModelFileKey(file.ID))
	failed, err := st.ModelFileByID(file.ID)
	if err != nil || failed.State != proto.MFDownloadRequired || failed.TransferErrorCode != messages.ErrorPeerSourceDisconnected || failed.TransferSourceNodeID != src.ID {
		t.Fatalf("lost session not recorded: %+v %v", failed, err)
	}
	try(failed)
	if current, err := st.ModelFileByID(file.ID); err != nil || current.State != proto.MFDownloadRequired || current.TransferID != first.TransferID {
		t.Fatalf("retried cooling peer: %+v %v", current, err)
	}
	// Re-creating the deployment keeps the original retry deadline, even
	// when the stored row outlives the deployment that started its copy.
	if err := st.DeleteDeployment(file.DownloadDeploymentID); err != nil {
		t.Fatal(err)
	}
	sameRank, pending := createLocalRankSync(t, st, src, dst)
	if sameRank.ID != rank.ID || pending.ID != file.ID {
		t.Fatal("deployment did not reuse the registered shard and pending row")
	}
	c.now = func() time.Time { return start.Add(59 * time.Second) }
	try(pending)
	if row, err := st.ModelFileByID(file.ID); err != nil || row.TransferID != first.TransferID {
		t.Fatalf("re-creation bypassed backoff: %+v %v", row, err)
	}
	c.now = func() time.Time { return start.Add(time.Minute) }
	hub.online[src.UUID] = false
	try(pending)
	if hub.requestCount() != 1 {
		t.Fatal("an offline holder was retried")
	}
	hub.online[src.UUID] = true
	try(pending)
	second := next()
	cancel()
	waitForModelSyncIdle(t, c, store.ModelFileKey(file.ID))
	if second.TransferID == first.TransferID || second.SourcePath != first.SourcePath || second.TargetPath != first.TargetPath || second.TargetPath != file.Path || len(hub.updates) != 0 {
		t.Fatalf("unexpected retry: %+v -> %+v", first, second)
	}
}

func TestLocalRankRetryErrorCodes(t *testing.T) {
	// The target's own verdict does not hold the pair back; an ordinary copy
	// keeps its wait.
	for _, code := range []string{proto.ErrorPeerTargetDiskFull, proto.ErrorPeerCopyInvalid} {
		if d := (copyPolicy{peerOnly: true}).retryDelay(code); d != 0 {
			t.Errorf("a shard waits %s after %s", d, code)
		}
		if d := (copyPolicy{}).retryDelay(code); d != peerCooldown {
			t.Errorf("an ordinary copy waits %s after %s", d, code)
		}
	}
	retry := func(code string) bool {
		return copyPolicy{peerOnly: true}.retries(&store.ModelFile{State: proto.MFDownloadRequired, Acquisition: proto.ModelAcquirePeer, TransferErrorCode: code})
	}
	for _, code := range []string{messages.ErrorPeerTransferInterrupted, messages.ErrorPeerDirectConnectFailed, proto.ErrorPeerReceiveInterrupted, messages.ErrorNodeOffline, messages.ErrorPeerTransferFailed, messages.ErrorPeerTargetUnconfirmed, proto.ErrorPeerTargetStorageUnavailable, proto.ErrorPeerSourceReadFailed} {
		if !retry(code) {
			t.Errorf("cannot retry %s", code)
		}
	}
	for _, code := range []string{"", messages.ErrorPeerTransferCanceled, proto.ErrorPeerTargetDiskFull, proto.ErrorPeerCopyInvalid, proto.ErrorPeerArchiveTooLarge} {
		if retry(code) {
			t.Errorf("unexpected retry of %s", code)
		}
	}
}
