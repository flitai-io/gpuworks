package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"gpuworks.ai/gpuworks/internal/server/serverconfig"
)

// A server serves names under the wildcard domain on its own address without
// letting the console answer there, and a pool on ports of its own.
func TestServerServesTheHTTPPortsItsConfigurationNames(t *testing.T) {
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pool := free.Addr().String()
	_ = free.Close()
	for name, w := range map[string]serverconfig.ComputeContainers{
		"wildcard domain": {HTTPAddress: "http://*.apps.example.com"},
		"port pool":       {HTTPListen: pool},
	} {
		t.Run(name, func(t *testing.T) {
			a, err := New(Config{Addr: "127.0.0.1:0", DataDir: t.TempDir(), AdminUser: "admin", AdminPassword: "gpuworks-test-password-2026", ComputeContainers: w},
				slog.New(slog.NewTextHandler(io.Discard, nil)))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = a.Close() }()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- a.Run(ctx) }()
			get := func(addr, host string) (int, string) {
				req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/healthz", nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Host = host
				resp, err := http.DefaultTransport.RoundTrip(req)
				if err != nil {
					return 0, err.Error()
				}
				defer resp.Body.Close()
				body, _ := io.ReadAll(resp.Body)
				return resp.StatusCode, string(body)
			}
			entry, host := pool, "gpu.example.com"
			deadline := time.Now().Add(20 * time.Second)
			for strings.HasSuffix(a.Addr(), ":0") && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if w.HTTPAddress != "" {
				entry, host = a.Addr(), "8888-cc-0123456789ab.apps.example.com"
			}
			for {
				status, body := get(entry, host)
				if status == http.StatusNotFound && strings.Contains(body, "no open port") {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("the entry answers %d %s", status, body)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if status, body := get(a.Addr(), "gpu.example.com"); status != http.StatusOK || strings.Contains(body, "no open port") {
				t.Fatalf("the console's own address answers %d %s", status, body)
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(30 * time.Second):
				t.Fatal("the server does not stop")
			}
		})
	}
}
