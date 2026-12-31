package imagetransfer

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func twoNodes() *fakeStore {
	return &fakeStore{nodes: map[string]Node{"node-a": {ID: 1, UUID: "node-a"}, "node-b": {ID: 2, UUID: "node-b"}},
		images: map[uint]Image{}, rows: map[[2]uint]*ImageNode{}}
}

// volumeNodes answers a volume's copy as two agents do.
type volumeNodes struct {
	receive, send error
	sent          proto.ComputeContainerVolumeSendResult
	status        func(asked int32) proto.ComputeContainerVolumeCopyStatus
	hang          bool // the source never answers
	asked         atomic.Int32
	t             *testing.T
}

func (n *volumeNodes) call(ctx context.Context, node, method string, params any) (json.RawMessage, error) {
	switch p := params.(type) {
	case proto.ComputeContainerVolumeReceiveParams:
		if node != "node-b" || p.BindIP != "10.0.0.2" || p.Volume.Rel != "to" || p.Token == "" || p.TransferID == "" {
			n.t.Errorf("%s receives %+v", node, p)
		}
		raw, _ := json.Marshal(proto.ComputeContainerVolumeReceiveResult{Endpoints: []string{"10.0.0.2:7"}, Fingerprint: "f"})
		return raw, n.receive
	case proto.ComputeContainerVolumeSendParams:
		if node != "node-a" || p.SourceIP != "10.0.0.1" || p.Volume.Rel != "from" || len(p.Endpoints) != 1 || p.Fingerprint != "f" || p.Token == "" || p.AllowRelay {
			n.t.Errorf("%s sends %+v", node, p)
		}
		if n.hang {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		raw, _ := json.Marshal(n.sent)
		return raw, n.send
	case proto.ComputeContainerVolumeCopyParams:
		if node != "node-b" {
			n.t.Errorf("%s is asked how far it is", node)
		}
		return json.Marshal(n.status(n.asked.Add(1)))
	}
	return nil, errors.New("unexpected method " + method)
}

func TestAVolumeIsCopiedOnceTheTargetHasWhatWasSent(t *testing.T) {
	type status = proto.ComputeContainerVolumeCopyStatus
	always := func(s status) func(int32) status { return func(int32) status { return s } }
	running, done, failed := proto.ComputeContainerVolumeCopyRunning, proto.ComputeContainerVolumeCopyDone, proto.ComputeContainerVolumeCopyFailed
	all := proto.ComputeContainerVolumeSendResult{Entries: 3, Bytes: 90}
	for name, c := range map[string]struct {
		nodes *volumeNodes
		err   string // "" when it was copied
	}{
		"copied": {&volumeNodes{sent: all, status: func(asked int32) status {
			if asked < 3 {
				return status{State: running, Bytes: int64(asked) * 30}
			}
			return status{State: done, Entries: 3, Bytes: 90}
		}}, ""},
		"the target cannot listen": {&volumeNodes{receive: errors.New("the volume is in use")}, "the volume is in use"},
		"the target's disk is full": {&volumeNodes{send: errors.New("connection reset"), status: always(status{State: failed, Message: "no space left"})},
			"no space left"},
		"the source cannot read":              {&volumeNodes{send: errors.New("permission denied"), status: always(status{State: running})}, "permission denied"},
		"the target has less":                 {&volumeNodes{sent: all, status: always(status{State: done, Entries: 2, Bytes: 60})}, "2 files of 60 bytes"},
		"the target forgot it":                {&volumeNodes{sent: all, status: always(status{State: proto.ComputeContainerVolumeCopyUnknown})}, "did not finish"},
		"neither can be reached by the other": {&volumeNodes{sent: proto.ComputeContainerVolumeSendResult{DirectDialError: "timeout"}, status: always(status{State: running})}, "timeout"},
		"nothing arrives":                     {&volumeNodes{hang: true, status: always(status{State: running, Bytes: 30})}, "no progress"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				st, tr := twoNodes(), &fakeTransport{}
				c.nodes.t = t
				tr.callFn = c.nodes.call
				var progress int64
				err := New(st, tr, nil).CopyVolume(context.Background(), "node-a", "node-b",
					proto.ComputeContainerMount{Rel: "from"}, proto.ComputeContainerMount{Rel: "to"}, func(bytes int64) { progress = bytes })
				if c.err == "" {
					if err != nil || progress != 60 {
						t.Errorf("%v, %d bytes told", err, progress)
					}
				} else if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Errorf("%v, want %q", err, c.err)
				}
			})
		})
	}
}

func TestAnImageCopyIsFollowedToItsEnd(t *testing.T) {
	for _, end := range []string{ImageStatePresent, ImageStateFailed} {
		synctest.Test(t, func(t *testing.T) {
			st, tr := twoNodes(), &fakeTransport{}
			st.images[7] = Image{ID: 7, ImageRef: "saved"}
			row := func(state string, bytes int64) {
				st.mu.Lock()
				defer st.mu.Unlock()
				st.rows[[2]uint{7, 2}] = &ImageNode{ImageID: 7, NodeID: 2, SourceNodeID: 1, State: state, TransferredBytes: bytes, Message: "the disk is full", Source: "peer", TransferID: "t"}
			}
			svc := New(st, tr, nil)
			tr.online = map[string]bool{"node-a": true, "node-b": true}
			svc.syncOwners = map[string]context.CancelFunc{"t": func() {}}
			row(ImageStateSyncing, 40)
			time.AfterFunc(5*time.Second, func() { row(end, 50) })
			var progress int64
			err := svc.CopyImage(t.Context(), 7, "node-a", "node-b", func(bytes int64) { progress = bytes })
			if progress != 40 || (err == nil) != (end == ImageStatePresent) {
				t.Errorf("%s: %v, %d bytes told", end, err, progress)
			}
			time.Sleep(time.Hour) // for the watch of the ledger row to see that it ended
		})
	}
}
