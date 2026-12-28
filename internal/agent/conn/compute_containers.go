package conn

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
)

// ComputeContainers is the node's compute containers as the connection serves them.
// It persists across reconnects, like Handlers.
type ComputeContainers interface {
	// Supported: the node can run compute containers (proto.CapComputeContainers).
	Supported(ctx context.Context) bool
	ApplySync(ctx context.Context, specs []proto.ComputeContainer, network *proto.ComputeContainerNetwork)
	ApplyUpdate(ctx context.Context, specs []proto.ComputeContainer, network *proto.ComputeContainerNetwork)
	// DialTunnel connects inside the container of compute container id; the reply's
	// code is empty exactly when a connection is returned.
	DialTunnel(ctx context.Context, id string, port int) (net.Conn, proto.ComputeContainerTunnelReply)
	TerminalSession(ctx context.Context, ref string) ([]string, func(context.Context) error, error)
	StreamLogs(ctx context.Context, id string, follow bool, w io.Writer) error
	// VolumeFiles serves proto.RPCComputeContainerVolumeFiles.
	VolumeFiles(p proto.ComputeContainerVolumeFilesParams) (proto.ComputeContainerVolumeFilesResult, error)
}

// WithComputeContainers makes the connection serve w; without it the node offers no
// compute containers.
func (c *Conn) WithComputeContainers(w ComputeContainers) *Conn {
	c.computeContainers = w
	return c
}

// syncComputeContainers runs before the instances' sync: the cards running
// compute containers hold are then this agent's own by the time the engine's are
// known, and the card occupancy never reads them as somebody else's.
func (c *Conn) syncComputeContainers(ctx context.Context, ds proto.DesiredState) {
	if c.computeContainers != nil {
		c.computeContainers.ApplySync(ctx, ds.ComputeContainers, ds.ComputeContainerNetwork)
	}
}

func (c *Conn) updateComputeContainers(ctx context.Context, su proto.StateUpdate) {
	if c.computeContainers != nil && (len(su.ComputeContainers) > 0 || su.ComputeContainerNetwork != nil) {
		c.computeContainers.ApplyUpdate(ctx, su.ComputeContainers, su.ComputeContainerNetwork)
	}
}

// namesComputeContainer reports whether ref is a compute container's ID or its
// container's name: such a ref is served by the compute containers and nothing
// else.
func namesComputeContainer(ref string) bool {
	return proto.ValidComputeContainerID(ref) || strings.HasPrefix(ref, proto.ComputeContainerPrefix)
}

// rpc answers a short action: the compute containers' own here, anything else in the
// node's handlers.
func (c *Conn) rpc(ctx context.Context, method string, params json.RawMessage) (any, error) {
	if method != proto.RPCComputeContainerVolumeFiles {
		return c.handlers.OnRPC(ctx, method, params)
	}
	if c.computeContainers == nil {
		return nil, proto.UnknownRPCMethod(method)
	}
	var p proto.ComputeContainerVolumeFilesParams
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, err
	}
	return c.computeContainers.VolumeFiles(p)
}

// logSource is what serves the logs of ref, nil for nothing.
func (c *Conn) logSource(ref string) func(context.Context, string, bool, io.Writer) error {
	switch {
	case proto.ValidComputeContainerID(ref):
		if c.computeContainers == nil {
			return nil
		}
		return c.computeContainers.StreamLogs
	case c.handlers == nil:
		return nil
	}
	return c.handlers.StreamLogs
}

// computeContainerDialTimeout bounds the connection into a container.
const computeContainerDialTimeout = 10 * time.Second

// handleComputeContainerTunnel connects first, answers one reply line, then copies
// both ways. Each direction's end is passed on as a half-close; a failure of
// either ends both.
func (c *Conn) handleComputeContainerTunnel(ctx context.Context, hdr proto.StreamHeader, stream *yamux.Stream) {
	defer stream.Close()
	var inner net.Conn
	reply := proto.ComputeContainerTunnelReply{Code: proto.ErrorComputeContainerNotRunning, Message: "this agent runs no compute containers"}
	if c.computeContainers != nil {
		dialCtx, cancel := context.WithTimeout(ctx, computeContainerDialTimeout)
		inner, reply = c.computeContainers.DialTunnel(dialCtx, hdr.Ref, hdr.Port)
		cancel()
	}
	if inner != nil {
		defer inner.Close()
	}
	line, err := json.Marshal(reply)
	if err != nil {
		return
	}
	if _, err := stream.Write(append(line, '\n')); err != nil || inner == nil {
		return
	}
	bridge(stream, inner)
}

// bridge copies between a and b until both directions ended.
func bridge(a, b net.Conn) {
	done := make(chan struct{})
	forward := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		half, ok := dst.(interface{ CloseWrite() error })
		if err == nil && ok {
			err = half.CloseWrite()
		}
		if (err != nil && !errors.Is(err, net.ErrClosed)) || !ok {
			// The other direction cannot finish on its own.
			_ = a.Close()
			_ = b.Close()
		}
	}
	go func() {
		defer close(done)
		forward(b, a)
	}()
	forward(a, b)
	<-done
}
