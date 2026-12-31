package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/planning"
)

// ComputeContainers is the compute container service as sessions use it. The hub
// carries its messages and knows none of its rules.
type ComputeContainers interface {
	// NodeState is the compute container part of a node's full desired state.
	NodeState(nodeID uint) ([]proto.ComputeContainer, *proto.ComputeContainerNetwork, error)
	// HandleStatus takes a node's report, in the order the node sent them.
	HandleStatus(nodeID uint, st proto.ComputeContainerStatus) error
}

// SetComputeContainers wires the compute containers. Call it before the hub serves;
// unset, nodes are told of none and their reports are dropped.
func (h *Hub) SetComputeContainers(w ComputeContainers) { h.computeContainers = w }

// addComputeContainers completes a full replay. A failure stops the replay: a list
// that is absent would read as "none".
func (s *Session) addComputeContainers(nodeID uint, ds *proto.DesiredState) error {
	if s.hub.computeContainers == nil || !s.HasCap(proto.CapComputeContainers) {
		return nil
	}
	var err error
	if ds.ComputeContainers, ds.ComputeContainerNetwork, err = s.hub.computeContainers.NodeState(nodeID); err != nil {
		return fmt.Errorf("read the compute containers of node %s: %w", s.NodeUUID, err)
	}
	return nil
}

func (s *Session) handleComputeContainerStatus(raw json.RawMessage) {
	var st proto.ComputeContainerStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		s.hub.log.Warn("bad status.compute_container", "node", s.NodeUUID, "err", err)
		return
	}
	if s.hub.computeContainers == nil {
		return
	}
	s.submitReport(func() {
		if _, err := s.applyCurrent(func(nodeID uint) error { return s.hub.computeContainers.HandleStatus(nodeID, st) }); err != nil {
			s.hub.log.Warn("apply status.compute_container", "node", s.NodeUUID, "compute_container", st.ID, "err", err)
		}
	})
}

// ImagePullPlan is where a node pulls image from now, in order; copies are
// further references of the same image.
func (h *Hub) ImagePullPlan(nodeID uint, image string, copies []string) ([]proto.ImagePullCandidate, error) {
	node, err := h.store.NodeByID(nodeID)
	if err != nil {
		return nil, err
	}
	return planning.PullCandidatesFor(h.store, h.nodeResolver(), node, image, h.store.ImageCopies(image, copies))
}

// ComputeContainerTunnelError is a node's refusal to connect into a compute
// container.
type ComputeContainerTunnelError struct {
	Reply proto.ComputeContainerTunnelReply
}

func (e *ComputeContainerTunnelError) Error() string {
	return "connect into the compute container: " + e.Reply.Code + ": " + e.Reply.Message
}

// TunnelCode is the node's code (proto.ErrorComputeContainer*), for who does not
// import the hub.
func (e *ComputeContainerTunnelError) TunnelCode() string { return e.Reply.Code }

// computeContainerReplyTimeout is how long the node may take to connect and answer.
// It is longer than the agent's own limit for the connection.
const computeContainerReplyTimeout = 15 * time.Second

// OpenComputeContainerTunnel connects to a TCP port inside compute container id
// on a node. The node's refusal is a *ComputeContainerTunnelError. It rides an
// agent reconnect like OpenTunnel.
func (h *Hub) OpenComputeContainerTunnel(ctx context.Context, nodeUUID, id string, port int) (net.Conn, error) {
	conn, err := h.openTunnel(ctx, nodeUUID, proto.StreamHeader{Kind: proto.StreamComputeContainerTunnel, Ref: id, Port: port})
	if err != nil {
		return nil, err
	}
	reply, err := readComputeContainerReply(ctx, conn)
	if err == nil && reply.Code != "" {
		err = &ComputeContainerTunnelError{Reply: reply}
	}
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// maxComputeContainerReply bounds the reply line.
const maxComputeContainerReply = 4 << 10

// readComputeContainerReply reads the reply line and not a byte more: what follows
// is the container's. ctx ends the wait.
func readComputeContainerReply(ctx context.Context, conn net.Conn) (reply proto.ComputeContainerTunnelReply, err error) {
	ctx, cancel := context.WithTimeout(ctx, computeContainerReplyTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Unix(1, 0)) })
	defer func() {
		if !stop() && err == nil {
			// The deadline is set or about to be: the connection is no good.
			err = ctx.Err()
		}
	}()
	line, one := make([]byte, 0, 128), make([]byte, 1)
	for {
		if _, err := conn.Read(one); err != nil {
			return reply, errors.Join(fmt.Errorf("read the node's answer: %w", err), ctx.Err())
		}
		if one[0] == '\n' {
			break
		}
		if line = append(line, one[0]); len(line) > maxComputeContainerReply {
			return reply, errors.New("the node's answer is too long")
		}
	}
	if err := json.Unmarshal(line, &reply); err != nil {
		return reply, fmt.Errorf("parse the node's answer: %w", err)
	}
	return reply, nil
}
