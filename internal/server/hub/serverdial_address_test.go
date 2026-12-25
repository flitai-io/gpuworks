package hub

import (
	"context"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	agentconn "gpuworks.ai/gpuworks/internal/agent/conn"
	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/store"
	"gpuworks.ai/gpuworks/internal/testenv/memdb"
)

func TestServerDialDataLaneFollowsUpdatedNodeAddress(t *testing.T) {
	st, err := store.Open(memdb.DSN(t, "reverse_address"), bus.New())
	if err != nil {
		t.Fatal(err)
	}
	node, token, err := st.CreateNodePending("reverse-address")
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(st, log)

	realLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	uuid := ""
	done := make(chan error, 1)
	go func() {
		done <- agentconn.ServeServerDial(ctx, realLn, func() *agentconn.Conn {
			mu.Lock()
			defer mu.Unlock()
			c := agentconn.New(agentconn.Credentials{NodeUUID: uuid, NodeToken: token, ConnectMode: "server_dial", DataLane: true}, func(id, newToken string) error {
				mu.Lock()
				defer mu.Unlock()
				uuid = id
				if newToken != "" {
					token = newToken
				}
				return nil
			}, reverseDataHandlers{}, emptyProber{}, log)
			return c
		}, nil)
	}()
	t.Cleanup(func() {
		cancel()
		_ = realLn.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("listener workers leaked")
		}
	})

	// The first endpoint carries only the control connection. Once the
	// session exists, it is closed and the node is pointed at the real agent.
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	proxyAddr := proxyLn.Addr().String()
	go func() {
		conn, err := proxyLn.Accept()
		if err != nil {
			return
		}
		_ = proxyLn.Close()
		upstream, err := net.Dial("tcp", realLn.Addr().String())
		if err != nil {
			_ = conn.Close()
			return
		}
		go func() {
			defer upstream.Close()
			_, _ = io.Copy(upstream, conn)
		}()
		go func() {
			defer conn.Close()
			_, _ = io.Copy(conn, upstream)
		}()
	}()
	t.Cleanup(func() { _ = proxyLn.Close() })

	if err := st.SetNodeServerDialAddress(node.UUID, proxyAddr); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	bootstrapToken := token
	mu.Unlock()
	if err := h.DialAgentWithSecret(context.Background(), proxyAddr, bootstrapToken); err != nil {
		t.Fatal(err)
	}
	s := h.session(node.UUID)
	if s == nil {
		t.Fatal("control session missing")
	}
	defer s.End(endRevoked)

	if err := st.SetNodeServerDialAddress(node.UUID, realLn.Addr().String()); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, func() bool { return s.DataLaneState() == "attached" }, "data lane to follow the updated server_dial address")
	assertReverseModelData(t, s)
}
