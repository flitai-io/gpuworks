package hub

import (
	"context"
	"errors"
	"io"
	"time"

	"gpuworks.ai/gpuworks/internal/proto"
)

func (h *Hub) OpenNodeRolling(ctx context.Context, nodeUUID string, from, to time.Time, maxBytes int64) (io.ReadCloser, error) {
	s := h.session(nodeUUID)
	if s == nil {
		return nil, errors.New("node not connected: " + nodeUUID)
	}
	if !s.HasCap(proto.CapRollingDebug) {
		return nil, proto.ErrRPCUnknownMethod
	}
	if from.IsZero() || to.Before(from) || maxBytes <= 0 {
		return nil, errors.New("invalid rolling DEBUG window")
	}
	stream, err := s.openStream(ctx, proto.StreamHeader{Kind: proto.StreamRollingDebugRead, FromUnixNano: from.UnixNano(), ToUnixNano: to.UnixNano(), MaxBytes: maxBytes})
	if err != nil {
		return nil, err
	}
	cancel := context.AfterFunc(ctx, func() { _ = stream.Close() })
	return &rollingReadStream{ReadCloser: stream, stop: cancel}, nil
}

type rollingReadStream struct {
	io.ReadCloser
	stop func() bool
}

func (s *rollingReadStream) Close() error {
	s.stop()
	return s.ReadCloser.Close()
}
