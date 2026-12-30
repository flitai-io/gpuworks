package conn

import (
	"context"
	"io"
	"log/slog"
	"net"
	"slices"
	"testing"

	"github.com/libp2p/go-yamux/v5"

	"gpuworks.ai/gpuworks/internal/agent/terminal"
	"gpuworks.ai/gpuworks/internal/proto"
)

func TestConnLocalTerminalPolicyRefusesDisallowedStreamAndFiltersCaps(t *testing.T) {
	p := terminal.NewPolicy(false, true)
	defer p.Close()

	c := &Conn{
		log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		termPolicy: p,
	}

	caps := c.advertisedCaps()
	if terminal.Supported() {
		if !slices.Contains(caps, proto.CapWebtermPolicy) {
			t.Fatalf("expected CapWebtermPolicy in %v", caps)
		}
		if slices.Contains(caps, proto.CapWebtermHost) {
			t.Fatalf("expected CapWebtermHost to be absent when host disabled, got %v", caps)
		}
	}

	// Open a real yamux stream pair and verify handleTerminal refuses target=host
	// locally with TermExitDisabledOnNode even if the server tries to open it.
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	srvSess, err := yamux.Server(a, yamux.DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srvSess.Close()
	cliSess, err := yamux.Client(b, yamux.DefaultConfig(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cliSess.Close()

	done := make(chan struct{})
	go func() {
		defer close(done)
		accepted, err := srvSess.AcceptStream()
		if err != nil {
			return
		}
		c.handleTerminal(proto.StreamHeader{Kind: proto.StreamTerminal, Target: proto.TermTargetHost, Rows: 24, Cols: 80}, accepted)
	}()

	opened, err := cliSess.OpenStream(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()

	fr := proto.NewTermFrameReader(opened)
	f, err := fr.Next()
	if err != nil {
		t.Fatalf("read exit frame: %v", err)
	}
	if f.Type != proto.TermExit {
		t.Fatalf("frame type = %d, want TermExit", f.Type)
	}
	code, reason, err := proto.DecodeExit(f.Payload)
	if err != nil || code != -1 || reason != proto.TermExitDisabledOnNode {
		t.Fatalf("exit = code:%d reason:%q err:%v, want -1 %q", code, reason, err, proto.TermExitDisabledOnNode)
	}
	<-done
}
