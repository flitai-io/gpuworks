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
		{"--dsfront-option"}, {"--dsfront-option", "model-name=x"}, {"--hold-s"},
		{"--dsfront-option", "thinking=false"}, {"--dsfront-option=hold-s"},
	} {
		if _, err := parseFlags(append(base, arg...)); err == nil {
			t.Errorf("accepted %q", arg)
		}
	}
}

func TestPicoNativeChildFlags(t *testing.T) {
	base := []string{"--rank", "0", "--nnodes", "4", "--peers", "/gpuworks/peers.json", "--model", "/model", "--state", "/state", "--port", "8000"}
	cfg, err := parseFlags(append(base, "--no-thinking", "--effort", "3", "--slots=16", "--hold-s", "20", "--dsfront-option", "hold-s=30", "--max-ctx", "32768"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.childArgs.Front(nil); !slices.Equal(got, []string{"--no-thinking", "--effort", "3", "--hold-s", "30"}) {
		t.Fatalf("front %v", got)
	}
	if !slices.Equal(cfg.Extra, []string{"--slots", "16", "--max-ctx", "32768"}) {
		t.Fatalf("engine %v", cfg.Extra)
	}
	for _, bad := range [][]string{{"--no-thinking=false"}, {"--hold-s", "--slots", "3"}, {"--effort="}, {"--slots", "--no-thinking"}} {
		if _, err := parseFlags(append(base, bad...)); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
}
