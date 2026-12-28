package ccentry

import (
	"crypto/tls"
	"log/slog"
	"net"
	"slices"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/bus"
	"gpuworks.ai/gpuworks/internal/server/portgateway"
	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

func TestDoorsTellWhichPortsOfThePoolNothingServes(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port
	d := NewDoors(Config{Addresses: Addresses{Keys: portgateway.NewKeys("secret"),
		HTTP: serverconfig.HTTPEntry{Scheme: "http", Host: "127.0.0.1", IP: net.ParseIP("127.0.0.1"), First: port, Last: port}},
		TLS: func() (*tls.Config, error) { return nil, nil }, Bus: bus.New(), Log: slog.New(slog.DiscardHandler)})
	go d.Serve(t.Context())
	for end := time.Now().Add(5 * time.Second); !slices.Equal(d.Unserved(), []int{port}); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("unserved = %v, want [%d]", d.Unserved(), port)
		}
	}
	d.setUnserved(port, false)
	if got := d.Unserved(); len(got) != 0 {
		t.Fatalf("unserved = %v once it is served", got)
	}
}
