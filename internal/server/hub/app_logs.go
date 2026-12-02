package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"

	"gpuworks.ai/gpuworks/internal/proto"
)

// OpenAppJobLogs opens a logtail stream for the container of a job run or
// an app instance (runID is either ID; the agent tells them apart). An
// agent that answers (proto.CapAppJobLogsAnswer) is asked to, and its
// answer is read here: a coded answer comes back with no stream, otherwise
// the stream positioned at the first log byte. Any other agent's stream is
// returned as is, with an empty answer.
func (h *Hub) OpenAppJobLogs(ctx context.Context, nodeUUID, runID string) (proto.AppLogsAnswer, net.Conn, error) {
	s := h.session(nodeUUID)
	if s == nil {
		return proto.AppLogsAnswer{}, nil, errors.New("node not connected: " + nodeUUID)
	}
	answered := slices.Contains(s.Caps(), proto.CapAppJobLogsAnswer)
	conn, err := s.openStream(ctx, proto.StreamHeader{Kind: proto.StreamLogtail, Ref: runID, LogAnswer: answered})
	if err != nil || !answered {
		return proto.AppLogsAnswer{}, conn, err
	}
	answer, rest, err := readLogsAnswer(conn)
	if err != nil || answer.Code != "" {
		_ = conn.Close()
		return answer, nil, err
	}
	return answer, rest, nil
}

// maxLogsAnswer bounds the answer line of an answered logtail stream.
const maxLogsAnswer = 16 << 10

// readLogsAnswer reads the AppLogsAnswer line that opens an answered
// logtail stream and returns the stream from the byte after it.
func readLogsAnswer(conn net.Conn) (proto.AppLogsAnswer, net.Conn, error) {
	br := bufio.NewReaderSize(conn, 4096)
	var line []byte
	for {
		part, more, err := br.ReadLine()
		if err != nil {
			return proto.AppLogsAnswer{}, nil, fmt.Errorf("reading the logs answer: %w", err)
		}
		line = append(line, part...)
		if len(line) > maxLogsAnswer {
			return proto.AppLogsAnswer{}, nil, errors.New("the logs answer is too long")
		}
		if !more {
			break
		}
	}
	var answer proto.AppLogsAnswer
	if err := json.Unmarshal(line, &answer); err != nil {
		return proto.AppLogsAnswer{}, nil, fmt.Errorf("decoding the logs answer: %w", err)
	}
	return answer, bufferedConn{Conn: conn, r: br}, nil
}

// bufferedConn reads what its reader buffered before the connection.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
