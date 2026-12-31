package conn

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/debuglog"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestRollingDebugWindowAcrossYamux(t *testing.T) {
	rig := newStorageStreamRig(t)
	r, err := debuglog.NewRolling(t.TempDir(), true, debuglog.AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	tee := debuglog.New(slog.DiscardHandler)
	tee.SetRolling(r)
	log := slog.New(tee)
	rig.conn.SetRollingDebug(r)
	log.Debug("outside query")
	from := time.Now()
	log.Debug("node error detail")
	stream, done := rig.open(t, proto.StreamHeader{Kind: proto.StreamRollingDebugRead, FromUnixNano: from.UnixNano(), ToUnixNano: time.Now().UnixNano()})
	got, err := io.ReadAll(stream)
	_ = stream.Close()
	waitDone(t, done)
	if err != nil || !strings.Contains(string(got), "node error detail") || strings.Contains(string(got), "outside query") {
		t.Fatalf("window = %s, %v", got, err)
	}
	log.Debug("latest event")
	stream, done = rig.open(t, proto.StreamHeader{Kind: proto.StreamRollingDebugRead, FromUnixNano: from.UnixNano(), ToUnixNano: time.Now().UnixNano(), MaxBytes: 96})
	got, err = io.ReadAll(stream)
	_ = stream.Close()
	waitDone(t, done)
	if err != nil || !strings.Contains(string(got), "latest event") || strings.Contains(string(got), "node error detail") || !strings.HasSuffix(string(got), "\n\x00") {
		t.Fatalf("bounded stream should report truncation after the newest complete line, got %q, %v", got, err)
	}
	stream, done = rig.open(t, proto.StreamHeader{Kind: proto.StreamRollingDebugRead})
	_, err = io.ReadAll(stream)
	_ = stream.Close()
	waitDone(t, done)
	if !errors.Is(err, yamux.ErrStreamReset) {
		t.Fatalf("invalid window: got %v, want stream reset", err)
	}
}

func TestDefaultRollingTunnelRetainsEngineResetWithoutAnExplicitSession(t *testing.T) {
	rig := newStorageStreamRig(t)
	r, err := debuglog.NewRolling(t.TempDir(), true, debuglog.AgentMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	tee := debuglog.New(slog.DiscardHandler)
	tee.SetRolling(r)
	rig.conn.log = slog.New(tee)
	if debuglog.Detailed(t.Context(), rig.conn.log) {
		t.Fatal("background logging selected instrumented copy")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		_, _ = io.CopyN(io.Discard, c, 1)
		_ = c.(*net.TCPConn).SetLinger(0)
		_ = c.Close()
	}()
	from := time.Now()
	stream, done := rig.open(t, proto.StreamHeader{Kind: proto.StreamTunnel, Dst: ln.Addr().String()})
	if err := stream.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	_, _ = stream.Write([]byte("request"))
	_, err = io.Copy(io.Discard, stream)
	_ = stream.Close()
	if err != nil && errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	waitDone(t, done)
	var logs strings.Builder
	if err := r.WriteLogs(t.Context(), from, time.Now(), &logs); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), "tunnel copy ended") || !strings.Contains(logs.String(), "reset by peer") {
		t.Fatal(logs.String())
	}
}
