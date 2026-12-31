package conn

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"testing"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
)

type fakeComputeContainers struct {
	ComputeContainers
	dial  func(id string, port int) (net.Conn, proto.ComputeContainerTunnelReply)
	calls []string
}

func (f *fakeComputeContainers) DialTunnel(_ context.Context, id string, port int) (net.Conn, proto.ComputeContainerTunnelReply) {
	return f.dial(id, port)
}

func (f *fakeComputeContainers) ApplySync(context.Context, []proto.ComputeContainer, *proto.ComputeContainerNetwork) {
	f.calls = append(f.calls, "sync")
}

func (f *fakeComputeContainers) ApplyUpdate(context.Context, []proto.ComputeContainer, *proto.ComputeContainerNetwork) {
	f.calls = append(f.calls, "update")
}

func (f *fakeComputeContainers) TerminalSession(_ context.Context, ref string) ([]string, func(context.Context) error, error) {
	return []string{"compute-container-shell", ref}, nil, nil
}

// tunnel runs handleComputeContainerTunnel over a yamux pair and returns the
// server's end and the reply line.
func tunnel(t *testing.T, c *Conn) (*yamux.Stream, *bufio.Reader, proto.ComputeContainerTunnelReply) {
	t.Helper()
	left, right := net.Pipe()
	client, err := yamux.Client(left, yamux.DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	server, err := yamux.Server(right, yamux.DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
	peer, err := server.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		accepted, err := client.AcceptStream()
		if err == nil {
			c.handleComputeContainerTunnel(context.Background(), proto.StreamHeader{Ref: "cc-0123456789ab", Port: 22}, accepted)
		}
	}()
	// A yamux stream is announced by its first frame.
	if _, err := peer.Write(nil); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(peer)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var reply proto.ComputeContainerTunnelReply
	if err := json.Unmarshal(line, &reply); err != nil {
		t.Fatal(err)
	}
	return peer, reader, reply
}

func TestAComputeContainerTunnelCopiesBothWaysAndHalfCloses(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		server, err := listener.Accept()
		if err != nil {
			return
		}
		defer server.Close()
		// Answers only once the client has finished sending.
		request, _ := io.ReadAll(server)
		_, _ = server.Write(append([]byte("got "), request...))
	}()
	f := &fakeComputeContainers{dial: func(id string, port int) (net.Conn, proto.ComputeContainerTunnelReply) {
		if id != "cc-0123456789ab" || port != 22 {
			t.Errorf("dialled %s:%d", id, port)
		}
		inner, err := net.Dial("tcp", listener.Addr().String())
		if err != nil {
			t.Error(err)
		}
		return inner, proto.ComputeContainerTunnelReply{}
	}}
	peer, reader, reply := tunnel(t, (&Conn{log: slog.New(slog.DiscardHandler)}).WithComputeContainers(f))
	if reply.Code != "" {
		t.Fatalf("reply = %+v", reply)
	}
	if _, err := peer.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := peer.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	if err != nil || string(got) != "got hello" {
		t.Fatalf("read %q, %v", got, err)
	}
}

func TestARefusedComputeContainerTunnelSaysWhyAndCloses(t *testing.T) {
	refused := &fakeComputeContainers{dial: func(string, int) (net.Conn, proto.ComputeContainerTunnelReply) {
		return nil, proto.ComputeContainerTunnelReply{Code: proto.ErrorComputeContainerPortRefused}
	}}
	for code, c := range map[string]*Conn{
		proto.ErrorComputeContainerPortRefused: (&Conn{}).WithComputeContainers(refused),
		proto.ErrorComputeContainerNotRunning:  {},
	} {
		_, reader, reply := tunnel(t, c)
		if reply.Code != code {
			t.Fatalf("reply = %+v, want %s", reply, code)
		}
		if _, err := reader.ReadByte(); err != io.EOF {
			t.Fatalf("after a refusal: %v", err)
		}
	}
}

// A compute container's ref never reaches the handlers, which would open any
// container by that name.
func TestAComputeContainerRefIsServedByTheComputeContainersOnly(t *testing.T) {
	handlers := &ownedTerminalHandlers{}
	c := &Conn{handlers: handlers}
	for _, ref := range []string{"cc-0123456789ab", "gwcc-cc-0123456789ab", "gwcc-anything"} {
		if _, _, err := c.containerTerminal(t.Context(), ref); err == nil || handlers.fallback {
			t.Fatalf("%s without compute containers: %v", ref, err)
		}
	}
	c.WithComputeContainers(&fakeComputeContainers{})
	argv, _, err := c.containerTerminal(t.Context(), "cc-0123456789ab")
	if err != nil || argv[0] != "compute-container-shell" || handlers.fallback {
		t.Fatalf("argv = %v, %v", argv, err)
	}
}

func TestStateReachesTheComputeContainers(t *testing.T) {
	f := &fakeComputeContainers{}
	c := (&Conn{}).WithComputeContainers(f)
	c.syncComputeContainers(t.Context(), proto.DesiredState{})
	c.updateComputeContainers(t.Context(), proto.StateUpdate{})
	c.updateComputeContainers(t.Context(), proto.StateUpdate{ComputeContainers: []proto.ComputeContainer{{ID: "cc-0123456789ab"}}})
	c.updateComputeContainers(t.Context(), proto.StateUpdate{ComputeContainerNetwork: &proto.ComputeContainerNetwork{}})
	if len(f.calls) != 3 || f.calls[0] != "sync" || f.calls[1] != "update" {
		t.Fatalf("calls = %v", f.calls)
	}
}

func (f *fakeComputeContainers) VolumeFiles(p proto.ComputeContainerVolumeFilesParams) (proto.ComputeContainerVolumeFilesResult, error) {
	f.calls = append(f.calls, p.VolumeID+" "+p.Want)
	return proto.ComputeContainerVolumeFilesResult{Done: true}, nil
}

func TestVolumeFilesAreAskedOfTheComputeContainers(t *testing.T) {
	const params = `{"storage_id":2,"volume_id":"vol-0123456789ab","want":"in_trash"}`
	if _, err := (&Conn{}).rpc(t.Context(), proto.RPCComputeContainerVolumeFiles, []byte(params)); err == nil {
		t.Fatal("answered without compute containers")
	}
	f := &fakeComputeContainers{}
	c := (&Conn{}).WithComputeContainers(f)
	got, err := c.rpc(t.Context(), proto.RPCComputeContainerVolumeFiles, []byte(params))
	if err != nil || got != (proto.ComputeContainerVolumeFilesResult{Done: true}) || len(f.calls) != 1 || f.calls[0] != "vol-0123456789ab in_trash" {
		t.Fatalf("answered %v, %v after %v", got, err, f.calls)
	}
	if _, err := c.rpc(t.Context(), proto.RPCComputeContainerVolumeFiles, []byte(`[]`)); err == nil {
		t.Fatal("a malformed request was answered")
	}
}

func (f *fakeComputeContainers) ImageProgram(_ context.Context, p proto.ComputeContainerImageProgramParams) (proto.ComputeContainerImageProgramResult, error) {
	f.calls = append(f.calls, p.Image)
	return proto.ComputeContainerImageProgramResult{Cmd: []string{"serve"}}, nil
}

func TestAnImagesProgramIsAskedOfTheComputeContainers(t *testing.T) {
	f := &fakeComputeContainers{}
	c := (&Conn{}).WithComputeContainers(f)
	got, err := c.rpc(t.Context(), proto.RPCComputeContainerImageProgram, []byte(`{"image":"x:1"}`))
	if out, ok := got.(proto.ComputeContainerImageProgramResult); err != nil || !ok || len(out.Cmd) != 1 || len(f.calls) != 1 || f.calls[0] != "x:1" {
		t.Fatalf("answered %v, %v after %v", got, err, f.calls)
	}
	if _, err := c.rpc(t.Context(), proto.RPCComputeContainerImageProgram, []byte(`[]`)); err == nil {
		t.Fatal("a malformed request was answered")
	}
}
