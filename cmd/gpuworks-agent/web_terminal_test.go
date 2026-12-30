package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"syscall"
	"testing"

	"gpuworks.ai/gpuworks/internal/agent/terminal"
	"gpuworks.ai/gpuworks/internal/agentconf"
)

func TestWebTerminalCLILiveHotToggleAndPersist(t *testing.T) {
	dir := t.TempDir()
	if err := agentconf.Write(dir, agentconf.Config{Server: "https://gw.example", Token: "tok-1"}); err != nil {
		t.Fatal(err)
	}
	policy := terminal.NewPolicy(true, true)
	defer policy.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := terminal.StartControlServer(ctx, dir, policy, func(h, c *bool) error {
		return agentconf.UpdateWebTerminal(dir, h, c)
	}); err != nil {
		t.Fatal(err)
	}

	// Disable host and keep container forever -> persists to gpuworks-agent.conf.
	var out bytes.Buffer
	if err := webTerminal([]string{"--state", dir, "--disable-host", "--enable-container", "forever"}, &out); err != nil {
		t.Fatalf("disable host / enable container forever: %v", err)
	}
	if !strings.Contains(out.String(), "host:      disabled") || !strings.Contains(out.String(), "container: enabled (forever)") || !strings.Contains(out.String(), "persisted") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
	cfg, err := agentconf.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebTerminalHostEnabled() || !cfg.WebTerminalContainerEnabled() {
		t.Fatalf("persisted config = host:%q container:%q", cfg.WebTerminalHost, cfg.WebTerminalContainer)
	}

	// Temporarily enable host for 30m -> allowed in memory, baseline stays disabled on disk.
	out.Reset()
	if err := webTerminal([]string{"--state", dir, "--enable-host", "30m"}, &out); err != nil {
		t.Fatalf("temp enable host: %v", err)
	}
	if !strings.Contains(out.String(), "host:      enabled (temporary") {
		t.Fatalf("unexpected temp output:\n%s", out.String())
	}
	cfg, err = agentconf.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebTerminalHostEnabled() {
		t.Fatal("temporary enable must not overwrite persistent disabled baseline")
	}

	// Status subcommand reports live policy.
	out.Reset()
	if err := webTerminal([]string{"status", "--state", dir}, &out); err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(out.String(), "agent:     running") || !strings.Contains(out.String(), "host:      enabled (temporary") {
		t.Fatalf("unexpected status:\n%s", out.String())
	}
}

func TestWebTerminalCLIOfflineFallback(t *testing.T) {
	dir := t.TempDir()
	if err := agentconf.Write(dir, agentconf.Config{Server: "https://gw.example", Token: "tok-1"}); err != nil {
		t.Fatal(err)
	}

	// Temporary duration fails clearly when agent is not running.
	var out bytes.Buffer
	if err := webTerminal([]string{"--state", dir, "--enable-host", "30m"}, &out); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("expected not-running error for temp duration, got %v", err)
	}

	// Permanent disable updates gpuworks-agent.conf directly when stopped.
	if err := webTerminal([]string{"--state", dir, "--disable-host"}, &out); err != nil {
		t.Fatalf("offline disable host: %v", err)
	}
	cfg, err := agentconf.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebTerminalHostEnabled() {
		t.Fatal("expected offline --disable-host to persist WEB_TERMINAL_HOST=no")
	}

	// Reconfiguring without web-terminal flags preserves existing "no" settings.
	var confOut bytes.Buffer
	if err := configure([]string{"--state", dir, "--server", "http://127.0.0.1:8800"}, strings.NewReader("new-tok\n"), &confOut); err != nil {
		t.Fatalf("reconfigure without flags: %v", err)
	}
	cfg, err = agentconf.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.WebTerminalHostEnabled() {
		t.Fatal("reconfigure without --enable-web-terminal-host must preserve existing WEB_TERMINAL_HOST=no")
	}
	if !cfg.WebTerminalContainerEnabled() {
		t.Fatal("reconfigure without --enable-web-terminal-container must preserve existing WEB_TERMINAL_CONTAINER=yes")
	}
}

func TestIsAgentNotRunningErrClassifiesSocketErrors(t *testing.T) {
	if !isAgentNotRunningErr(os.ErrNotExist) || !isAgentNotRunningErr(syscall.ECONNREFUSED) {
		t.Fatal("expected ENOENT and ECONNREFUSED to be classified as agent not running")
	}
	if isAgentNotRunningErr(os.ErrPermission) || isAgentNotRunningErr(syscall.EACCES) {
		t.Fatal("permission denied must not be treated as agent not running")
	}
}
