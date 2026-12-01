package runkit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"
)

// Platform variables the resident web service reads (see the app format).
const (
	EnvWebHost  = "GPUWORKS_WEB_HOST"
	EnvWebPort  = "GPUWORKS_WEB_PORT"
	EnvBasePath = "GPUWORKS_BASE_PATH"
)

// WebConfig is where the viewer listens and the path it is served below.
type WebConfig struct {
	Host     string
	Port     int
	BasePath string
}

// ReadWebConfig reads the web variables through lookup, falling back to
// the defaults compose substitutes without the platform: all addresses, the
// app's default port, the root path.
func ReadWebConfig(lookup func(string) (string, bool), defaultPort int) (WebConfig, error) {
	c := WebConfig{Host: "0.0.0.0", Port: defaultPort, BasePath: "/"}
	if v, ok := lookup(EnvWebHost); ok && v != "" {
		c.Host = v
	}
	if v, ok := lookup(EnvWebPort); ok && v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return c, fmt.Errorf("%s=%q: want a port number", EnvWebPort, v)
		}
		c.Port = p
	}
	if v, ok := lookup(EnvBasePath); ok && v != "" {
		c.BasePath = v
	}
	if _, err := NormalizeBasePath(c.BasePath); err != nil {
		return c, fmt.Errorf("%s: %w", EnvBasePath, err)
	}
	return c, nil
}

// Addr is the listen address.
func (c WebConfig) Addr() string { return net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) }

// Serve runs h on addr until ctx is done, then shuts down gracefully.
func Serve(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdown); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
