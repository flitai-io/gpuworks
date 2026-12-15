//go:build pico_launcher

// Built in the original picolaunch module by the runner Dockerfile.
package main

import (
	"slices"
	"testing"
	"time"
)

func TestPicoScopedLauncher(t *testing.T) {
	base := []string{"--rank", "0", "--nnodes", "4", "--peers", "/gpuworks/peers.json", "--model", "/model", "--state", "/state", "--port", "8000"}
	cfg, err := parseFlags(append(base, "--dsfront-option", "vision-addr=127.0.0.1:18950", "--stop-timeout", "2s",
		"--engine-option=max-ctx=32768", "--dsfront-option=hold-s=30", "--", "--dsfront-option", "opaque"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StopTimeout != 2*time.Second || !slices.Equal(cfg.Extra, []string{"--max-ctx", "32768", "--dsfront-option", "opaque"}) {
		t.Fatalf("launcher timeout %v, engine extras %q", cfg.StopTimeout, cfg.Extra)
	}
	if got := cfg.childArgs.Front([]string{"serve"}); !slices.Equal(got, []string{"serve", "--vision-addr", "127.0.0.1:18950", "--hold-s", "30"}) {
		t.Fatalf("front = %q", got)
	}
	for _, arg := range [][]string{
		{"--dsfront-option"}, {"--dsfront-option", "model-name=x"}, {"--hold-s", "30"},
		{"--dsfront-option", "thinking=false"}, {"--dsfront-option=hold-s"},
	} {
		if _, err := parseFlags(append(base, arg...)); err == nil {
			t.Errorf("accepted %q", arg)
		}
	}
}
