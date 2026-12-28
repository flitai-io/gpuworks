package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUninstallSaysThatComputeContainersAreKept(t *testing.T) {
	state := t.TempDir()
	listed := func() string {
		for _, item := range agentRemovalChecklist(state) {
			if item.ID == "agent.compute-containers" {
				return item.Action
			}
		}
		return ""
	}
	if got := listed(); got != "" {
		t.Fatalf("without compute containers: %q", got)
	}
	if err := os.MkdirAll(filepath.Join(state, "compute_containers"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "compute_containers", "cc-0123456789ab.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := listed()
	for _, want := range []string{"kept", "docker ps -a --filter name=gwcc-", "nerdctl -n "} {
		if !strings.Contains(got, want) {
			t.Fatalf("note %q lacks %q", got, want)
		}
	}
}
