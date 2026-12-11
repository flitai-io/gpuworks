package conn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
)

const gatewayTestApp = "app-0123456789ab"

// fakeApps records what the connection hands the node's app instances.
type fakeApps struct {
	mu      sync.Mutex
	caps    []string
	syncs   []appSync
	updates [][]string // the IDs of each update: bodies, then removals prefixed "-"
	logs    []string
	open    func(ctx context.Context, appID string) (net.Conn, error)
	binds   int
	unbinds int
}

type appSync struct {
	ids     []string
	cleanup bool
}

func (a *fakeApps) Capabilities() []string { return a.caps }

func (a *fakeApps) ApplySync(_ context.Context, specs []proto.AppDesiredState, orphanCleanup bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := appSync{cleanup: orphanCleanup}
	for _, spec := range specs {
		s.ids = append(s.ids, spec.ID)
	}
	a.syncs = append(a.syncs, s)
}

func (a *fakeApps) ApplyUpdate(specs []proto.AppDesiredState, removed []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	for _, spec := range specs {
		ids = append(ids, spec.ID)
	}
	for _, id := range removed {
		ids = append(ids, "-"+id)
	}
	a.updates = append(a.updates, ids)
}

func (a *fakeApps) BindGateway(open func(ctx context.Context, appID string) (net.Conn, error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.open = open
	if open != nil {
		a.binds++
	} else {
		a.unbinds++
	}
}

func (a *fakeApps) opener() func(ctx context.Context, appID string) (net.Conn, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.open
}

func (a *fakeApps) StreamLogs(_ context.Context, id string, _ bool, w io.Writer) error {
	a.mu.Lock()
	a.logs = append(a.logs, id)
	a.mu.Unlock()
	_, err := io.WriteString(w, "app-log:"+id)
	return err
}

func (a *fakeApps) StreamLogsAnswered(_ context.Context, id string, _ bool, w io.Writer) error {
	_, err := io.WriteString(w, `{"code":"APP_JOB_LOGS_NONE"}`+"\n")
	return err
}

// namedRuntimeHandlers reports a runtime of the test's choosing.
type namedRuntimeHandlers struct {
	streamTestHandlers
	runtime string
}

func (h *namedRuntimeHandlers) RuntimeDriverName() string { return h.runtime }

// yamuxPair is a real yamux client (the agent side) and server (the hub
// side) over an in-memory connection.
func yamuxPair(t *testing.T, lane string) (client, server *yamux.Session) {
	t.Helper()
	a, b := net.Pipe()
	var err error
	client, err = yamux.Client(a, laneYamuxConfig(lane, io.Discard), nil)
	if err != nil {
		t.Fatal(err)
	}
	server, err = yamux.Server(b, laneYamuxConfig(lane, io.Discard), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	return client, server
}

// serveGatewayEcho answers one gateway stream like an HTTP server that reads
// the whole request, then writes its response and closes.
func serveGatewayEcho(stream *yamux.Stream) {
	defer stream.Close()
	body, err := io.ReadAll(stream) // until the agent half-closes
	if err != nil {
		return
	}
	_, _ = stream.Write(append([]byte("echo:"), body...))
}

// acceptGateway is the hub's side of one gateway stream on sess.
func acceptGateway(sess *yamux.Session) <-chan proto.StreamHeader {
	got := make(chan proto.StreamHeader, 1)
	go func() {
		stream, err := sess.AcceptStream()
		if err != nil {
			return
		}
		hdr, err := readStreamHeader(stream)
		if err != nil {
			_ = stream.Close()
			return
		}
		got <- hdr
		serveGatewayEcho(stream)
	}()
	return got
}

// gatewayConn is a connection that expects a data lane or runs single-lane.
func gatewayConn(dataLane bool) *Conn {
	c := New(Credentials{DataLane: dataLane}, nil, nil, capabilityProber{}, slog.Default())
	c.tel.begin(dataLane)
	return c
}

// roundTrip sends a request, half-closes and reads the whole response: the
// request finishing must not end the stream before the answer.
func roundTrip(t *testing.T, stream net.Conn, request string) string {
	t.Helper()
	if _, err := stream.Write([]byte(request)); err != nil {
		t.Fatal(err)
	}
	half, ok := stream.(interface{ CloseWrite() error })
	if !ok {
		t.Fatalf("gateway stream %T cannot half-close", stream)
	}
	if err := half.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	response, err := io.ReadAll(stream)
	if err != nil {
		t.Fatal(err)
	}
	return string(response)
}

func TestGatewayStreamSingleLaneUsesTheOneSession(t *testing.T) {
	c := gatewayConn(false)
	client, server := yamuxPair(t, proto.LaneData)
	c.ysess = client
	headers := acceptGateway(server)
	stream, err := c.openGatewayStream(t.Context(), gatewayTestApp)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if got := roundTrip(t, stream, "GET /v1/models"); got != "echo:GET /v1/models" {
		t.Fatalf("response = %q", got)
	}
	if hdr := <-headers; hdr.Kind != proto.StreamGateway || hdr.Ref != gatewayTestApp {
		t.Fatalf("header = %+v", hdr)
	}
}

func TestGatewayStreamUsesTheAttachedDataLaneNotCtrl(t *testing.T) {
	c := gatewayConn(true)
	ctrlClient, ctrlServer := yamuxPair(t, proto.LaneCtrl)
	dataClient, dataServer := yamuxPair(t, proto.LaneData)
	c.ysess = ctrlClient
	c.setDataSess(dataClient, "")
	ctrlHeaders := acceptGateway(ctrlServer)
	dataHeaders := acceptGateway(dataServer)
	stream, err := c.openGatewayStream(t.Context(), gatewayTestApp)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if got := roundTrip(t, stream, "body"); got != "echo:body" {
		t.Fatalf("response = %q", got)
	}
	if hdr := <-dataHeaders; hdr.Kind != proto.StreamGateway || hdr.Ref != gatewayTestApp {
		t.Fatalf("data lane header = %+v", hdr)
	}
	select {
	case hdr := <-ctrlHeaders:
		t.Fatalf("gateway stream rode ctrl: %+v", hdr)
	default:
	}
}

// A connection whose data lane is not attached yet (or dropped) waits for it
// and then uses it; it never takes ctrl.
func TestGatewayStreamWaitsForTheDataLane(t *testing.T) {
	c := gatewayConn(true)
	ctrlClient, ctrlServer := yamuxPair(t, proto.LaneCtrl)
	c.ysess = ctrlClient
	ctrlHeaders := acceptGateway(ctrlServer)
	dataClient, dataServer := yamuxPair(t, proto.LaneData)
	dataHeaders := acceptGateway(dataServer)
	go func() {
		time.Sleep(80 * time.Millisecond)
		c.setDataSess(dataClient, "")
	}()
	stream, err := c.openGatewayStream(t.Context(), gatewayTestApp)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if got := roundTrip(t, stream, "x"); got != "echo:x" {
		t.Fatalf("response = %q", got)
	}
	<-dataHeaders
	select {
	case hdr := <-ctrlHeaders:
		t.Fatalf("gateway stream rode ctrl: %+v", hdr)
	default:
	}
}

func TestGatewayStreamGivesUpOnADetachedDataLane(t *testing.T) {
	old := gatewayReattachWait
	gatewayReattachWait = 100 * time.Millisecond
	t.Cleanup(func() { gatewayReattachWait = old })
	c := gatewayConn(true)
	ctrlClient, ctrlServer := yamuxPair(t, proto.LaneCtrl)
	c.ysess = ctrlClient
	ctrlHeaders := acceptGateway(ctrlServer)
	// A lane that attached once and died: the session is closed but still
	// recorded, as between the drop and its serving loop noticing.
	dataClient, _ := yamuxPair(t, proto.LaneData)
	c.setDataSess(dataClient, "")
	_ = dataClient.Close()
	started := time.Now()
	_, err := c.openGatewayStream(t.Context(), gatewayTestApp)
	if !errors.Is(err, ErrDataLaneUnavailable) {
		t.Fatalf("err = %v, want ErrDataLaneUnavailable", err)
	}
	if waited := time.Since(started); waited < 100*time.Millisecond {
		t.Fatalf("gave up after %s without waiting for a reattach", waited)
	}
	select {
	case hdr := <-ctrlHeaders:
		t.Fatalf("a detached data lane fell back to ctrl: %+v", hdr)
	case <-time.After(30 * time.Millisecond):
	}
}

// The data lane dies while an app connection is open: the stream ends
// instead of hanging.
func TestGatewayStreamEndsWhenTheDataLaneDies(t *testing.T) {
	c := gatewayConn(true)
	c.ysess, _ = yamuxPair(t, proto.LaneCtrl)
	dataClient, dataServer := yamuxPair(t, proto.LaneData)
	c.setDataSess(dataClient, "")
	accepted := make(chan struct{})
	go func() {
		stream, err := dataServer.AcceptStream()
		if err == nil {
			_, _ = readStreamHeader(stream)
			close(accepted)
		}
	}()
	stream, err := c.openGatewayStream(t.Context(), gatewayTestApp)
	if err != nil {
		t.Fatal(err)
	}
	<-accepted
	_ = dataServer.Close()
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(stream)
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end when the data lane died")
	}
}

func TestGatewayStreamCancelledWhileWaiting(t *testing.T) {
	c := gatewayConn(true)
	c.ysess, _ = yamuxPair(t, proto.LaneCtrl)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	if _, err := c.openGatewayStream(ctx, gatewayTestApp); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestGatewayStreamWithoutASession(t *testing.T) {
	if _, err := gatewayConn(false).openGatewayStream(t.Context(), gatewayTestApp); err == nil {
		t.Fatal("a connection without a session opened a stream")
	}
	c := gatewayConn(false)
	client, _ := yamuxPair(t, proto.LaneData)
	c.ysess = client
	_ = client.Close()
	if _, err := c.openGatewayStream(t.Context(), gatewayTestApp); err == nil {
		t.Fatal("opened a stream on a closed session")
	}
}

// A session that refuses a stream is told apart from a header that could not
// be written (the sign of a dead lane, which is then dropped).
func TestGatewayStreamFailuresAreToldApart(t *testing.T) {
	client, _ := yamuxPair(t, proto.LaneData)
	_ = client.Close()
	_, err := openStreamWithHeader(t.Context(), client, proto.StreamHeader{Kind: proto.StreamGateway})
	var headerErr *headerWriteError
	if err == nil || errors.As(err, &headerErr) {
		t.Fatalf("open on a closed session = %v", err)
	}
	wrapped := &headerWriteError{err: io.ErrClosedPipe}
	if !errors.Is(wrapped, io.ErrClosedPipe) || wrapped.Error() != "write stream header: io: read/write on closed pipe" {
		t.Fatalf("header error = %q", wrapped.Error())
	}
}

// The hello carries the app capabilities the runtime can back.
func TestHelloAdvertisesTheAppCapabilitiesTheRuntimeBacks(t *testing.T) {
	both := []string{proto.CapApps, proto.CapAppsSandbox}
	hello := func(runtime string, apps Apps) []string {
		t.Helper()
		s := &laneTestServer{sessionID: "sess-1"}
		_, stop := runAgainstWith(t, s, false, func(c *Conn) {
			c.handlers = &namedRuntimeHandlers{runtime: runtime}
			if apps != nil {
				c.WithApps(apps)
			}
		})
		defer stop()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s.mu.Lock()
			if len(s.agentHellos) > 0 {
				caps := s.agentHellos[0].Caps
				s.mu.Unlock()
				return caps
			}
			s.mu.Unlock()
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("no hello reached the server")
		return nil
	}
	if got := hello("docker", &fakeApps{caps: both}); !slices.Contains(got, proto.CapApps) || !slices.Contains(got, proto.CapAppsSandbox) {
		t.Fatalf("docker caps = %v", got)
	}
	if got := hello("nerdctl", &fakeApps{caps: both}); !slices.Contains(got, proto.CapApps) || slices.Contains(got, proto.CapAppsSandbox) {
		t.Fatalf("nerdctl caps = %v", got)
	}
	if got := hello(proto.RuntimeDriverHost, &fakeApps{caps: both}); slices.Contains(got, proto.CapApps) || slices.Contains(got, proto.CapAppsSandbox) {
		t.Fatalf("host runtime advertised apps: %v", got)
	}
	if got := hello("docker", nil); slices.Contains(got, proto.CapApps) {
		t.Fatalf("a node without apps advertised them: %v", got)
	}
}

func TestValidatedAppCapsFollowTheRuntime(t *testing.T) {
	both := []string{proto.CapApps, proto.CapAppsSandbox}
	for _, tc := range []struct {
		runtime string
		want    []string
	}{
		{"docker", both},
		{" Docker ", both},
		{"nerdctl", []string{proto.CapApps}},
		{"udocker", []string{proto.CapApps}},
		{"kube", []string{proto.CapApps}},
		{proto.RuntimeDriverHost, nil},
		{"", nil},
	} {
		if got := validatedAppCaps(tc.runtime, append(slices.Clone(both), "unknown")); !slices.Equal(got, tc.want) {
			t.Errorf("runtime %q: caps = %v, want %v", tc.runtime, got, tc.want)
		}
	}
	if got := validatedAppCaps("docker", []string{proto.CapApps}); !slices.Equal(got, []string{proto.CapApps}) {
		t.Errorf("an agent without a sandbox gained one: %v", got)
	}
}

// The app part of every desired state reaches the apps; the rest of the
// node still gets its own.
func TestDesiredStateReachesTheApps(t *testing.T) {
	handlers := &inboundHandlers{}
	apps := &fakeApps{}
	c := (&Conn{handlers: handlers, log: slog.Default(), ctrl: &nopRWC{}}).WithApps(apps)
	envelope := func(typ string, d any) proto.Envelope {
		raw, _ := json.Marshal(d)
		return proto.Envelope{T: typ, D: raw}
	}
	c.handleInbound(envelope(proto.TStateSync, proto.DesiredState{Apps: []proto.AppDesiredState{{ID: gatewayTestApp}}, OrphanCleanup: true}))
	c.handleInbound(envelope(proto.TStateSync, proto.DesiredState{}))
	c.handleInbound(envelope(proto.TStateUpdate, proto.StateUpdate{Apps: []proto.AppDesiredState{{ID: gatewayTestApp}}, RemovedApps: []string{"app-ba9876543210"}}))
	c.handleInbound(envelope(proto.TStateUpdate, proto.StateUpdate{}))

	apps.mu.Lock()
	defer apps.mu.Unlock()
	wantSyncs := []appSync{{ids: []string{gatewayTestApp}, cleanup: true}, {}}
	if len(apps.syncs) != 2 || !slices.Equal(apps.syncs[0].ids, wantSyncs[0].ids) || !apps.syncs[0].cleanup ||
		len(apps.syncs[1].ids) != 0 || apps.syncs[1].cleanup {
		t.Fatalf("syncs = %+v", apps.syncs)
	}
	// A full sync without apps still reaches them: it removes what they hold.
	if len(apps.updates) != 1 || !slices.Equal(apps.updates[0], []string{gatewayTestApp, "-app-ba9876543210"}) {
		t.Fatalf("updates = %v (an update without apps must not reach them)", apps.updates)
	}
	handlers.mu.Lock()
	defer handlers.mu.Unlock()
	if handlers.states != 2 || handlers.updates != 2 {
		t.Fatalf("the node got %d syncs and %d updates", handlers.states, handlers.updates)
	}
}

// A logtail of an app instance reads its app container; any other ref is the
// node's. A stream that asks for an answer first gets the apps' answered
// logs; one that does not, the logs alone.
func TestLogtailOfAnAppInstanceReadsTheApp(t *testing.T) {
	client, server := yamuxPair(t, proto.LaneData)
	handlers := &streamTestHandlers{}
	apps := &fakeApps{}
	c := (&Conn{handlers: handlers, log: slog.Default()}).WithApps(apps)
	go func() {
		for {
			stream, err := client.AcceptStream()
			if err != nil {
				return
			}
			go c.handleStream(context.Background(), stream)
		}
	}()
	read := func(ref string, answer ...bool) string {
		t.Helper()
		stream, err := server.OpenStream(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		hdr, _ := json.Marshal(proto.StreamHeader{Kind: proto.StreamLogtail, Ref: ref, LogAnswer: len(answer) > 0 && answer[0]})
		if _, err := stream.Write(append(hdr, '\n')); err != nil {
			t.Fatal(err)
		}
		_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
		body, _ := io.ReadAll(stream)
		return string(body)
	}
	if got := read(gatewayTestApp); got != "app-log:"+gatewayTestApp {
		t.Fatalf("app logs = %q", got)
	}
	if got := read("jobrun-0123456789ab", true); got != `{"code":"APP_JOB_LOGS_NONE"}`+"\n" {
		t.Fatalf("answered job logs = %q", got)
	}
	if got := read("jobrun-0123456789ab"); got != "app-log:jobrun-0123456789ab" {
		t.Fatalf("job logs = %q", got)
	}
	if got := read("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"); got != "log:aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee" {
		t.Fatalf("instance logs = %q", got)
	}
}

// End to end against a server that speaks the real protocol: the apps get a
// gateway opener while the connection lasts, a gateway stream rides the data
// lane with the instance's ID, and the opener is taken back when the
// connection ends.
func TestGatewayStreamsRideTheLiveDataLane(t *testing.T) {
	headers := make(chan proto.StreamHeader, 1)
	s := &laneTestServer{sessionID: "sess-1", gateway: func(hdr proto.StreamHeader, stream *yamux.Stream) {
		headers <- hdr
		serveGatewayEcho(stream)
	}}
	apps := &fakeApps{caps: []string{proto.CapApps}}
	_, stop := runAgainstWith(t, s, true, func(c *Conn) {
		c.handlers = &namedRuntimeHandlers{runtime: "docker"}
		c.WithApps(apps)
	})
	deadline := time.Now().Add(5 * time.Second)
	for apps.opener() == nil {
		if time.Now().After(deadline) {
			t.Fatal("the apps were never given a gateway opener")
		}
		time.Sleep(10 * time.Millisecond)
	}
	stream, err := apps.opener()(t.Context(), gatewayTestApp)
	if err != nil {
		t.Fatal(err)
	}
	if got := roundTrip(t, stream, "GET /v1/models"); got != "echo:GET /v1/models" {
		t.Fatalf("response = %q", got)
	}
	_ = stream.Close()
	if hdr := <-headers; hdr.Kind != proto.StreamGateway || hdr.Ref != gatewayTestApp {
		t.Fatalf("header = %+v", hdr)
	}
	s.mu.Lock()
	ctrl := slices.Clone(s.ctrlKinds)
	s.mu.Unlock()
	if slices.Contains(ctrl, proto.StreamGateway) {
		t.Fatalf("ctrl carried gateway traffic: %v", ctrl)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	apps.mu.Lock()
	defer apps.mu.Unlock()
	if apps.open != nil || apps.binds != 1 || apps.unbinds != 1 {
		t.Fatalf("after the connection: opener bound=%v binds=%d unbinds=%d", apps.open != nil, apps.binds, apps.unbinds)
	}
}
