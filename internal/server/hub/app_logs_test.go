package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/proto"
	"gpuworks.ai/gpuworks/internal/server/store"
)

// newAppLogsHub registers one node whose agent advertises caps and answers
// each stream with reply, given the header it read.
func newAppLogsHub(t *testing.T, caps []string, reply func(proto.StreamHeader) string) (*Hub, string, chan proto.StreamHeader) {
	t.Helper()
	h := newTestHub(t)
	node, err := h.store.RegisterNode("logs-node", store.HashToken("logs-token"), "logs-node")
	if err != nil {
		t.Fatal(err)
	}
	serverConn, clientConn := net.Pipe()
	t.Cleanup(func() { _ = serverConn.Close(); _ = clientConn.Close() })
	serverYS, agentYS := yamuxPairData(t)
	session := newSession(h, serverYS, serverConn)
	session.NodeUUID = node.UUID
	session.caps = caps
	h.register(session)
	t.Cleanup(func() { h.deregister(session) })
	headers := make(chan proto.StreamHeader, 4)
	go acceptLogStreams(agentYS, headers, reply)
	return h, node.UUID, headers
}

func acceptLogStreams(agent *yamux.Session, headers chan<- proto.StreamHeader, reply func(proto.StreamHeader) string) {
	for {
		stream, err := agent.AcceptStream()
		if err != nil {
			return
		}
		go func() {
			defer stream.Close()
			line, err := bufio.NewReader(stream).ReadString('\n')
			if err != nil {
				return
			}
			var hdr proto.StreamHeader
			_ = json.Unmarshal([]byte(line), &hdr)
			headers <- hdr
			_, _ = io.WriteString(stream, reply(hdr))
		}()
	}
}

// An agent that answers is asked to: a container that does not exist comes
// back as its code and no stream, an answer without a code as the logs from
// the byte after it, even when the answer and the first lines arrive in one
// write.
func TestOpenAppJobLogsReadsTheAgentsAnswer(t *testing.T) {
	const run = "jobrun-0123456789ab"
	answers := map[bool]string{false: `{"code":"APP_JOB_LOGS_NONE"}` + "\n", true: "{}\nline 1\nline 2\n"}
	exists := false
	h, uuid, headers := newAppLogsHub(t, []string{proto.CapApps, proto.CapAppJobs, proto.CapAppJobLogsAnswer}, func(hdr proto.StreamHeader) string {
		return answers[exists]
	})
	answer, conn, err := h.OpenAppJobLogs(context.Background(), uuid, run)
	if err != nil || answer.Code != proto.ErrorAppJobLogsNone || conn != nil {
		t.Fatalf("no container: %+v %v %v", answer, conn, err)
	}
	if hdr := <-headers; hdr.Kind != proto.StreamLogtail || hdr.Ref != run || !hdr.LogAnswer {
		t.Fatalf("header = %+v", hdr)
	}
	exists = true
	answer, conn, err = h.OpenAppJobLogs(context.Background(), uuid, run)
	if err != nil || answer.Code != "" || conn == nil {
		t.Fatalf("with a container: %+v %v", answer, err)
	}
	<-headers
	body, _ := io.ReadAll(conn)
	_ = conn.Close()
	if string(body) != "line 1\nline 2\n" {
		t.Fatalf("logs = %q", body)
	}
	if _, _, err := h.OpenAppJobLogs(context.Background(), "unknown-node", run); err == nil {
		t.Fatal("an offline node must fail")
	}
}

// An agent that does not answer is not asked to, and its stream is the logs
// as they come; a broken answer is an error, not logs.
func TestOpenAppJobLogsOfAnAgentThatDoesNotAnswer(t *testing.T) {
	h, uuid, headers := newAppLogsHub(t, []string{proto.CapApps, proto.CapAppJobs}, func(proto.StreamHeader) string {
		return "line 1\n"
	})
	answer, conn, err := h.OpenAppJobLogs(context.Background(), uuid, "jobrun-0123456789ab")
	if err != nil || answer.Code != "" || conn == nil {
		t.Fatalf("%+v %v", answer, err)
	}
	if hdr := <-headers; hdr.LogAnswer {
		t.Fatal("an agent without the capability was asked to answer")
	}
	body, _ := io.ReadAll(conn)
	_ = conn.Close()
	if string(body) != "line 1\n" {
		t.Fatalf("logs = %q", body)
	}

	for name, reply := range map[string]string{
		"not json":  "Error: No such container: gwjob-0123456789ab\n",
		"too long":  strings.Repeat("x", maxLogsAnswer+10) + "\n",
		"truncated": `{"code":`,
	} {
		t.Run(name, func(t *testing.T) {
			h, uuid, _ := newAppLogsHub(t, []string{proto.CapAppJobLogsAnswer}, func(proto.StreamHeader) string { return reply })
			if _, conn, err := h.OpenAppJobLogs(context.Background(), uuid, "jobrun-0123456789ab"); err == nil || conn != nil {
				t.Fatalf("a bad answer was read as logs: %v", err)
			}
		})
	}
}
